package controlserver

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/google/uuid"
	"github.com/zhuoh/netscale/internal/control"
)

func (s *Server) listNetworks(w http.ResponseWriter, _ *http.Request) error {
	rows, err := s.db.Query(selectNetwork + " ORDER BY created_at, rowid")
	if err != nil {
		return err
	}
	defer rows.Close()
	networks := []network{}
	for rows.Next() {
		record, err := scanNetwork(rows)
		if err != nil {
			return err
		}
		networks = append(networks, record.network)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"networks": networks})
	return nil
}

func (s *Server) createNetwork(w http.ResponseWriter, r *http.Request) error {
	var input struct{ Name, CIDR string }
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" || len(utf16.Encode([]rune(name))) > 128 {
		return requestError(400, "name must contain between 1 and 128 characters")
	}
	subnet, err := parseSubnet(input.CIDR)
	if err != nil {
		return err
	}
	token, now := randomToken(), timestampNow()
	record := storedNetwork{
		network: network{
			ID: uuid.NewString(), Name: name, CIDR: subnet.String(), CreatedAt: now, UpdatedAt: now,
		},
		JoinTokenHash: tokenHash(token),
	}
	if err := insertNetwork(s.db, record); err != nil {
		return err
	}
	writeJSON(w, 201, map[string]any{
		"network": record.network, "invite_code": record.ID + "." + token, "connect_url": s.connectURL(r, record.ID),
	})
	return nil
}

func (s *Server) requireNetwork(id string) (storedNetwork, error) {
	record, err := scanNetwork(s.db.QueryRow(selectNetwork+" WHERE network_id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		err = requestError(404, "network not found")
	}
	return record, err
}

func (s *Server) networkSnapshot(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	s.mu.Lock()
	record, count, nodes, err := s.snapshot(id)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"network": record, "nodes": nodes, "active_connections": count})
	return nil
}

func (s *Server) snapshot(id string) (network, int, []publicNode, error) {
	record, err := s.requireNetwork(id)
	if err != nil {
		return network{}, 0, nil, err
	}
	nodes, err := listNodes(s.db, id)
	if err != nil {
		return network{}, 0, nil, err
	}
	public := make([]publicNode, 0, len(nodes))
	for _, node := range nodes {
		public = append(public, node.public())
	}
	slices.SortFunc(public, func(a, b publicNode) int { return strings.Compare(a.Address, b.Address) })
	return record.network, len(s.sessions[id]), public, nil
}

func (s *Server) changeSubnet(w http.ResponseWriter, r *http.Request) error {
	var input struct{ CIDR string }
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	subnet, err := parseSubnet(input.CIDR)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	s.mu.Lock()
	record, err := s.updateSubnet(id, subnet)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"network": record})
	return nil
}

