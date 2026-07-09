package control

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zhuoh/netscale/internal/config"
)

func TestPersistentRegistryReloadsRegistrations(t *testing.T) {
	cfg := loadServerConfigForTest(t, filepath.Join(t.TempDir(), "state.db"))
	registry, err := newPersistentRegistry(cfg)
	if err != nil {
		t.Fatalf("newPersistentRegistry() error = %v", err)
	}

	networkID := NetworkID(cfg.Network)
	now := time.Now().UTC()
	registration := Registration{
		NetworkID: networkID,
		Node: PeerLease{
			NodeName:           "node-a",
			Address:            "10.50.0.2/32",
			PublicKey:          "peer-a",
			Endpoint:           "198.51.100.10:51820",
			EndpointCandidates: []EndpointCandidate{{Address: "198.51.100.10:51820", Kind: EndpointCandidateKindObserved}},
			LastSeenAt:         now,
		},
		ExpiresAt: now.Add(time.Minute),
	}
	registry.upsert(networkID, registration)
	if err := registry.Close(); err != nil {
		t.Fatalf("registry.Close() error = %v", err)
	}

	reloaded, err := newPersistentRegistry(cfg)
	if err != nil {
		t.Fatalf("reload newPersistentRegistry() error = %v", err)
	}
	defer func() {
		_ = reloaded.Close()
	}()

	snapshot := reloaded.snapshot(networkID)
	if len(snapshot.Registrations) != 1 {
		t.Fatalf("expected 1 registration after reload, got %d", len(snapshot.Registrations))
	}
	got := snapshot.Registrations[0].Node
	if got.NodeName != registration.Node.NodeName || got.Address != registration.Node.Address || got.Endpoint != registration.Node.Endpoint {
		t.Fatalf("unexpected restored registration: %+v", got)
	}
	if len(got.EndpointCandidates) != 1 || got.EndpointCandidates[0].Address != registration.Node.EndpointCandidates[0].Address {
		t.Fatalf("unexpected restored endpoint candidates: %+v", got.EndpointCandidates)
	}
}

func TestPersistentRegistryReloadsTombstones(t *testing.T) {
	cfg := loadServerConfigForTest(t, filepath.Join(t.TempDir(), "state.db"))
	registry, err := newPersistentRegistry(cfg)
	if err != nil {
		t.Fatalf("newPersistentRegistry() error = %v", err)
	}

	networkID := NetworkID(cfg.Network)
	removedAt := time.Now().UTC()
	registry.remove(networkID, "peer-a", removedAt)
	if err := registry.Close(); err != nil {
		t.Fatalf("registry.Close() error = %v", err)
	}

	reloaded, err := newPersistentRegistry(cfg)
	if err != nil {
		t.Fatalf("reload newPersistentRegistry() error = %v", err)
	}
	defer func() {
		_ = reloaded.Close()
	}()

	staleRegistration := Registration{
		NetworkID: networkID,
		Node: PeerLease{
			NodeName:   "node-a",
			Address:    "10.50.0.2/32",
			PublicKey:  "peer-a",
			Endpoint:   "198.51.100.10:51820",
			LastSeenAt: removedAt.Add(-time.Second),
		},
		ExpiresAt: removedAt.Add(time.Minute),
	}
	peers, changed := reloaded.upsertRegistration(networkID, staleRegistration)
	if changed {
		t.Fatalf("expected tombstone to reject stale registration")
	}
	if len(peers) != 0 {
		t.Fatalf("expected no peers when tombstone blocks stale registration, got %d", len(peers))
	}
}

func TestPersistentRegistryReloadsICEOffers(t *testing.T) {
	cfg := loadServerConfigForTest(t, filepath.Join(t.TempDir(), "state.db"))
	registry, err := newPersistentRegistry(cfg)
	if err != nil {
		t.Fatalf("newPersistentRegistry() error = %v", err)
	}

	networkID := NetworkID(cfg.Network)
	expiresAt := time.Now().UTC().Add(time.Minute)
	registry.applyICEOffer(networkID, ICEOffer{
		PublicKey:     "peer-a",
		PeerPublicKey: "peer-b",
		Ufrag:         "ufrag-a",
		Pwd:           "pwd-a",
		Candidates:    []string{"candidate-a"},
		ExpiresAt:     expiresAt,
	})
	if err := registry.Close(); err != nil {
		t.Fatalf("registry.Close() error = %v", err)
	}

	reloaded, err := newPersistentRegistry(cfg)
	if err != nil {
		t.Fatalf("reload newPersistentRegistry() error = %v", err)
	}
	defer func() {
		_ = reloaded.Close()
	}()

	remote := reloaded.upsertICEOffer(networkID, ICEOffer{
		PublicKey:     "peer-b",
		PeerPublicKey: "peer-a",
		Ufrag:         "ufrag-b",
		Pwd:           "pwd-b",
		Candidates:    []string{"candidate-b"},
		ExpiresAt:     expiresAt,
	})
	if remote == nil {
		t.Fatalf("expected remote offer after reload")
	}
	if remote.PublicKey != "peer-a" || len(remote.Candidates) != 1 || remote.Candidates[0] != "candidate-a" {
		t.Fatalf("unexpected restored ICE offer: %+v", remote)
	}
}

func loadServerConfigForTest(t *testing.T, stateDBPath string) *config.Config {
	t.Helper()

	configPath := filepath.Join(t.TempDir(), "netscale.toml")
	payload := []byte("mode = \"server\"\n\n" +
		"[network]\n" +
		"name = \"demo\"\n" +
		"key = \"secret\"\n" +
		"cidr = \"10.50.0.0/24\"\n\n" +
		"[server]\n" +
		"listen = \":18080\"\n" +
		"state_db_path = \"" + stateDBPath + "\"\n")
	if err := os.WriteFile(configPath, payload, 0o600); err != nil {
		t.Fatalf("os.WriteFile() error = %v", err)
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	return cfg
}
