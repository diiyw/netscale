package control

import "testing"

func TestPeerLeasePreferredEndpoint(t *testing.T) {
	peer := PeerLease{EndpointCandidates: []EndpointCandidate{{Address: "203.0.113.10:51820"}}}
	if got := peer.PreferredEndpoint(); got != "203.0.113.10:51820" {
		t.Fatalf("PreferredEndpoint() = %q", got)
	}
}