func (s *Server) updateSubnet(id string, subnet netip.Prefix) (network, error) {
	record, err := s.requireNetwork(id)
	if err != nil || record.CIDR == subnet.String() {
		return record.network, err
	}
	nodes, err := listNodes(s.db, id)
	if err != nil {
		return network{}, err
	}
	addresses, err := reassignAddresses(subnet, nodes)
	if err != nil {
		return network{}, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return network{}, err
	}
	defer tx.Rollback()

	record.CIDR = subnet.String()
	record.UpdatedAt = timestampNow()
	if _, err := tx.Exec("UPDATE networks SET cidr = ?, updated_at = ? WHERE network_id = ?", record.CIDR, record.UpdatedAt, id); err != nil {
		return network{}, err
	}
	for index, node := range nodes {
		if _, err := tx.Exec(`UPDATE nodes SET address = ?, online = 0, expires_at = ?, active_session_id = NULL
			WHERE network_id = ? AND public_key = ?`, addresses[index], record.UpdatedAt, id, node.PublicKey); err != nil {
			return network{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return network{}, err
	}
	s.closeRoom(id, 4010, "virtual subnet changed")
	return record.network, nil
}

func (s *Server) deleteNetwork(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec("DELETE FROM networks WHERE network_id = ?", id)
	if err := checkAffected(result, err, "network not found"); err != nil {
		return err
	}
	s.closeRoom(id, 4004, "network deleted")
	writeOK(w)
	return nil
}

func (s *Server) rotateJoinToken(w http.ResponseWriter, r *http.Request) error {
	id, token := r.PathValue("id"), randomToken()
	s.mu.Lock()
	defer s.mu.Unlock()
	record, err := s.requireNetwork(id)
	if err != nil {
		return err
	}
	record.UpdatedAt = timestampNow()
	if _, err := s.db.Exec("UPDATE networks SET join_token_hash = ?, updated_at = ? WHERE network_id = ?",
		tokenHash(token), record.UpdatedAt, id); err != nil {
		return err
	}
	writeJSON(w, 200, map[string]any{"network": record.network, "invite_code": id + "." + token})
	return nil
}

func (s *Server) revokeNode(w http.ResponseWriter, r *http.Request) error {
	id, key := r.PathValue("id"), strings.ToLower(r.PathValue("key"))
	if !publicKeyPattern.MatchString(key) {
		return requestError(404, "route not found")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.requireNetwork(id); err != nil {
		return err
	}
	result, err := s.db.Exec("DELETE FROM nodes WHERE network_id = ? AND public_key = ?", id, key)
	if err := checkAffected(result, err, "node not found"); err != nil {
		return err
	}
	if client := s.sessions[id][key]; client != nil {
		s.removeSession(client)
		client.close(4003, "node revoked")
	}
	s.broadcast(id, nil, map[string]any{"type": "peer.removed", "public_key": key})
	writeOK(w)
	return nil
}

func checkAffected(result sql.Result, err error, missing string) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return requestError(404, missing)
	}
	return err
}

func parseSubnet(raw string) (netip.Prefix, error) {
	subnet, err := netip.ParsePrefix(strings.TrimSpace(raw))
	if err != nil || !subnet.Addr().Is4() {
		return netip.Prefix{}, requestError(400, "cidr must be a valid IPv4 CIDR")
	}
	if subnet.Bits() > 30 {
		return netip.Prefix{}, requestError(400, "cidr prefix must be between 0 and 30")
	}
	return subnet.Masked(), nil
}

func reassignAddresses(subnet netip.Prefix, nodes []storedNode) ([]string, error) {
	broadcast := subnet.Addr().As4()
	for bit := subnet.Bits(); bit < 32; bit++ {
		broadcast[bit/8] |= byte(128 >> (bit % 8))
	}
	last := netip.AddrFrom4(broadcast)
	used := make(map[netip.Addr]bool, len(nodes))
	addresses := make([]string, len(nodes))
	for i, node := range nodes {
		ip, _, _ := strings.Cut(node.Address, "/")
		address, err := netip.ParseAddr(ip)
		if err == nil && subnet.Contains(address) && address != subnet.Addr() && address != last && !used[address] {
			used[address] = true
			addresses[i] = netip.PrefixFrom(address, 32).String()
		}
	}
	next := subnet.Addr().Next()
	for i, current := range addresses {
		if current != "" {
			continue
		}
		for next != last && used[next] {
			next = next.Next()
		}
		if next == last {
			return nil, requestError(409, fmt.Sprintf("network %s has no available addresses", subnet))
		}
		addresses[i] = netip.PrefixFrom(next, 32).String()
		next = next.Next()
	}
	return addresses, nil
}

func normalizeKey(value string) (string, error) {
	value = strings.TrimSpace(strings.ToLower(value))
	if value == "" {
		return "", requestError(400, "public_key is required")
	}
	if !publicKeyPattern.MatchString(value) || strings.Trim(value, "0") == "" {
		return "", requestError(400, "public_key must be a non-zero 32-byte hex key")
	}
	return value, nil
}

func (n storedNode) public() publicNode {
	candidates := n.EndpointCandidates
	endpoint := ""
	if len(candidates) > 0 {
		endpoint = candidates[0].Address
	} else {
		candidates = []control.EndpointCandidate{}
	}
	return publicNode{
		PublicKey: n.PublicKey, NodeName: n.NodeName, Address: n.Address, Endpoint: endpoint,
		EndpointCandidates: candidates, LastSeenAt: n.LastSeenAt, ExpiresAt: n.ExpiresAt,
		Online: n.Online && n.ExpiresAt > timestampNow(),
	}
}

// add an unassigned entry after reserving every existing address
func allocateAddress(subnet netip.Prefix, nodes []storedNode) (string, error) {
	addresses, err := reassignAddresses(subnet, append(nodes, storedNode{}))
	if err != nil {
		return "", err
	}
	return addresses[len(nodes)], nil
}
