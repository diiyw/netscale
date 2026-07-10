package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/zhuoh/netscale/internal/wgkey"
)

const Version = 1

type Profile struct {
	Version      int             `json:"version"`
	ControlURL   string          `json:"control_url"`
	WebSocketURL string          `json:"websocket_url"`
	DeviceToken  string          `json:"device_token"`
	PrivateKey   string          `json:"private_key"`
	Network      Network         `json:"network"`
	Node         Node            `json:"node"`
	STUNServers  []string        `json:"stun_servers"`
	Runtime      RuntimeSettings `json:"runtime"`
}

type Network struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	CIDR string `json:"cidr"`
}

type Node struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
	Address   string `json:"address"`
}

type RuntimeSettings struct {
	InterfaceName       string `json:"interface_name"`
	ListenPort          int    `json:"listen_port"`
	MTU                 int    `json:"mtu"`
	PersistentKeepalive int    `json:"persistent_keepalive_seconds"`
}

func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config directory: %w", err)
	}
	return filepath.Join(dir, "netscale", "state.json"), nil
}

func Load(path string) (*Profile, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var profile Profile
	if err := json.Unmarshal(payload, &profile); err != nil {
		return nil, fmt.Errorf("decode state: %w", err)
	}
	if err := profile.Validate(); err != nil {
		return nil, fmt.Errorf("validate state: %w", err)
	}
	return &profile, nil
}

func Save(path string, profile *Profile) error {
	if err := profile.Validate(); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(profile, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state directory: %w", err)
	}
	temporary, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return fmt.Errorf("create temporary state: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return fmt.Errorf("secure temporary state: %w", err)
	}
	if _, err := temporary.Write(append(payload, '\n')); err != nil {
		temporary.Close()
		return fmt.Errorf("write temporary state: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary state: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace state: %w", err)
	}
	return nil
}

func Remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (p *Profile) Validate() error {
	if p.Version != Version {
		return fmt.Errorf("unsupported state version %d", p.Version)
	}
	if !strings.HasPrefix(p.ControlURL, "http://") && !strings.HasPrefix(p.ControlURL, "https://") {
		return errors.New("control URL must use http or https")
	}
	if !strings.HasPrefix(p.WebSocketURL, "ws://") && !strings.HasPrefix(p.WebSocketURL, "wss://") {
		return errors.New("websocket URL must use ws or wss")
	}
	if strings.TrimSpace(p.DeviceToken) == "" {
		return errors.New("device token is required")
	}
	if !wgkey.IsPrivateKeyHex(p.PrivateKey) || !wgkey.IsPublicKeyHex(p.Node.PublicKey) {
		return errors.New("device keypair is invalid")
	}
	derivedPublicKey, err := wgkey.PublicHexFromPrivateHex(p.PrivateKey)
	if err != nil || derivedPublicKey != p.Node.PublicKey {
		return errors.New("device public key does not match private key")
	}
	if _, err := netip.ParsePrefix(p.Network.CIDR); err != nil {
		return fmt.Errorf("network CIDR: %w", err)
	}
	address, err := netip.ParsePrefix(p.Node.Address)
	if err != nil {
		return fmt.Errorf("node address: %w", err)
	}
	if address.Bits() != address.Addr().BitLen() {
		return errors.New("node address must be a host prefix")
	}
	if strings.TrimSpace(p.Network.ID) == "" || strings.TrimSpace(p.Network.Name) == "" || strings.TrimSpace(p.Node.Name) == "" {
		return errors.New("network and node identity are required")
	}
	if strings.TrimSpace(p.Runtime.InterfaceName) == "" {
		return errors.New("interface name is required")
	}
	if p.Runtime.ListenPort <= 0 || p.Runtime.ListenPort > 65535 {
		return errors.New("listen port must be between 1 and 65535")
	}
	if p.Runtime.MTU < 1280 {
		return errors.New("MTU must be at least 1280")
	}
	if p.Runtime.PersistentKeepalive < 0 {
		return errors.New("persistent keepalive must not be negative")
	}
	return nil
}
