package node

import (
	"strings"
	"testing"

	"github.com/zhuoh/netscale/internal/control"
	"github.com/zhuoh/netscale/internal/state"
)

func TestSessionNetworkUsesUpdatedSubnet(t *testing.T) {
	profile := &state.Profile{
		Network: state.Network{CIDR: "10.88.0.0/24"},
		Node:    state.Node{Address: "10.88.0.1/32"},
	}
	welcome := control.Welcome{
		Network: control.NetworkMetadata{CIDR: "10.99.0.0/24"},
		Self:    control.PeerLease{Address: "10.99.0.3/32"},
	}
	address, cidr, err := sessionNetwork(profile, welcome)
	if err != nil || address != welcome.Self.Address || cidr != welcome.Network.CIDR {
		t.Fatalf("sessionNetwork = %q, %q, %v, want current server assignment", address, cidr, err)
	}

	welcome.Self.Address = profile.Node.Address
	if _, _, err := sessionNetwork(profile, welcome); err == nil {
		t.Fatal("accepted an address outside the subnet")
	}
}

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
