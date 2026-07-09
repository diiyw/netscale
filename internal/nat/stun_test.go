package nat

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/pion/stun/v3"

	"github.com/zhuoh/netscale/internal/config"
)

func TestGatherEndpointCandidates(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP() error = %v", err)
	}
	defer server.Close()

	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP() error = %v", err)
	}
	listenPort := listener.LocalAddr().(*net.UDPAddr).Port
	listener.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 1500)
		n, addr, err := server.ReadFromUDP(buf)
		if err != nil {
			return
		}

		var request stun.Message
		request.Raw = append(request.Raw[:0], buf[:n]...)
		if err := request.Decode(); err != nil {
			return
		}

		ip := net.IPv4(203, 0, 113, 10)
		response, err := stun.Build(
			stun.NewTransactionIDSetter(request.TransactionID),
			stun.BindingSuccess,
			&stun.XORMappedAddress{IP: ip, Port: 54321},
			stun.Fingerprint,
		)
		if err != nil {
			return
		}

		_, _ = server.WriteToUDP(response.Raw, addr)
	}()

	cfg := &config.Config{}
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
active_control_url = "http://127.0.0.1:8080"
interface = "netscale0"
address = "10.88.0.2/32"
listen_port = ` + strconv.Itoa(listenPort) + `
private_key = "8859ecfd504fb26af5d64d9d6bd5aec349e6771ecf8ed02720ab09d8253a1377"

[nat]
stun_servers = ["` + server.LocalAddr().String() + `"]
gather_timeout = "1s"
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	cfg, err = config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	candidates, err := GatherEndpointCandidates(ctx, cfg)
	if err != nil {
		t.Fatalf("GatherEndpointCandidates() error = %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("expected 1 candidate, got %d", len(candidates))
	}
	if candidates[0].Address != "203.0.113.10:54321" {
		t.Fatalf("unexpected candidate address %q", candidates[0].Address)
	}
	if candidates[0].Kind != EndpointCandidateKindSTUN {
		t.Fatalf("unexpected candidate kind %q", candidates[0].Kind)
	}

	<-done
}
