package wgruntime

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/zhuoh/netscale/internal/control"
	"github.com/zhuoh/netscale/internal/wgkey"
)

type Config struct {
	InterfaceName       string
	PrivateKey          string
	ListenPort          int
	MTU                 int
	PersistentKeepalive int
}

type RelayTransport interface {
	SendRelay(targetPublicKey string, payload []byte) error
	RelayPackets() <-chan control.RelayPacket
}

type Runtime struct {
	mu     sync.Mutex
	cfg    Config
	device *device.Device
	peers  map[string]peerConfig
}

type peerConfig struct {
	PublicKey           string
	AllowedIP           string
	Endpoint            string
	DirectEndpoint      string
	PersistentKeepalive int
}

func New(cfg Config, relay RelayTransport) (*Runtime, error) {
	tunDevice, err := tun.CreateTUN(cfg.InterfaceName, cfg.MTU)
	if err != nil {
		return nil, fmt.Errorf("create TUN %s: %w", cfg.InterfaceName, err)
	}

	bind := newRelayBind(conn.NewDefaultBind(), relay)
	dev := device.NewDevice(tunDevice, bind, device.NewLogger(device.LogLevelError, "netscale: "))
	if err := dev.IpcSet(baseConfig(cfg)); err != nil {
		dev.Close()
		return nil, fmt.Errorf("apply base WireGuard config: %w", err)
	}
	return &Runtime{cfg: cfg, device: dev, peers: make(map[string]peerConfig)}, nil
}

func (r *Runtime) ApplyPeers(peers []control.PeerLease) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	next, err := desiredPeerConfigs(r.cfg, peers)
	if err != nil {
		return err
	}
	for publicKey, desired := range next {
		current, exists := r.peers[publicKey]
		if exists && strings.HasPrefix(current.Endpoint, "relay:") && current.DirectEndpoint == desired.DirectEndpoint {
			desired.Endpoint = current.Endpoint
			next[publicKey] = desired
		}
	}
	delta := buildPeerDelta(r.peers, next)
	if delta == "" {
		return nil
	}
	if err := r.device.IpcSet(delta); err != nil {
		return fmt.Errorf("apply peer configuration: %w", err)
	}
	r.peers = next
	return nil
}

func (r *Runtime) UseRelay(publicKey string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	peer, exists := r.peers[publicKey]
	if !exists {
		return nil
	}
	relayEndpoint := "relay:" + publicKey
	if peer.Endpoint == relayEndpoint {
		return nil
	}
	var update strings.Builder
	update.WriteString(fmt.Sprintf("public_key=%s\nendpoint=%s\n", publicKey, relayEndpoint))
	if peer.PersistentKeepalive > 0 {
		update.WriteString("persistent_keepalive_interval=0\n")
		update.WriteString(fmt.Sprintf("persistent_keepalive_interval=%d\n", peer.PersistentKeepalive))
	}
	if err := r.device.IpcSet(update.String()); err != nil {
		return fmt.Errorf("switch peer to relay: %w", err)
	}
	peer.Endpoint = relayEndpoint
	r.peers[publicKey] = peer
	return nil
}

func (r *Runtime) HasHandshake(publicKey string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, err := r.device.IpcGet()
	if err != nil {
		return false
	}
	currentKey := ""
	for _, line := range strings.Split(state, "\n") {
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		switch key {
		case "public_key":
			currentKey = value
		case "last_handshake_time_sec":
			seconds, _ := strconv.ParseInt(value, 10, 64)
			if currentKey == publicKey && seconds > 0 {
				return true
			}
		}
	}
	return false
}

func (r *Runtime) Up() error {
	if err := r.device.Up(); err != nil {
		return fmt.Errorf("bring WireGuard device up: %w", err)
	}
	return nil
}

func (r *Runtime) Close() {
	r.device.Close()
}

func desiredPeerConfigs(cfg Config, peers []control.PeerLease) (map[string]peerConfig, error) {
	out := make(map[string]peerConfig, len(peers))
	for _, peer := range peers {
		if !peer.Online {
			continue
		}
		if !wgkey.IsPublicKeyHex(peer.PublicKey) {
			return nil, fmt.Errorf("invalid peer public key")
		}
		prefix, err := netip.ParsePrefix(peer.Address)
		if err != nil {
			return nil, fmt.Errorf("invalid peer address %s: %w", peer.Address, err)
		}
		if prefix.Bits() != prefix.Addr().BitLen() {
			return nil, fmt.Errorf("peer address %s must use a host prefix", peer.Address)
		}
		endpoint := peer.PreferredEndpoint()
		if endpoint == "" {
			endpoint = "relay:" + peer.PublicKey
		}
		out[peer.PublicKey] = peerConfig{
			PublicKey:           peer.PublicKey,
			AllowedIP:           prefix.String(),
			Endpoint:            endpoint,
			DirectEndpoint:      peer.PreferredEndpoint(),
			PersistentKeepalive: cfg.PersistentKeepalive,
		}
	}
	return out, nil
}

func buildPeerDelta(previous, next map[string]peerConfig) string {
	removeKeys := make([]string, 0)
	addKeys := make([]string, 0)
	for publicKey, oldPeer := range previous {
		newPeer, ok := next[publicKey]
		if !ok || newPeer != oldPeer {
			removeKeys = append(removeKeys, publicKey)
		}
	}
	for publicKey, newPeer := range next {
		oldPeer, ok := previous[publicKey]
		if !ok || newPeer != oldPeer {
			addKeys = append(addKeys, publicKey)
		}
	}
	if len(removeKeys) == 0 && len(addKeys) == 0 {
		return ""
	}
	sort.Strings(removeKeys)
	sort.Strings(addKeys)

	var builder strings.Builder
	for _, publicKey := range removeKeys {
		builder.WriteString(fmt.Sprintf("public_key=%s\nremove=true\n", publicKey))
	}
	for _, publicKey := range addKeys {
		peer := next[publicKey]
		builder.WriteString(fmt.Sprintf("public_key=%s\n", peer.PublicKey))
		builder.WriteString(fmt.Sprintf("allowed_ip=%s\n", peer.AllowedIP))
		builder.WriteString(fmt.Sprintf("endpoint=%s\n", peer.Endpoint))
		builder.WriteString(fmt.Sprintf("persistent_keepalive_interval=%d\n", peer.PersistentKeepalive))
	}
	return builder.String()
}

func baseConfig(cfg Config) string {
	return fmt.Sprintf("private_key=%s\nlisten_port=%d\nfwmark=0\n", cfg.PrivateKey, cfg.ListenPort)
}
