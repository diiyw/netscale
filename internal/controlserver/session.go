package controlserver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/coder/websocket"
	"github.com/zhuoh/netscale/internal/control"
)

const relayHeaderBytes = 33

type message struct {
	kind websocket.MessageType
	data []byte
}

type session struct {
	conn      *websocket.Conn
	outgoing  chan message
	stopping  chan struct{}
	networkID string

	node      storedNode
	lastTouch time.Time
	relayFrom time.Time
	relayUsed int
}

func (s *Server) connect(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if !networkIDPattern.MatchString(id) {
		return requestError(404, "route not found")
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return requestError(426, "websocket upgrade required")
	}
	key, err := normalizeKey(r.URL.Query().Get("public_key"))
	if err != nil {
		return err
	}

	s.mu.Lock()
	client, err := s.acceptConnection(w, r, id, key)
	s.mu.Unlock()
	if err != nil || client == nil {
		return err
	}

	defer client.conn.CloseNow()
	defer s.disconnect(client)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go client.writeMessages(ctx)
	for {
		kind, data, err := client.conn.Read(ctx)
		if err != nil {
			return nil
		}
		s.handleMessage(client, kind, data)
	}
}

func (s *Server) acceptConnection(w http.ResponseWriter, r *http.Request, id, key string) (*session, error) {
	if s.closed {
		return nil, requestError(503, "server shutting down")
	}
	node, err := scanNode(s.db.QueryRow(selectNode+" WHERE network_id = ? AND public_key = ?", id, key))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	token := bearerToken(r)
	if err != nil || token == "" || !secureEqual(tokenHash(token), node.DeviceTokenHash) {
		return nil, requestError(401, "invalid device token")
	}
	record, err := s.requireNetwork(id)
	if err != nil {
		return nil, err
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return nil, nil // Accept writes the handshake error to the response.
	}
	conn.SetReadLimit(128 * 1024)

	client := &session{
		conn: conn, outgoing: make(chan message, 64), stopping: make(chan struct{}), networkID: id, node: node,
	}
	if err := s.touch(client, nil); err != nil {
		log.Printf("persist websocket connection: %v", err)
		client.close(websocket.StatusInternalError, "connection initialization failed")
		return nil, nil
	}

	room := s.sessions[id]
	if room == nil {
		room = make(map[string]*session)
		s.sessions[id] = room
	}
	if old := room[key]; old != nil {
		old.close(4001, "replaced by a newer session")
	}
	peers := make([]publicNode, 0, len(room))
	for otherKey, peer := range room {
		if otherKey != key && peer.node.ExpiresAt > timestampNow() {
			peers = append(peers, peer.node.public())
		}
	}
	client.sendJSON(map[string]any{
		"type": "welcome", "network": record.network, "self": client.node.public(), "peers": peers,
		"lease_seconds": int(s.config.lease.Seconds()),
		"relay": map[string]any{
			"protocol": "netscale-relay-v1", "header_bytes": relayHeaderBytes, "max_packet_bytes": s.config.maxRelayPacket,
		},
	})
	room[key] = client
	s.broadcast(id, client, map[string]any{"type": "peer.upsert", "peer": client.node.public()})
	return client, nil
}

func (c *session) writeMessages(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.stopping:
			return
		case msg := <-c.outgoing:
			writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := c.conn.Write(writeCtx, msg.kind, msg.data)
			cancel()
			if err != nil {
				_ = c.conn.CloseNow()
				return
			}
		}
	}
}

func (c *session) sendJSON(value any) {
	data, err := json.Marshal(value)
	if err != nil {
		log.Printf("encode websocket message: %v", err)
		return
	}
	c.send(message{kind: websocket.MessageText, data: data})
}

func (c *session) send(msg message) {
	select {
	case <-c.stopping:
		return
	default:
	}
	select {
	case c.outgoing <- msg:
	default:
		// A slow peer can recover dropped relay packets through WireGuard.
		// Reconnect if it misses a control message so it receives a fresh peer list.
		if msg.kind == websocket.MessageText {
			c.close(websocket.StatusTryAgainLater, "control message queue is full")
		}
	}
}

func (c *session) close(code websocket.StatusCode, reason string) {
	select {
	case <-c.stopping:
		return
	default:
		close(c.stopping)
		go c.conn.Close(code, reason)
	}
}

func (s *Server) broadcast(id string, excluded *session, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		log.Printf("encode peer event: %v", err)
		return
	}
	for _, peer := range s.sessions[id] {
		if peer != excluded {
			peer.send(message{kind: websocket.MessageText, data: data})
		}
	}
}

func (s *Server) closeRoom(id string, code websocket.StatusCode, reason string) {
	for _, peer := range s.sessions[id] {
		peer.close(code, reason)
	}
	delete(s.sessions, id)
}

func (s *Server) removeSession(client *session) {
	room := s.sessions[client.networkID]
	delete(room, client.node.PublicKey)
	if len(room) == 0 {
		delete(s.sessions, client.networkID)
	}
}

func (s *Server) disconnect(client *session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.markOffline(client)
}

func (s *Server) markOffline(client *session) {
	id, key := client.networkID, client.node.PublicKey
	if s.sessions[id][key] != client {
		return
	}
	s.removeSession(client)
	if _, err := s.db.Exec(`UPDATE nodes SET online = 0, expires_at = ?, active_session_id = NULL
		WHERE network_id = ? AND public_key = ?`, timestampNow(), id, key); err != nil {
		log.Printf("persist websocket disconnect: %v", err)
	}
	s.broadcast(id, client, map[string]any{"type": "peer.offline", "public_key": key})
}

