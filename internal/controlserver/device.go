package controlserver

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/zhuoh/netscale/dashboard"
)

const (
	deviceTTL        = 10 * time.Minute
	userCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

func (s *Server) startDevice(w http.ResponseWriter, r *http.Request) error {
	var input struct {
		PublicKey string `json:"public_key"`
		NodeName  string `json:"node_name"`
	}
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	key, err := normalizeKey(input.PublicKey)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(input.NodeName)
	if name == "" || len(utf16.Encode([]rune(name))) > 128 {
		return requestError(400, "node_name must contain between 1 and 128 characters")
	}
	deviceCode := randomToken()
	userCode, err := s.createPending(deviceCode, key, name)
	if err != nil {
		return err
	}

	activate := s.externalURL(r)
	activate.Path = "/activate"
	verificationURI := activate.String()
	activate.RawQuery = url.Values{"user_code": {userCode}}.Encode()
	writeJSON(w, 200, map[string]any{
		"device_code": deviceCode, "user_code": userCode, "expires_in": int(deviceTTL.Seconds()),
		"interval": 2, "verification_uri": verificationURI, "verification_uri_complete": activate.String(),
	})
	return nil
}

func (s *Server) createPending(deviceCode, key, name string) (string, error) {
	now, hash := time.Now(), tokenHash(deviceCode)
	for range 8 {
		var raw [8]byte
		rand.Read(raw[:])
		for index, value := range raw {
			raw[index] = userCodeAlphabet[int(value)%len(userCodeAlphabet)]
		}
		code := string(raw[:4]) + "-" + string(raw[4:])
		result, err := s.db.Exec(`INSERT INTO pending_devices
			(device_code_hash, user_code, public_key, node_name, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(user_code) DO NOTHING`,
			hash, code, key, name, timestamp(now), timestamp(now.Add(deviceTTL)))
		if err != nil {
			return "", err
		}
		count, err := result.RowsAffected()
		if err != nil {
			return "", err
		}
		if count == 1 {
			return code, nil
		}
	}
	return "", requestError(503, "unable to allocate a device authorization code")
}

type activationPage struct {
	UserCode  string
	NodeName  string
	KeyPrefix string
	Error     string
	Approved  bool
}

func renderActivation(w http.ResponseWriter, status int, page activationPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = dashboard.ActivationPage.ExecuteTemplate(w, "activate.html", page)
}

func normalizeUserCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

func (s *Server) lookupPending(code string) (pendingDevice, error) {
	pending, err := scanPending(s.db.QueryRow(selectPending+" WHERE user_code = ?", code))
	if errors.Is(err, sql.ErrNoRows) {
		return pending, requestError(404, "This device request is invalid or expired.")
	}
	if err == nil && pending.ExpiresAt <= timestampNow() {
		return pending, requestError(410, "This device request is invalid or expired.")
	}
	return pending, err
}

func (s *Server) showAuthorization(w http.ResponseWriter, r *http.Request) {
	code := normalizeUserCode(r.URL.Query().Get("user_code"))
	if code == "" {
		renderActivation(w, 400, activationPage{Error: "Missing device code."})
		return
	}
	pending, err := s.lookupPending(code)
	if err != nil {
		status, message := responseError(err)
		renderActivation(w, status, activationPage{Error: message})
		return
	}
	renderActivation(w, 200, activationPage{
		UserCode: pending.UserCode, NodeName: pending.NodeName, KeyPrefix: pending.PublicKey[:min(16, len(pending.PublicKey))],
		Approved: pending.Result != nil,
	})
}

func (s *Server) approveDevice(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	var err error
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		err = r.ParseMultipartForm(maxBodyBytes)
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
	} else {
		err = r.ParseForm()
	}
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			renderActivation(w, 413, activationPage{Error: "request body is too large"})
		} else {
			renderActivation(w, 400, activationPage{Error: "Unable to read authorization form."})
		}
		return
	}
	code := normalizeUserCode(r.PostForm.Get("user_code"))
	invite := strings.TrimSpace(r.PostForm.Get("invite_code"))
	s.mu.Lock()
	pending, err := s.enrollDevice(r, code, invite)
	s.mu.Unlock()
	if err != nil {
		status, message := responseError(err)
		renderActivation(w, status, activationPage{
			UserCode: pending.UserCode, NodeName: pending.NodeName, KeyPrefix: pending.PublicKey[:min(16, len(pending.PublicKey))],
			Error: message,
		})
		return
	}
	renderActivation(w, 200, activationPage{Approved: true})
}

