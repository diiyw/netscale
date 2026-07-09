package control

import (
	"net/http"
	"testing"
	"time"
)

func TestResolveEndpointAdvertisementPrefersExplicitAndDeduplicates(t *testing.T) {
	req := RegisterRequest{
		ListenPort: 51820,
		Endpoint:   "198.51.100.10:51820",
		EndpointCandidates: []EndpointCandidate{
			{Address: "198.51.100.10:51820", Kind: EndpointCandidateKindExplicit},
			{Address: "203.0.113.20:51820", Kind: "stun"},
		},
	}

	httpReq := &http.Request{RemoteAddr: "192.0.2.5:9000"}
	advertised, observed, candidates, err := resolveEndpointAdvertisement(httpReq, req)
	if err != nil {
		t.Fatalf("resolveEndpointAdvertisement() error = %v", err)
	}

	if advertised != "198.51.100.10:51820" {
		t.Fatalf("unexpected advertised endpoint %q", advertised)
	}
	if observed != "192.0.2.5:51820" {
		t.Fatalf("unexpected observed endpoint %q", observed)
	}
	if len(candidates) != 3 {
		t.Fatalf("expected 3 unique candidates, got %d", len(candidates))
	}
}

func TestPeerLeasePreferredEndpointFallsBackToCandidates(t *testing.T) {
	peer := PeerLease{
		EndpointCandidates: []EndpointCandidate{
			{Address: "203.0.113.20:51820", Kind: "stun"},
		},
	}

	if got := peer.PreferredEndpoint(); got != "203.0.113.20:51820" {
		t.Fatalf("unexpected preferred endpoint %q", got)
	}
}

func TestRegistryUpsertICEOfferReturnsRemoteOffer(t *testing.T) {
	registry := newRegistry()
	networkID := "network-1"
	expiresAt := time.Now().Add(time.Minute)

	if remote := registry.upsertICEOffer(networkID, ICEOffer{
		PublicKey:     "peer-a",
		PeerPublicKey: "peer-b",
		Ufrag:         "ufrag-a",
		Pwd:           "pwd-a",
		Candidates:    []string{"candidate-a"},
		ExpiresAt:     expiresAt,
	}); remote != nil {
		t.Fatalf("expected no remote offer on first insert")
	}

	remote := registry.upsertICEOffer(networkID, ICEOffer{
		PublicKey:     "peer-b",
		PeerPublicKey: "peer-a",
		Ufrag:         "ufrag-b",
		Pwd:           "pwd-b",
		Candidates:    []string{"candidate-b"},
		ExpiresAt:     expiresAt,
	})
	if remote == nil {
		t.Fatalf("expected remote offer to be returned")
	}
	if remote.PublicKey != "peer-a" {
		t.Fatalf("unexpected remote public key %q", remote.PublicKey)
	}
	if len(remote.Candidates) != 1 || remote.Candidates[0] != "candidate-a" {
		t.Fatalf("unexpected remote candidates %v", remote.Candidates)
	}
}