func (s *Server) Maintain(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.sweepExpired(timestamp(now))
		}
	}
}

func (s *Server) sweepExpired(now string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	for _, room := range s.sessions {
		for _, client := range room {
			if client.node.ExpiresAt <= now {
				client.close(4000, "lease expired")
				s.markOffline(client)
			}
		}
	}
	if _, err := s.db.Exec("DELETE FROM pending_devices WHERE expires_at <= ?", now); err != nil {
		log.Printf("remove expired device requests: %v", err)
	}
}

func (s *Server) handleMessage(client *session, kind websocket.MessageType, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[client.networkID][client.node.PublicKey] != client {
		return
	}

	var err error
	switch kind {
	case websocket.MessageText:
		err = s.handleControl(client, data)
	case websocket.MessageBinary:
		err = s.handleRelay(client, data)
	}
	if err != nil {
		_, detail := responseError(err)
		client.sendJSON(map[string]any{"type": "error", "error": detail})
	}
}

func (s *Server) handleControl(client *session, data []byte) error {
	if len(data) > maxBodyBytes {
		return requestError(413, "control message is too large")
	}
	var input struct {
		Type       string          `json:"type"`
		Candidates json.RawMessage `json:"endpoint_candidates"`
	}
	if err := json.Unmarshal(data, &input); err != nil {
		return requestError(400, "control message must be valid JSON")
	}
	switch input.Type {
	case "":
		return requestError(400, "control message type is required")
	case "heartbeat":
		if err := s.touch(client, nil); err != nil {
			return err
		}
		client.sendJSON(map[string]any{"type": "heartbeat.ack", "server_time": timestampNow(), "expires_at": client.node.ExpiresAt})
	case "candidates.update":
		candidates, err := normalizeCandidates(input.Candidates)
		if err != nil {
			return err
		}
		if err := s.touch(client, candidates); err != nil {
			return err
		}
		s.broadcast(client.networkID, client, map[string]any{"type": "peer.upsert", "peer": client.node.public()})
		client.sendJSON(map[string]any{"type": "candidates.ack"})
	default:
		return requestError(400, "unsupported control message type "+input.Type)
	}
	return nil
}

func normalizeCandidates(raw json.RawMessage) ([]control.EndpointCandidate, error) {
	var candidates []json.RawMessage
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &candidates); err != nil || len(candidates) > 32 {
			return nil, requestError(400, "endpoint_candidates must contain at most 32 values")
		}
	}
	normalized := make([]control.EndpointCandidate, 0, len(candidates))
	seen := make(map[string]bool, len(candidates))
	for _, raw := range candidates {
		var candidate control.EndpointCandidate
		if bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, &candidate) != nil {
			return nil, requestError(400, "endpoint candidate must be an object")
		}
		candidate.Address = strings.TrimSpace(candidate.Address)
		candidate.Kind = strings.TrimSpace(candidate.Kind)
		address, err := netip.ParseAddrPort(candidate.Address)
		if err != nil || address.Port() == 0 || address.Addr().Zone() != "" {
			value := candidate.Address
			if value == "" {
				value = "<empty>"
			}
			return nil, requestError(400, "invalid endpoint candidate "+value)
		}
		if len(utf16.Encode([]rune(candidate.Kind))) > 32 {
			return nil, requestError(400, "endpoint candidate kind is too long")
		}
		if !seen[candidate.Address] {
			seen[candidate.Address] = true
			normalized = append(normalized, candidate)
		}
	}
	return normalized, nil
}

func (s *Server) touch(client *session, candidates []control.EndpointCandidate) error {
	now := time.Now()
	node := client.node
	node.Online = true
	node.LastSeenAt = timestamp(now)
	node.ExpiresAt = timestamp(now.Add(s.config.lease))
	if candidates != nil {
		node.EndpointCandidates = candidates
	}
	jsonCandidates, err := json.Marshal(node.EndpointCandidates)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE nodes SET online = 1, last_seen_at = ?, expires_at = ?, endpoint_candidates = ?
		WHERE network_id = ? AND public_key = ?`,
		node.LastSeenAt, node.ExpiresAt, string(jsonCandidates), client.networkID, node.PublicKey)
	if err != nil {
		return err
	}
	client.node = node
	client.lastTouch = now
	return nil
}

func (s *Server) handleRelay(client *session, frame []byte) error {
	if len(frame) < relayHeaderBytes || frame[0] != 1 {
		return requestError(400, "invalid relay frame")
	}
	size := len(frame) - relayHeaderBytes
	if size == 0 || size > s.config.maxRelayPacket {
		return requestError(413, "relay payload size is invalid")
	}
	target := hex.EncodeToString(frame[1:relayHeaderBytes])
	if target == client.node.PublicKey {
		return requestError(400, "relay target must identify another node")
	}
	now := time.Now()
	if now.Sub(client.relayFrom) >= time.Minute {
		client.relayFrom, client.relayUsed = now, 0
	}
	if size > s.config.maxRelayPerMin-client.relayUsed {
		client.relayUsed = s.config.maxRelayPerMin
		return requestError(429, "relay rate limit exceeded")
	}
	client.relayUsed += size
	if receiver := s.sessions[client.networkID][target]; receiver != nil {
		if _, err := hex.Decode(frame[1:relayHeaderBytes], []byte(client.node.PublicKey)); err != nil {
			return fmt.Errorf("encode relay sender: %w", err)
		}
		receiver.send(message{kind: websocket.MessageBinary, data: frame})
	}
	if now.Sub(client.lastTouch) >= s.config.lease/3 {
		return s.touch(client, nil)
	}
	return nil
}