func (s *Server) enrollDevice(r *http.Request, code, invite string) (pendingDevice, error) {
	pending, err := s.lookupPending(code)
	if err != nil {
		return pending, err
	}
	if pending.Result != nil {
		return pending, nil
	}
	id, joinToken, ok := strings.Cut(invite, ".")
	if !ok || !networkIDPattern.MatchString(id) || len(joinToken) < 32 {
		return pending, requestError(400, "Network invite code is invalid.")
	}
	networkRecord, err := s.requireNetwork(id)
	if err != nil {
		return pending, err
	}
	if !secureEqual(tokenHash(joinToken), networkRecord.JoinTokenHash) {
		return pending, requestError(401, "invalid join token")
	}
	var enrolled bool
	err = s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM nodes WHERE network_id = ? AND public_key = ?)",
		id, pending.PublicKey).Scan(&enrolled)
	if err != nil {
		return pending, err
	}
	if enrolled {
		return pending, requestError(409, "node is already enrolled; revoke it before enrolling again")
	}
	subnet, err := parseSubnet(networkRecord.CIDR)
	if err != nil {
		return pending, err
	}
	nodes, err := listNodes(s.db, id)
	if err != nil {
		return pending, err
	}
	address, err := allocateAddress(subnet, nodes)
	if err != nil {
		return pending, err
	}

	token, now := randomToken(), timestampNow()
	node := storedNode{
		PublicKey: pending.PublicKey, NodeName: pending.NodeName, Address: address, DeviceTokenHash: tokenHash(token),
		CreatedAt: now, LastSeenAt: now, ExpiresAt: now,
	}
	base := s.externalURL(r)
	auth := authorization{
		ControlURL: base.String(), WebSocketURL: s.connectURL(r, id), DeviceToken: token,
		Network: networkRecord.network, Node: node.public(),
		STUNServers: s.config.STUNServers, Settings: s.config.settings,
	}
	result, err := json.Marshal(auth)
	if err != nil {
		return pending, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return pending, err
	}
	defer tx.Rollback()
	if err := insertNode(tx, id, node); err != nil {
		return pending, err
	}
	if _, err := tx.Exec("UPDATE pending_devices SET result = ? WHERE device_code_hash = ?", string(result), pending.DeviceCodeHash); err != nil {
		return pending, err
	}
	return pending, tx.Commit()
}

func (s *Server) pollDevice(w http.ResponseWriter, r *http.Request) error {
	var input struct {
		DeviceCode string `json:"device_code"`
	}
	if err := readJSON(w, r, &input); err != nil {
		return err
	}
	if input.DeviceCode == "" {
		return requestError(400, "device_code is required")
	}

	s.mu.Lock()
	result, err := s.takeAuthorization(tokenHash(input.DeviceCode))
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if result == nil {
		writeJSON(w, 202, map[string]string{"status": "authorization_pending"})
	} else {
		writeJSON(w, 200, result)
	}
	return nil
}

func (s *Server) takeAuthorization(hash string) (*authorization, error) {
	pending, err := scanPending(s.db.QueryRow(selectPending+" WHERE device_code_hash = ?", hash))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, requestError(400, "device authorization is invalid or expired")
	}
	if err != nil {
		return nil, err
	}
	expired := pending.ExpiresAt <= timestampNow()
	if pending.Result == nil && !expired {
		return nil, nil
	}
	result := pending.Result
	if !expired {
		record, err := scanNetwork(s.db.QueryRow(selectNetwork+" WHERE network_id = ?", result.Network.ID))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			var address string
			err := s.db.QueryRow("SELECT address FROM nodes WHERE network_id = ? AND public_key = ?", record.ID, result.Node.PublicKey).Scan(&address)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if err == nil {
				result.Network = record.network
				result.Node.Address = address
			}
		}
	}
	if _, err := s.db.Exec("DELETE FROM pending_devices WHERE device_code_hash = ?", hash); err != nil {
		return nil, err
	}
	if expired {
		return nil, requestError(400, "device authorization expired")
	}
	return result, nil
}
