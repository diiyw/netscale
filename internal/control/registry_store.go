package control

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	_ "turso.tech/database/tursogo"

	"github.com/zhuoh/netscale/internal/config"
)

const registrySchema = `
CREATE TABLE IF NOT EXISTS registrations (
	network_id TEXT NOT NULL,
	public_key TEXT NOT NULL,
	node_name TEXT NOT NULL,
	address TEXT NOT NULL,
	endpoint TEXT NOT NULL,
	endpoint_candidates_json TEXT NOT NULL,
	last_seen_at TEXT NOT NULL,
	online_at TEXT NOT NULL DEFAULT '',
	expires_at TEXT NOT NULL,
	PRIMARY KEY (network_id, public_key)
);

CREATE TABLE IF NOT EXISTS tombstones (
	network_id TEXT NOT NULL,
	public_key TEXT NOT NULL,
	node_name TEXT NOT NULL DEFAULT '',
	address TEXT NOT NULL DEFAULT '',
	online_at TEXT NOT NULL DEFAULT '',
	removed_at TEXT NOT NULL,
	PRIMARY KEY (network_id, public_key)
);

CREATE TABLE IF NOT EXISTS ice_offers (
	network_id TEXT NOT NULL,
	pair_id TEXT NOT NULL,
	public_key TEXT NOT NULL,
	peer_public_key TEXT NOT NULL,
	ufrag TEXT NOT NULL,
	pwd TEXT NOT NULL,
	candidates_json TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	PRIMARY KEY (network_id, pair_id, public_key)
);
`

func newPersistentRegistry(cfg *config.Config) (*registry, error) {
	r := newRegistry()

	dbPath := cfg.ServerStateDBPath()
	if dbPath == "" {
		return r, nil
	}

	db, err := sql.Open("turso", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open state db %q: %w", dbPath, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	r.db = db
	if err := r.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := r.loadPersistentState(); err != nil {
		_ = db.Close()
		return nil, err
	}

	now := time.Now().UTC()
	r.cleanup(now, now.Add(-2*cfg.ServerPeerTTL()))
	return r, nil
}

func (r *registry) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	return r.db.Close()
}

func (r *registry) initSchema() error {
	if r.db == nil {
		return nil
	}
	if _, err := r.db.Exec(registrySchema); err != nil {
		return fmt.Errorf("init state db schema: %w", err)
	}
	if err := r.ensureColumn("registrations", "online_at"); err != nil {
		return err
	}
	if err := r.ensureColumn("tombstones", "node_name"); err != nil {
		return err
	}
	if err := r.ensureColumn("tombstones", "address"); err != nil {
		return err
	}
	if err := r.ensureColumn("tombstones", "online_at"); err != nil {
		return err
	}
	return nil
}

