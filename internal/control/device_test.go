package control

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/zhuoh/netscale/internal/wgkey"
)

func TestWaitForDeviceAuthorizationBuildsProfile(t *testing.T) {
	privateKey, err := wgkey.GeneratePrivateKeyHex()
	if err != nil {
		t.Fatal(err)
	}
	publicKey, _ := wgkey.PublicHexFromPrivateHex(privateKey)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/device/token" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"control_url":   serverURL(r),
			"websocket_url": "ws://control.example/v1/networks/id/connect",
			"device_token":  "device-token",
			"network": map[string]any{
				"networkId": "network-id", "name": "demo", "cidr": "10.88.0.0/24",
			},
			"node": map[string]any{
				"node_name": "node-a", "public_key": publicKey, "address": "10.88.0.1/32",
			},
			"stun_servers": []string{"stun.example:3478"},
			"settings": map[string]any{
				"interface_name": "netscale0", "listen_port": 51820, "mtu": 1420,
				"persistent_keepalive_seconds": 25,
			},
		})
	}))
	defer server.Close()

	authorization := &DeviceAuthorization{
		ControlURL: server.URL, DeviceCode: "device-code", ExpiresAt: time.Now().Add(time.Minute), PollInterval: time.Millisecond,
	}
	profile, err := WaitForDeviceAuthorization(context.Background(), authorization, privateKey)
	if err != nil {
		t.Fatalf("WaitForDeviceAuthorization() error = %v", err)
	}
	if profile.Network.ID != "network-id" || profile.Node.PublicKey != publicKey || profile.Runtime.ListenPort != 51820 {
		t.Fatalf("unexpected profile: %+v", profile)
	}
}

func serverURL(r *http.Request) string {
	return "http://" + r.Host
}
