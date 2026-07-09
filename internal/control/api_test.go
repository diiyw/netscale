package control

import (
	"testing"
	"time"

	"github.com/zhuoh/netscale/internal/config"
)

func TestNetworkPSKHexLength(t *testing.T) {
	if got := len(NetworkPSKHex("shared-secret")); got != 64 {
		t.Fatalf("expected 64 hex chars, got %d", got)
	}
}

func TestNetworkIDStable(t *testing.T) {
	first := NetworkID(config.NetworkConfig{
		Name: "demo",
		Key:  "secret",
		CIDR: "10.50.0.0/24",
	})
	second := NetworkID(config.NetworkConfig{
		Name: "demo",
		Key:  "secret",
		CIDR: "10.50.0.0/24",
	})

	if first != second {
		t.Fatalf("network id should be stable")
	}
}

func TestValidateUnregisterRequest(t *testing.T) {
	err := ValidateUnregisterRequest(UnregisterRequest{
		NetworkName: "demo",
		NetworkCIDR: "10.50.0.0/24",
		PublicKey:   "099ceb1c81762db3a194b88f88ddb54a1004068f1044622a8617bb35eb20b80e",
		SignedRequest: SignedRequest{
			Timestamp: 1,
			Signature: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	})
	if err != nil {
		t.Fatalf("ValidateUnregisterRequest() error = %v", err)
	}
}

func TestAuthorizeRegisterRequest(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
	}
	req := RegisterRequest{
		NetworkName: "demo",
		NetworkCIDR: "10.50.0.0/24",
		NodeName:    "node-a",
		Address:     "10.50.0.2/32",
		PublicKey:   "099ceb1c81762db3a194b88f88ddb54a1004068f1044622a8617bb35eb20b80e",
		ListenPort:  51820,
		EndpointCandidates: []EndpointCandidate{
			{Address: "198.51.100.10:51820", Kind: EndpointCandidateKindExplicit},
		},
		SignedRequest: SignedRequest{
			Timestamp: time.Now().Unix(),
		},
	}
	req.Signature = signRegisterRequest(req, cfg.Network.Key)

	if err := authorizeRegisterRequest(cfg, req, time.Now()); err != nil {
		t.Fatalf("authorizeRegisterRequest() error = %v", err)
	}
}

func TestAuthorizeRegisterRequestRejectsBadSignature(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
	}
	req := RegisterRequest{
		NetworkName: "demo",
		NetworkCIDR: "10.50.0.0/24",
		NodeName:    "node-a",
		Address:     "10.50.0.2/32",
		PublicKey:   "099ceb1c81762db3a194b88f88ddb54a1004068f1044622a8617bb35eb20b80e",
		ListenPort:  51820,
		EndpointCandidates: []EndpointCandidate{
			{Address: "198.51.100.10:51820", Kind: EndpointCandidateKindExplicit},
		},
		SignedRequest: SignedRequest{
			Timestamp: time.Now().Unix(),
			Signature: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		},
	}

	if err := authorizeRegisterRequest(cfg, req, time.Now()); err == nil {
		t.Fatalf("expected invalid signature to be rejected")
	}
}

func TestValidateRegisterRequestRejectsBadEndpointCandidate(t *testing.T) {
	req := RegisterRequest{
		NetworkName: "demo",
		NetworkCIDR: "10.50.0.0/24",
		NodeName:    "node-a",
		Address:     "10.50.0.2/32",
		PublicKey:   "099ceb1c81762db3a194b88f88ddb54a1004068f1044622a8617bb35eb20b80e",
		ListenPort:  51820,
		EndpointCandidates: []EndpointCandidate{
			{Address: "not-an-endpoint", Kind: EndpointCandidateKindExplicit},
		},
		SignedRequest: SignedRequest{
			Timestamp: 1,
			Signature: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	}

	if err := ValidateRegisterRequest(req); err == nil {
		t.Fatalf("expected invalid endpoint candidate to be rejected")
	}
}

func TestAuthorizeICEExchangeRequest(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
	}
	req := ICEExchangeRequest{
		NetworkName:   "demo",
		NetworkCIDR:   "10.50.0.0/24",
		PublicKey:     "099ceb1c81762db3a194b88f88ddb54a1004068f1044622a8617bb35eb20b80e",
		PeerPublicKey: "5c52d9398fc7a77184d73b057df5519d3dd2677f0300492ec27b26e3f8037971",
		Ufrag:         "localufrag",
		Pwd:           "local-password-1234567890",
		Candidates: []string{
			"1 1 udp 2130706431 192.0.2.10 51820 typ host",
		},
		SignedRequest: SignedRequest{
			Timestamp: time.Now().Unix(),
		},
	}
	req.Signature = signICEExchangeRequest(req, cfg.Network.Key)

	if err := authorizeICEExchangeRequest(cfg, req, time.Now()); err != nil {
		t.Fatalf("authorizeICEExchangeRequest() error = %v", err)
	}
}

func TestValidateICEExchangeRequestRejectsSamePeer(t *testing.T) {
	req := ICEExchangeRequest{
		NetworkName:   "demo",
		NetworkCIDR:   "10.50.0.0/24",
		PublicKey:     "099ceb1c81762db3a194b88f88ddb54a1004068f1044622a8617bb35eb20b80e",
		PeerPublicKey: "099ceb1c81762db3a194b88f88ddb54a1004068f1044622a8617bb35eb20b80e",
		Ufrag:         "localufrag",
		Pwd:           "local-password-1234567890",
		SignedRequest: SignedRequest{
			Timestamp: 1,
			Signature: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		},
	}

	if err := ValidateICEExchangeRequest(req); err == nil {
		t.Fatalf("expected same peer public key to be rejected")
	}
}
