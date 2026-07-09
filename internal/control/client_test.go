package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zhuoh/netscale/internal/config"
)

func TestClientHealth(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != healthPath {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(HealthResponse{
			Status:      "ok",
			NetworkID:   NetworkID(cfg.Network),
			NetworkName: cfg.Network.Name,
			NetworkCIDR: cfg.Network.CIDR,
		})
	}))
	defer server.Close()

	client := NewClientForURL(cfg, server.URL)
	if _, err := client.Health(context.Background(), cfg); err != nil {
		t.Fatalf("Health() error = %v", err)
	}
}

func TestClientHealthRejectsWrongNetwork(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(HealthResponse{
			Status:      "ok",
			NetworkID:   "wrong-network",
			NetworkName: cfg.Network.Name,
			NetworkCIDR: cfg.Network.CIDR,
		})
	}))
	defer server.Close()

	client := NewClientForURL(cfg, server.URL)
	if _, err := client.Health(context.Background(), cfg); err == nil {
		t.Fatalf("expected Health() to reject mismatched network")
	}
}
