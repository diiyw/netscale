package node

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zhuoh/netscale/internal/config"
	"github.com/zhuoh/netscale/internal/control"
)

func TestPrioritizeHealthyControlPlanes(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
		Client: config.ClientConfig{
			HealthCheckTimeout: "1s",
		},
	}

	unhealthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(control.HealthResponse{
			Status:      "ok",
			NetworkID:   "wrong-network",
			NetworkName: "other",
			NetworkCIDR: "10.60.0.0/24",
		})
	}))
	defer unhealthy.Close()

	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(control.HealthResponse{
			Status:      "ok",
			NetworkID:   control.NetworkID(cfg.Network),
			NetworkName: cfg.Network.Name,
			NetworkCIDR: cfg.Network.CIDR,
		})
	}))
	defer healthy.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	ordered := prioritizeHealthyControlPlanes(ctx, cfg, []string{unhealthy.URL, healthy.URL})
	if len(ordered) != 2 {
		t.Fatalf("unexpected candidate count %d", len(ordered))
	}
	if ordered[0] != healthy.URL {
		t.Fatalf("expected healthy endpoint first, got %v", ordered)
	}
}
