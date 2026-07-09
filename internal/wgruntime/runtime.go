package wgruntime

import (
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"

	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun"

	"github.com/zhuoh/netscale/internal/config"
	"github.com/zhuoh/netscale/internal/control"
)

type Runtime struct {
	cfg    *config.Config
	tun    tun.Device
	device *device.Device
}

func New(cfg *config.Config) (*Runtime, error) {
	tunDevice, err := tun.CreateTUN(cfg.Client.Interface, cfg.Client.MTU)
	if err != nil {
		return nil, fmt.Errorf("create TUN %s: %w", cfg.Client.Interface, err)
	}

	dev := device.NewDevice(tunDevice, conn.NewDefaultBind(), device.NewLogger(device.LogLevelVerbose, "netscale: "))
	if err := dev.IpcSet(baseConfig(cfg)); err != nil {
		tunDevice.Close()
		return nil, fmt.Errorf("apply base WireGuard config: %w", err)
	}

	return &Runtime{
		cfg:    cfg,
		tun:    tunDevice,
		device: dev,
	}, nil
}

func (r *Runtime) ApplyPeers(peers []control.PeerLease) error {
	builder := strings.Builder{}
	builder.WriteString(baseConfig(r.cfg))
	builder.WriteString("replace_peers=true\n")

	pskHex := control.NetworkPSKHex(r.cfg.Network.Key)
	for _, peer := range peers {
		prefix, err := netip.ParsePrefix(peer.Address)
		if err != nil {
			return fmt.Errorf("invalid peer address %s: %w", peer.Address, err)
		}

		builder.WriteString(fmt.Sprintf("public_key=%s\n", peer.PublicKey))
		builder.WriteString(fmt.Sprintf("preshared_key=%s\n", pskHex))
		builder.WriteString(fmt.Sprintf("allowed_ip=%s\n", prefix.Masked().String()))
		if endpoint := peer.PreferredEndpoint(); endpoint != "" {
			builder.WriteString(fmt.Sprintf("endpoint=%s\n", endpoint))
		}
		if r.cfg.Client.PersistentKeepaliveSeconds > 0 {
			builder.WriteString(fmt.Sprintf("persistent_keepalive_interval=%d\n", r.cfg.Client.PersistentKeepaliveSeconds))
		}
	}

	if err := r.device.IpcSet(builder.String()); err != nil {
		return fmt.Errorf("apply peer configuration: %w", err)
	}

	return nil
}

func (r *Runtime) Up() error {
	if err := r.device.Up(); err != nil {
		return fmt.Errorf("bring WireGuard device up: %w", err)
	}
	return nil
}

func (r *Runtime) Close() {
	r.device.Close()
	_ = r.tun.Close()
}

func baseConfig(cfg *config.Config) string {
	var builder strings.Builder
	builder.WriteString(fmt.Sprintf("private_key=%s\n", cfg.Client.PrivateKey))
	builder.WriteString(fmt.Sprintf("listen_port=%d\n", cfg.Client.ListenPort))
	builder.WriteString(fmt.Sprintf("fwmark=%d\n", 0))
	return builder.String()
}

func EncodeKeyHex(key []byte) string {
	return hex.EncodeToString(key)
}
