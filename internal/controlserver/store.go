package controlserver

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/zhuoh/netscale/internal/control"
	_ "modernc.org/sqlite"
)

type network struct {
	ID        string `json:"networkId"`
	Name      string `json:"name"`
	CIDR      string `json:"cidr"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type storedNetwork struct {
	network
	JoinTokenHash string `json:"joinTokenHash"`
}

type storedNode struct {
	PublicKey          string                      `json:"publicKey"`
	NodeName           string                      `json:"nodeName"`
	Address            string                      `json:"address"`
	DeviceTokenHash    string                      `json:"deviceTokenHash"`
	EndpointCandidates []control.EndpointCandidate `json:"endpointCandidates"`
	CreatedAt          string                      `json:"createdAt"`
	LastSeenAt         string                      `json:"lastSeenAt"`
	ExpiresAt          string                      `json:"expiresAt"`
	Online             bool                        `json:"online"`
}

type publicNode struct {
	PublicKey          string                      `json:"public_key"`
	NodeName           string                      `json:"node_name"`
	Address            string                      `json:"address"`
	Endpoint           string                      `json:"endpoint"`
	EndpointCandidates []control.EndpointCandidate `json:"endpoint_candidates"`
	LastSeenAt         string                      `json:"last_seen_at"`
	ExpiresAt          string                      `json:"expires_at"`
	Online             bool                        `json:"online"`
}

type authorization struct {
	ControlURL   string          `json:"control_url"`
	WebSocketURL string          `json:"websocket_url"`
	DeviceToken  string          `json:"device_token"`
	Network      network         `json:"network"`
	Node         publicNode      `json:"node"`
	STUNServers  []string        `json:"stun_servers"`
	Settings     runtimeSettings `json:"settings"`
}

type runtimeSettings struct {
	InterfaceName       string `json:"interface_name"`
	ListenPort          int    `json:"listen_port"`
	MTU                 int    `json:"mtu"`
	PersistentKeepalive int    `json:"persistent_keepalive_seconds"`
}

type pendingDevice struct {
	DeviceCodeHash string         `json:"deviceCodeHash"`
	UserCode       string         `json:"userCode"`
	PublicKey      string         `json:"publicKey"`
	NodeName       string         `json:"nodeName"`
	CreatedAt      string         `json:"createdAt"`
	ExpiresAt      string         `json:"expiresAt"`
	Result         *authorization `json:"result"`
}

const schema = `
	CREATE TABLE networks (
		network_id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		cidr TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		join_token_hash TEXT NOT NULL
	);
	CREATE TABLE nodes (
		network_id TEXT NOT NULL REFERENCES networks(network_id) ON DELETE CASCADE,
		public_key TEXT NOT NULL,
		node_name TEXT NOT NULL,
		address TEXT NOT NULL,
		device_token_hash TEXT NOT NULL,
		endpoint_candidates TEXT NOT NULL,
		created_at TEXT NOT NULL,
		last_seen_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		online INTEGER NOT NULL CHECK (online IN (0, 1)),
		active_session_id TEXT,
		PRIMARY KEY (network_id, public_key)
	);
	CREATE TABLE pending_devices (
		device_code_hash TEXT PRIMARY KEY,
		user_code TEXT NOT NULL UNIQUE,
		public_key TEXT NOT NULL,
		node_name TEXT NOT NULL,
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		result TEXT
	);
	CREATE INDEX pending_devices_expires_at_idx ON pending_devices(expires_at);
`

func openDatabase(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	path, legacy, err := dataPaths(abs)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	chmodErr := file.Chmod(0o600)
	if err := errors.Join(chmodErr, file.Close()); err != nil {
		return nil, err
	}

	slashPath := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" && !strings.HasPrefix(slashPath, "/") {
		slashPath = "/" + slashPath
	}
	dsn := url.URL{Scheme: "file", Path: slashPath, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initializeDatabase(db, legacy); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func dataPaths(path string) (database, legacy string, err error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	} else if err == nil {
		// The old JSON writer always starts the file with an opening brace.
		var header [16]byte
		n, readErr := io.ReadFull(file, header[:])
		_ = file.Close()
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return "", "", readErr
		}
		if bytes.HasPrefix(bytes.TrimSpace(header[:n]), []byte("{")) {
			base, hasJSONSuffix := strings.CutSuffix(path, ".json")
			if !hasJSONSuffix {
				base = path
			}
			return base + ".db", path, nil
		}
	}
	if err != nil {
		return "", "", err
	}
	if base, ok := strings.CutSuffix(path, ".db"); ok {
		legacy = base + ".json"
	}
	return path, legacy, nil
}

func initializeDatabase(db *sql.DB, legacy string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		var hasSchema bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type = 'table' AND name = 'networks')`).Scan(&hasSchema); err != nil {
			return err
		}
		if !hasSchema {
			if _, err := tx.Exec(schema); err != nil {
				return err
			}
			if legacy != "" {
				if err := importLegacy(tx, legacy); err != nil {
					return fmt.Errorf("migrate %s: %w", legacy, err)
				}
			}
		}
		if _, err := tx.Exec("PRAGMA user_version = 1"); err != nil {
			return err
		}
	case 1:
	default:
		return fmt.Errorf("unsupported SQLite schema version %d", version)
	}

	if _, err := tx.Exec(`UPDATE nodes SET online = 0, expires_at = ?, active_session_id = NULL`, timestampNow()); err != nil {
		return err
	}
	return tx.Commit()
}

