package wgruntime

import (
	"net"
	"net/netip"
	"strings"
	"testing"

	"golang.zx2c4.com/wireguard/conn"

	"github.com/zhuoh/netscale/internal/control"
)

type fakeRelayTransport struct {
	received chan control.RelayPacket
	target   string
	payload  []byte
}

func (f *fakeRelayTransport) SendRelay(target string, payload []byte) error {
	f.target = target
	f.payload = append([]byte(nil), payload...)
	return nil
}

func (f *fakeRelayTransport) RelayPackets() <-chan control.RelayPacket {
	return f.received
}

type fakeUDPBind struct{}

func (*fakeUDPBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	return nil, port, nil
}
func (*fakeUDPBind) Close() error                                { return nil }
func (*fakeUDPBind) SetMark(uint32) error                        { return nil }
func (*fakeUDPBind) Send([][]byte, conn.Endpoint) error          { return nil }
func (*fakeUDPBind) ParseEndpoint(string) (conn.Endpoint, error) { return fakeEndpoint{}, nil }
func (*fakeUDPBind) BatchSize() int                              { return 1 }

type fakeEndpoint struct{}

func (fakeEndpoint) ClearSrc()           {}
func (fakeEndpoint) SrcToString() string { return "" }
func (fakeEndpoint) DstToString() string { return "" }
func (fakeEndpoint) DstToBytes() []byte  { return nil }
func (fakeEndpoint) DstIP() netip.Addr   { return netip.IPv4Unspecified() }
func (fakeEndpoint) SrcIP() netip.Addr   { return netip.Addr{} }

func TestRelayBindSendsAndReceivesEncryptedPackets(t *testing.T) {
	publicKey := strings.Repeat("a", 64)
	transport := &fakeRelayTransport{received: make(chan control.RelayPacket, 1)}
	bind := newRelayBind(&fakeUDPBind{}, transport)
	receivers, _, err := bind.Open(51820)
	if err != nil {
		t.Fatal(err)
	}
	defer bind.Close()

	endpoint, err := bind.ParseEndpoint("relay:" + publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := bind.Send([][]byte{{1, 2, 3}}, endpoint); err != nil {
		t.Fatal(err)
	}
	if transport.target != publicKey || string(transport.payload) != string([]byte{1, 2, 3}) {
		t.Fatalf("unexpected relay send: %q %v", transport.target, transport.payload)
	}

	transport.received <- control.RelayPacket{SourcePublicKey: publicKey, Payload: []byte{4, 5, 6}}
	packets := [][]byte{make([]byte, 64)}
	sizes := make([]int, 1)
	endpoints := make([]conn.Endpoint, 1)
	n, err := receivers[0](packets, sizes, endpoints)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || sizes[0] != 3 || string(packets[0][:3]) != string([]byte{4, 5, 6}) {
		t.Fatalf("unexpected relay receive: n=%d size=%d payload=%v", n, sizes[0], packets[0][:3])
	}
	if endpoints[0].DstToString() != "relay:"+publicKey {
		t.Fatalf("unexpected relay source endpoint %q", endpoints[0].DstToString())
	}
	if endpoints[0].DstIP() == (netip.Addr{}) {
		t.Fatal("relay endpoint must expose a valid rate-limit address")
	}
	if !errorsIsNetClosed(bind.Close()) {
		t.Fatal("relay bind close failed")
	}
}

func errorsIsNetClosed(err error) bool {
	return err == nil || err == net.ErrClosed
}
