package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadCombinedConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "netscale.toml")

	content := `
mode = "both"

[network]
name = "demo"
key = "shared-secret"
cidr = "10.88.0.0/24"

[server]
listen = ":8080"
peer_ttl = "90s"
cleanup_interval = "30s"

[client]
node_name = "node-a"
interface = "netscale0"
address = "10.88.0.2/32"
routes = ["10.88.0.3/32"]
listen_port = 51820
private_key = "8859ecfd504fb26af5d64d9d6bd5aec349e6771ecf8ed02720ab09d8253a1377"
persistent_keepalive_seconds = 25
register_interval = "20s"
mtu = 1420
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Mode != ModeBoth {
		t.Fatalf("expected mode %q, got %q", ModeBoth, cfg.Mode)
	}
	if cfg.Server.Listen != ":8080" {
		t.Fatalf("expected server listen to be preserved")
	}
	if cfg.Client.NodeName != "node-a" {
		t.Fatalf("expected client node name to be preserved")
	}
	if len(cfg.ClientRoutes()) != 1 || cfg.ClientRoutes()[0] != "10.88.0.3/32" {
		t.Fatalf("expected configured client routes to be preserved")
	}
	if cfg.Client.ActiveControlURL != "http://127.0.0.1:8080" {
		t.Fatalf("expected derived client control url, got %q", cfg.Client.ActiveControlURL)
	}
	if !cfg.RunsServer() || !cfg.RunsClient() {
		t.Fatalf("expected both server and client to be enabled")
	}
}

func TestLoadCombinedConfigDerivesHTTPSControlURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "netscale.toml")

	content := `
mode = "both"

[network]
name = "demo"
key = "shared-secret"
cidr = "10.88.0.0/24"

[server]
listen = "127.0.0.1:8443"
peer_ttl = "90s"
cleanup_interval = "30s"
tls_cert_file = "/tmp/server.crt"
tls_key_file = "/tmp/server.key"

[client]
node_name = "node-a"
interface = "netscale0"
address = "10.88.0.2/32"
listen_port = 51820
private_key = "8859ecfd504fb26af5d64d9d6bd5aec349e6771ecf8ed02720ab09d8253a1377"
persistent_keepalive_seconds = 25
register_interval = "20s"
mtu = 1420
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Client.ActiveControlURL != "https://127.0.0.1:8443" {
		t.Fatalf("expected derived https control url, got %q", cfg.Client.ActiveControlURL)
	}
}

func TestLoadClientOnlyConfigAllowsDiscoveryWithoutActiveControlURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "netscale.toml")

	content := `
mode = "client"

[network]
name = "demo"
key = "shared-secret"
cidr = "10.88.0.0/24"

[client]
node_name = "node-a"
active_control_url = ""
interface = "netscale0"
address = "10.88.0.2/32"
listen_port = 51820
private_key = "8859ecfd504fb26af5d64d9d6bd5aec349e6771ecf8ed02720ab09d8253a1377"
persistent_keepalive_seconds = 25
register_interval = "20s"
mtu = 1420

[discovery]
enabled = true
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Client.ActiveControlURL != "" {
		t.Fatalf("expected empty client control url for discovery mode, got %q", cfg.Client.ActiveControlURL)
	}
	if !cfg.Discovery.Enabled {
		t.Fatalf("expected discovery to stay enabled")
	}
}

func TestLoadClientOnlyConfigAcceptsLegacyControlURL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "netscale.toml")

	content := `
mode = "client"

[network]
name = "demo"
key = "shared-secret"
cidr = "10.88.0.0/24"

[client]
node_name = "node-a"
control_url = "https://legacy.example"
interface = "netscale0"
address = "10.88.0.2/32"
listen_port = 51820
private_key = "8859ecfd504fb26af5d64d9d6bd5aec349e6771ecf8ed02720ab09d8253a1377"
persistent_keepalive_seconds = 25
register_interval = "20s"
mtu = 1420
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Client.ActiveControlURL != "https://legacy.example" {
		t.Fatalf("expected legacy control_url to hydrate active control url, got %q", cfg.Client.ActiveControlURL)
	}
}

func TestControlURLCandidatesIncludeFallbacks(t *testing.T) {
	cfg := &Config{
		Client: ClientConfig{
			ActiveControlURL: "https://primary.example",
			ControlURLs:      []string{"https://backup-a.example", "https://primary.example", "https://backup-b.example"},
		},
	}

	got := cfg.ControlURLCandidates()
	want := []string{
		"https://primary.example",
		"https://backup-a.example",
		"https://backup-b.example",
	}

	if len(got) != len(want) {
		t.Fatalf("unexpected candidate count: got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("unexpected candidate order: got %v want %v", got, want)
		}
	}
}

func TestLoadConfigParsesClientHealthCheckTimeout(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "netscale.toml")

	content := `
mode = "client"

[network]
name = "demo"
key = "shared-secret"
cidr = "10.88.0.0/24"

[client]
node_name = "node-a"
control_urls = ["https://primary.example"]
interface = "netscale0"
address = "10.88.0.2/32"
listen_port = 51820
private_key = "8859ecfd504fb26af5d64d9d6bd5aec349e6771ecf8ed02720ab09d8253a1377"
healthcheck_timeout = "3s"
persistent_keepalive_seconds = 25
register_interval = "20s"
mtu = 1420
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.ClientHealthCheckTimeout().String() != "3s" {
		t.Fatalf("expected healthcheck timeout 3s, got %s", cfg.ClientHealthCheckTimeout())
	}
}

func TestLoadConfigParsesClusterDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "netscale.toml")

	content := `
mode = "server"

[network]
name = "demo"
key = "shared-secret"
cidr = "10.88.0.0/24"

[server]
cluster_peers = ["https://control-b.example", "https://control-c.example"]
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.ServerClusterSyncInterval().String() != "30s" {
		t.Fatalf("expected default cluster sync interval 30s, got %s", cfg.ServerClusterSyncInterval())
	}
	if len(cfg.ServerClusterPeers()) != 2 {
		t.Fatalf("expected 2 cluster peers, got %d", len(cfg.ServerClusterPeers()))
	}
}