func importLegacy(tx *sql.Tx, path string) error {
	payload, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state struct {
		Version int `json:"version"`
		Rooms   map[string]struct {
			Meta  storedNetwork         `json:"meta"`
			Nodes map[string]storedNode `json:"nodes"`
		} `json:"rooms"`
		PendingDevices map[string]pendingDevice `json:"pendingDevices"`
	}
	if err := json.Unmarshal(payload, &state); err != nil {
		return err
	}
	if state.Version != 1 || state.Rooms == nil || state.PendingDevices == nil {
		return errors.New("unsupported JSON data format")
	}
	for _, room := range state.Rooms {
		if err := insertNetwork(tx, room.Meta); err != nil {
			return err
		}
		for _, node := range room.Nodes {
			if err := insertNode(tx, room.Meta.ID, node); err != nil {
				return err
			}
		}
	}
	for _, pending := range state.PendingDevices {
		result, err := json.Marshal(pending.Result)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO pending_devices
			(device_code_hash, user_code, public_key, node_name, created_at, expires_at, result)
			VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, 'null'))`,
			pending.DeviceCodeHash, pending.UserCode, pending.PublicKey, pending.NodeName,
			pending.CreatedAt, pending.ExpiresAt, string(result)); err != nil {
			return err
		}
	}
	return nil
}

type sqlExecutor interface {
	Exec(string, ...any) (sql.Result, error)
}

func insertNetwork(db sqlExecutor, n storedNetwork) error {
	_, err := db.Exec(`INSERT INTO networks (network_id, name, cidr, created_at, updated_at, join_token_hash)
		VALUES (?, ?, ?, ?, ?, ?)`, n.ID, n.Name, n.CIDR, n.CreatedAt, n.UpdatedAt, n.JoinTokenHash)
	return err
}

func insertNode(db sqlExecutor, id string, n storedNode) error {
	candidates, err := json.Marshal(n.EndpointCandidates)
	if err != nil {
		return err
	}
	_, err = db.Exec(`INSERT INTO nodes (network_id, public_key, node_name, address, device_token_hash,
		endpoint_candidates, created_at, last_seen_at, expires_at, online)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, n.PublicKey, n.NodeName, n.Address,
		n.DeviceTokenHash, string(candidates), n.CreatedAt, n.LastSeenAt, n.ExpiresAt, n.Online)
	return err
}

const selectNetwork = `SELECT network_id, name, cidr, created_at, updated_at, join_token_hash FROM networks`
const selectNode = `SELECT public_key, node_name, address, device_token_hash, endpoint_candidates,
	created_at, last_seen_at, expires_at, online FROM nodes`
const selectPending = `SELECT device_code_hash, user_code, public_key, node_name, created_at, expires_at, result FROM pending_devices`

type scanner interface {
	Scan(...any) error
}

func scanNetwork(row scanner) (storedNetwork, error) {
	var n storedNetwork
	err := row.Scan(&n.ID, &n.Name, &n.CIDR, &n.CreatedAt, &n.UpdatedAt, &n.JoinTokenHash)
	return n, err
}

func scanNode(row scanner) (storedNode, error) {
	var n storedNode
	var candidates string
	err := row.Scan(&n.PublicKey, &n.NodeName, &n.Address, &n.DeviceTokenHash, &candidates,
		&n.CreatedAt, &n.LastSeenAt, &n.ExpiresAt, &n.Online)
	if err != nil {
		return n, err
	}
	err = json.Unmarshal([]byte(candidates), &n.EndpointCandidates)
	return n, err
}

func scanPending(row scanner) (pendingDevice, error) {
	var p pendingDevice
	var result sql.NullString
	err := row.Scan(&p.DeviceCodeHash, &p.UserCode, &p.PublicKey, &p.NodeName, &p.CreatedAt, &p.ExpiresAt, &result)
	if err == nil && result.Valid {
		err = json.Unmarshal([]byte(result.String), &p.Result)
	}
	return p, err
}

func listNodes(db *sql.DB, networkID string) ([]storedNode, error) {
	rows, err := db.Query(selectNode+" WHERE network_id = ? ORDER BY rowid", networkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var nodes []storedNode
	for rows.Next() {
		node, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		nodes = append(nodes, node)
	}
	return nodes, rows.Err()
}
