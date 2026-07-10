package wgruntime

import (
	"strings"
	"testing"
)

func TestBuildPeerDeltaSkipsUnchangedPeers(t *testing.T) {
	peer := peerConfig{
		PublicKey:           strings.Repeat("a", 64),
		AllowedIP:           "10.50.0.2/32",
		Endpoint:            "198.51.100.10:51820",
		DirectEndpoint:      "198.51.100.10:51820",
		PersistentKeepalive: 25,
	}
	previous := map[string]peerConfig{peer.PublicKey: peer}
	next := map[string]peerConfig{peer.PublicKey: peer}
	if delta := buildPeerDelta(previous, next); delta != "" {
		t.Fatalf("expected no delta for unchanged peers, got %q", delta)
	}
}

func TestBuildPeerDeltaOnlyReplacesChangedPeer(t *testing.T) {
	publicKey := strings.Repeat("a", 64)
	previous := map[string]peerConfig{
		publicKey: {
			PublicKey:           publicKey,
			AllowedIP:           "10.50.0.2/32",
			Endpoint:            "198.51.100.10:51820",
			DirectEndpoint:      "198.51.100.10:51820",
			PersistentKeepalive: 25,
		},
	}
	next := map[string]peerConfig{
		publicKey: {
			PublicKey:           publicKey,
			AllowedIP:           "10.50.0.2/32",
			Endpoint:            "203.0.113.10:51820",
			DirectEndpoint:      "203.0.113.10:51820",
			PersistentKeepalive: 25,
		},
	}
	delta := buildPeerDelta(previous, next)
	if !strings.Contains(delta, "remove=true") || !strings.Contains(delta, "endpoint=203.0.113.10:51820") {
		t.Fatalf("unexpected delta %q", delta)
	}
	if strings.Contains(delta, "replace_peers") || strings.Contains(delta, "listen_port") {
		t.Fatalf("peer delta must not reset the device: %q", delta)
	}
}
