package wgruntime

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"

	"golang.zx2c4.com/wireguard/conn"

	"github.com/zhuoh/netscale/internal/wgkey"
)

type relayBind struct {
	udp       conn.Bind
	transport RelayTransport
	mu        sync.Mutex
	closed    chan struct{}
	closeOnce sync.Once
}

type relayEndpoint struct {
	publicKey string
}

func newRelayBind(udp conn.Bind, transport RelayTransport) conn.Bind {
	return &relayBind{udp: udp, transport: transport}
}

func (b *relayBind) Open(port uint16) ([]conn.ReceiveFunc, uint16, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = make(chan struct{})
	b.closeOnce = sync.Once{}
	receivers, actualPort, err := b.udp.Open(port)
	if err != nil {
		return nil, 0, err
	}
	receivers = append(receivers, b.receiveRelay)
	return receivers, actualPort, nil
}

func (b *relayBind) Close() error {
	b.closeOnce.Do(func() {
		if b.closed != nil {
			close(b.closed)
		}
	})
	return b.udp.Close()
}

func (b *relayBind) SetMark(mark uint32) error {
	return b.udp.SetMark(mark)
}

func (b *relayBind) Send(bufs [][]byte, endpoint conn.Endpoint) error {
	if relay, ok := endpoint.(*relayEndpoint); ok {
		for _, packet := range bufs {
			if err := b.transport.SendRelay(relay.publicKey, packet); err != nil {
				return err
			}
		}
		return nil
	}
	return b.udp.Send(bufs, endpoint)
}

func (b *relayBind) ParseEndpoint(value string) (conn.Endpoint, error) {
	if publicKey, ok := strings.CutPrefix(value, "relay:"); ok {
		if !wgkey.IsPublicKeyHex(publicKey) {
			return nil, fmt.Errorf("invalid relay endpoint")
		}
		return &relayEndpoint{publicKey: publicKey}, nil
	}
	return b.udp.ParseEndpoint(value)
}

func (b *relayBind) BatchSize() int {
	return b.udp.BatchSize()
}

func (b *relayBind) receiveRelay(packets [][]byte, sizes []int, endpoints []conn.Endpoint) (int, error) {
	for {
		select {
		case <-b.closed:
			return 0, net.ErrClosed
		case packet, ok := <-b.transport.RelayPackets():
			if !ok {
				return 0, net.ErrClosed
			}
			if len(packets) == 0 || len(packet.Payload) > len(packets[0]) || !wgkey.IsPublicKeyHex(packet.SourcePublicKey) {
				continue
			}
			copy(packets[0], packet.Payload)
			sizes[0] = len(packet.Payload)
			endpoints[0] = &relayEndpoint{publicKey: packet.SourcePublicKey}
			return 1, nil
		}
	}
}

func (*relayEndpoint) ClearSrc() {}

func (*relayEndpoint) SrcToString() string {
	return "relay"
}

func (e *relayEndpoint) DstToString() string {
	return "relay:" + e.publicKey
}

func (e *relayEndpoint) DstToBytes() []byte {
	value, _ := hex.DecodeString(e.publicKey)
	return value
}

func (e *relayEndpoint) DstIP() netip.Addr {
	if len(e.publicKey) < 32 {
		return netip.IPv6Unspecified()
	}
	raw, err := hex.DecodeString(e.publicKey[:32])
	if err != nil || len(raw) != 16 {
		return netip.IPv6Unspecified()
	}
	var address [16]byte
	copy(address[:], raw)
	address[0] = 0xfd
	return netip.AddrFrom16(address)
}

func (*relayEndpoint) SrcIP() netip.Addr {
	return netip.Addr{}
}
