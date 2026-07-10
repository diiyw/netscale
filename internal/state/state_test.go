package state

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zhuoh/netscale/internal/wgkey"
)

func TestSaveAndLoad(t *testing.T) {
	privateKey, err := wgkey.GeneratePrivateKeyHex()
	if err != nil {
		t.Fatal(err)
	}
	publicKey, _ := wgkey.PublicHexFromPrivateHex(privateKey)
	profile := &Profile{
		Version:      Version,
		ControlURL:   "https://control.example",
		WebSocketURL: "wss://control.example/v1/networks/id/connect",
		DeviceToken:  "device-token",
		PrivateKey:   privateKey,
		Network:      Network{ID: "network-id", Name: "demo", CIDR: "10.88.0.0/24"},
		Node:         Node{Name: "node-a", PublicKey: publicKey, Address: "10.88.0.1/32"},
		Runtime: RuntimeSettings{
			InterfaceName:       "netscale0",
			ListenPort:          51820,
			MTU:                 1420,
			PersistentKeepalive: 25,
		},
	}
	path := filepath.Join(t.TempDir(), "nested", "state.json")
	if err := Save(path, profile); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.Node.PublicKey != publicKey || loaded.Network.ID != "network-id" {
		t.Fatalf("unexpected loaded profile: %+v", loaded)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("state permissions = %o", info.Mode().Perm())
	}
}