func (r *registry) ensureColumn(tableName, targetColumn string) error {
	rows, err := r.db.Query(fmt.Sprintf(`PRAGMA table_info(%s)`, tableName))
	if err != nil {
		return fmt.Errorf("inspect %s schema: %w", tableName, err)
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var columnName, columnType string
		var notNull int
		var defaultValue any
		var primaryKey int
		if err := rows.Scan(&cid, &columnName, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return fmt.Errorf("scan tombstones schema: %w", err)
		}
		if columnName == targetColumn {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate %s schema: %w", tableName, err)
	}

	if _, err := r.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s TEXT NOT NULL DEFAULT ''`, tableName, targetColumn)); err != nil {
		return fmt.Errorf("migrate %s.%s: %w", tableName, targetColumn, err)
	}
	return nil
}

func (r *registry) loadPersistentState() error {
	if r.db == nil {
		return nil
	}

	if err := r.loadRegistrations(); err != nil {
		return err
	}
	if err := r.loadTombstones(); err != nil {
		return err
	}
	if err := r.loadICEOffers(); err != nil {
		return err
	}
	return nil
}

func (r *registry) loadRegistrations() error {
	rows, err := r.db.Query(`
		SELECT network_id, public_key, node_name, address, endpoint, endpoint_candidates_json, last_seen_at, online_at, expires_at
		FROM registrations
	`)
	if err != nil {
		return fmt.Errorf("load registrations: %w", err)
	}
	defer rows.Close()

	r.mu.Lock()
	defer r.mu.Unlock()

	for rows.Next() {
		var (
			networkID      string
			publicKey      string
			nodeName       string
			address        string
			endpoint       string
			candidatesJSON string
			lastSeenRaw    string
			onlineRaw      string
			expiresRaw     string
		)
		if err := rows.Scan(&networkID, &publicKey, &nodeName, &address, &endpoint, &candidatesJSON, &lastSeenRaw, &onlineRaw, &expiresRaw); err != nil {
			return fmt.Errorf("scan registration: %w", err)
		}

		lastSeenAt, err := parseStoredTime(lastSeenRaw)
		if err != nil {
			return fmt.Errorf("parse registration last_seen_at for %s/%s: %w", networkID, publicKey, err)
		}
		onlineAt, err := parseOptionalStoredTime(onlineRaw)
		if err != nil {
			return fmt.Errorf("parse registration online_at for %s/%s: %w", networkID, publicKey, err)
		}
		if onlineAt.IsZero() {
			onlineAt = lastSeenAt
		}
		expiresAt, err := parseStoredTime(expiresRaw)
		if err != nil {
			return fmt.Errorf("parse registration expires_at for %s/%s: %w", networkID, publicKey, err)
		}

		var candidates []EndpointCandidate
		if err := unmarshalJSONText(candidatesJSON, &candidates); err != nil {
			return fmt.Errorf("decode registration candidates for %s/%s: %w", networkID, publicKey, err)
		}

		if _, ok := r.networks[networkID]; !ok {
			r.networks[networkID] = make(map[string]Registration)
		}
		r.networks[networkID][publicKey] = Registration{
			NetworkID: networkID,
			Node: PeerLease{
				NodeName:           nodeName,
				Address:            address,
				PublicKey:          publicKey,
				Endpoint:           endpoint,
				EndpointCandidates: candidates,
				LastSeenAt:         lastSeenAt,
			},
			OnlineAt:  onlineAt,
			ExpiresAt: expiresAt,
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate registrations: %w", err)
	}
	return nil
}

func (r *registry) loadTombstones() error {
	rows, err := r.db.Query(`
		SELECT network_id, public_key, node_name, address, online_at, removed_at
		FROM tombstones
	`)
	if err != nil {
		return fmt.Errorf("load tombstones: %w", err)
	}
	defer rows.Close()

	r.mu.Lock()
	defer r.mu.Unlock()

	for rows.Next() {
		var networkID, publicKey, nodeName, address, onlineRaw, removedRaw string
		if err := rows.Scan(&networkID, &publicKey, &nodeName, &address, &onlineRaw, &removedRaw); err != nil {
			return fmt.Errorf("scan tombstone: %w", err)
		}

		onlineAt, err := parseOptionalStoredTime(onlineRaw)
		if err != nil {
			return fmt.Errorf("parse tombstone online_at for %s/%s: %w", networkID, publicKey, err)
		}
		removedAt, err := parseStoredTime(removedRaw)
		if err != nil {
			return fmt.Errorf("parse tombstone removed_at for %s/%s: %w", networkID, publicKey, err)
		}

		if _, ok := r.tombstones[networkID]; !ok {
			r.tombstones[networkID] = make(map[string]Tombstone)
		}
		r.tombstones[networkID][publicKey] = Tombstone{
			PublicKey: publicKey,
			NodeName:  nodeName,
			Address:   address,
			OnlineAt:  onlineAt,
			RemovedAt: removedAt,
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate tombstones: %w", err)
	}
	return nil
}

func (r *registry) loadICEOffers() error {
	rows, err := r.db.Query(`
		SELECT network_id, pair_id, public_key, peer_public_key, ufrag, pwd, candidates_json, expires_at
		FROM ice_offers
	`)
	if err != nil {
		return fmt.Errorf("load ICE offers: %w", err)
	}
	defer rows.Close()

	r.mu.Lock()
	defer r.mu.Unlock()

	for rows.Next() {
		var (
			networkID      string
			pairID         string
			publicKey      string
			peerPublicKey  string
			ufrag          string
			pwd            string
			candidatesJSON string
			expiresRaw     string
		)
		if err := rows.Scan(&networkID, &pairID, &publicKey, &peerPublicKey, &ufrag, &pwd, &candidatesJSON, &expiresRaw); err != nil {
			return fmt.Errorf("scan ICE offer: %w", err)
		}

		expiresAt, err := parseStoredTime(expiresRaw)
		if err != nil {
			return fmt.Errorf("parse ICE offer expires_at for %s/%s: %w", networkID, publicKey, err)
		}

		var candidates []string
		if err := unmarshalJSONText(candidatesJSON, &candidates); err != nil {
			return fmt.Errorf("decode ICE candidates for %s/%s: %w", networkID, publicKey, err)
		}

		if _, ok := r.iceOffers[networkID]; !ok {
			r.iceOffers[networkID] = make(map[string]map[string]ICEOffer)
		}
		if _, ok := r.iceOffers[networkID][pairID]; !ok {
			r.iceOffers[networkID][pairID] = make(map[string]ICEOffer)
		}
		r.iceOffers[networkID][pairID][publicKey] = ICEOffer{
			PublicKey:     publicKey,
			PeerPublicKey: peerPublicKey,
			Ufrag:         ufrag,
			Pwd:           pwd,
			Candidates:    candidates,
			ExpiresAt:     expiresAt,
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate ICE offers: %w", err)
	}
	return nil
}

func (r *registry) flushLocked() error {
	if r.db == nil {
		return nil
	}

	tx, err := r.db.Begin()
	if err != nil {
		return fmt.Errorf("begin state db transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback()
	}()

	if _, err := tx.Exec(`DELETE FROM registrations`); err != nil {
		return fmt.Errorf("clear registrations: %w", err)
	}
	for networkID, peers := range r.networks {
		for publicKey, registration := range peers {
			candidatesJSON, err := marshalJSONText(registration.Node.EndpointCandidates)
			if err != nil {
				return fmt.Errorf("encode registration candidates for %s/%s: %w", networkID, publicKey, err)
			}
			if _, err := tx.Exec(`
				INSERT INTO registrations (
					network_id, public_key, node_name, address, endpoint, endpoint_candidates_json, last_seen_at, online_at, expires_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			`,
				networkID,
				publicKey,
				registration.Node.NodeName,
				registration.Node.Address,
				registration.Node.Endpoint,
				candidatesJSON,
				registration.Node.LastSeenAt.UTC().Format(time.RFC3339Nano),
				registration.onlineAt().UTC().Format(time.RFC3339Nano),
				registration.ExpiresAt.UTC().Format(time.RFC3339Nano),
			); err != nil {
				return fmt.Errorf("insert registration for %s/%s: %w", networkID, publicKey, err)
			}
		}
	}

	if _, err := tx.Exec(`DELETE FROM tombstones`); err != nil {
		return fmt.Errorf("clear tombstones: %w", err)
	}
	for networkID, tombstones := range r.tombstones {
		for publicKey, tombstone := range tombstones {
			if _, err := tx.Exec(`
				INSERT INTO tombstones (network_id, public_key, node_name, address, online_at, removed_at)
				VALUES (?, ?, ?, ?, ?, ?)
			`,
				networkID,
				publicKey,
				tombstone.NodeName,
				tombstone.Address,
				formatOptionalStoredTime(tombstone.OnlineAt),
				tombstone.RemovedAt.UTC().Format(time.RFC3339Nano),
			); err != nil {
				return fmt.Errorf("insert tombstone for %s/%s: %w", networkID, publicKey, err)
			}
		}
	}

	if _, err := tx.Exec(`DELETE FROM ice_offers`); err != nil {
		return fmt.Errorf("clear ICE offers: %w", err)
	}
	for networkID, pairs := range r.iceOffers {
		for pairID, offers := range pairs {
			for publicKey, offer := range offers {
				candidatesJSON, err := marshalJSONText(offer.Candidates)
				if err != nil {
					return fmt.Errorf("encode ICE candidates for %s/%s: %w", networkID, publicKey, err)
				}
				if _, err := tx.Exec(`
					INSERT INTO ice_offers (
						network_id, pair_id, public_key, peer_public_key, ufrag, pwd, candidates_json, expires_at
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
				`,
					networkID,
					pairID,
					publicKey,
					offer.PeerPublicKey,
					offer.Ufrag,
					offer.Pwd,
					candidatesJSON,
					offer.ExpiresAt.UTC().Format(time.RFC3339Nano),
				); err != nil {
					return fmt.Errorf("insert ICE offer for %s/%s: %w", networkID, publicKey, err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit state db transaction: %w", err)
	}
	return nil
}

func parseStoredTime(value string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
}

func parseOptionalStoredTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	return parseStoredTime(value)
}

func formatOptionalStoredTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func marshalJSONText(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func unmarshalJSONText(raw string, target any) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	return json.Unmarshal([]byte(raw), target)
}
