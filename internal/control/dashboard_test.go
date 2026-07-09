package control

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zhuoh/netscale/internal/config"
)

func TestBuildNodesResponseListsOnlineAndOfflineNodes(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
	}
	registry := newRegistry()
	networkID := NetworkID(cfg.Network)
	now := time.Now().UTC()

	registry.upsert(networkID, Registration{
		NetworkID: networkID,
		Node: PeerLease{
			NodeName:   "node-a",
			Address:    "10.50.0.2/32",
			PublicKey:  "peer-a",
			Endpoint:   "198.51.100.10:51820",
			LastSeenAt: now,
		},
		ExpiresAt: now.Add(time.Minute),
	})
	registry.remove(networkID, "peer-a", now.Add(10*time.Second))

	response := buildNodesResponse(cfg, registry)
	if response.NetworkName != "demo" || response.NetworkCIDR != "10.50.0.0/24" {
		t.Fatalf("unexpected network metadata: %+v", response)
	}
	if len(response.Nodes) != 1 {
		t.Fatalf("expected 1 node, got %d", len(response.Nodes))
	}

	node := response.Nodes[0]
	if node.Status != "offline" {
		t.Fatalf("expected offline node, got %q", node.Status)
	}
	if node.NodeName != "node-a" || node.Address != "10.50.0.2/32" {
		t.Fatalf("unexpected node metadata: %+v", node)
	}
	if node.OnlineAt == nil || !node.OnlineAt.Equal(now) {
		t.Fatalf("unexpected online time: %+v", node.OnlineAt)
	}
	if node.OfflineAt == nil || !node.OfflineAt.Equal(now.Add(10*time.Second)) {
		t.Fatalf("unexpected offline time: %+v", node.OfflineAt)
	}
}

func TestRegistryListNodesSortsOnlineFirst(t *testing.T) {
	registry := newRegistry()
	networkID := "network-1"
	now := time.Now().UTC()

	registry.upsert(networkID, Registration{
		NetworkID: networkID,
		Node: PeerLease{
			NodeName:   "node-b",
			Address:    "10.50.0.3/32",
			PublicKey:  "peer-b",
			LastSeenAt: now,
		},
		ExpiresAt: now.Add(time.Minute),
	})
	registry.removeTombstone(networkID, Tombstone{
		PublicKey: "peer-a",
		NodeName:  "node-a",
		Address:   "10.50.0.2/32",
		RemovedAt: now.Add(-time.Minute),
	})

	nodes := registry.listNodes(networkID, now)
	if len(nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(nodes))
	}
	if nodes[0].Status != "online" || nodes[0].NodeName != "node-b" {
		t.Fatalf("expected online node first, got %+v", nodes[0])
	}
	if nodes[1].Status != "offline" || nodes[1].NodeName != "node-a" {
		t.Fatalf("expected offline node second, got %+v", nodes[1])
	}
}

func TestAuthorizeAdminRequest(t *testing.T) {
	cfg := &config.Config{}
	req := httptest.NewRequest(http.MethodGet, "/v1/nodes", nil)
	if !authorizeAdminRequest(cfg, req) {
		t.Fatalf("expected empty admin password to allow access")
	}

	cfg.Server.AdminPassword = "secret"
	if authorizeAdminRequest(cfg, req) {
		t.Fatalf("expected missing password to be rejected")
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/nodes", nil)
	req.Header.Set(adminPasswordHeader, "wrong")
	if authorizeAdminRequest(cfg, req) {
		t.Fatalf("expected wrong header password to be rejected")
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/nodes", nil)
	req.Header.Set(adminPasswordHeader, "secret")
	if !authorizeAdminRequest(cfg, req) {
		t.Fatalf("expected matching header password to be allowed")
	}

	req = httptest.NewRequest(http.MethodGet, "/v1/nodes", nil)
	req.SetBasicAuth("admin", "secret")
	if !authorizeAdminRequest(cfg, req) {
		t.Fatalf("expected matching basic auth password to be allowed")
	}
}

func TestNodesRouteRequiresAdminPassword(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
		Server: config.ServerConfig{
			AdminPassword: "secret",
		},
	}

	mux := http.NewServeMux()
	registerNodeRoutes(mux, cfg, newRegistry())

	req := httptest.NewRequest(http.MethodGet, nodesPath, nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthorized without password, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, nodesPath, nil)
	req.Header.Set(adminPasswordHeader, "secret")
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected OK with password, got %d", w.Code)
	}
}
