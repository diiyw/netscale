package node

import (
	"strings"
	"testing"

	"github.com/zhuoh/netscale/internal/control"
)

func TestApplyEvent(t *testing.T) {
	publicKey := strings.Repeat("a", 64)
	peers := make(map[string]control.PeerLease)
	key, changed := applyEvent(peers, control.Event{
		Type: "peer.upsert",
		Peer: control.PeerLease{PublicKey: publicKey, Address: "10.0.0.2/32", Online: true},
	})
	if !changed || key != publicKey || len(peers) != 1 {
		t.Fatalf("upsert was not applied: %q %v %+v", key, changed, peers)
	}
	_, changed = applyEvent(peers, control.Event{Type: "peer.offline", PublicKey: publicKey})
	if !changed || len(peers) != 0 {
		t.Fatalf("offline was not applied: %+v", peers)
	}
}
