package control

import (
	"testing"
	"time"

	"github.com/zhuoh/netscale/internal/config"
)

func TestAuthorizeClusterRegisterRequest(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
	}

	req := ClusterRegisterRequest{
		NetworkName: "demo",
		NetworkCIDR: "10.50.0.0/24",
		Registration: ReplicatedRegistration{
			NetworkID: "net-1",
			Node: PeerLease{
				NodeName:   "node-a",
				Address:    "10.50.0.2/32",
				PublicKey:  "099ceb1c81762db3a194b88f88ddb54a1004068f1044622a8617bb35eb20b80e",
				Endpoint:   "198.51.100.10:51820",
				LastSeenAt: time.Now().UTC(),
			},
			ExpiresAt: time.Now().Add(time.Minute).UTC(),
		},
		SignedRequest: SignedRequest{
			Timestamp: time.Now().Unix(),
		},
	}
	req.Signature = signClusterRegisterRequest(req, cfg.Network.Key)

	if err := authorizeClusterRegisterRequest(cfg, req, time.Now()); err != nil {
		t.Fatalf("authorizeClusterRegisterRequest() error = %v", err)
	}
}

func TestRegistryApplySnapshotHonorsTombstones(t *testing.T) {
	registry := newRegistry()
	networkID := "network-1"
	lastSeenAt := time.Now().UTC()
	expiresAt := lastSeenAt.Add(time.Minute)

	registry.applySnapshot(&ClusterSnapshotResponse{
		NetworkID: networkID,
		Registrations: []ReplicatedRegistration{
			{
				NetworkID: networkID,
				Node: PeerLease{
					NodeName:   "node-a",
					Address:    "10.50.0.2/32",
					PublicKey:  "peer-a",
					Endpoint:   "198.51.100.10:51820",
					LastSeenAt: lastSeenAt,
				},
				ExpiresAt: expiresAt,
			},
		},
		Tombstones: []ReplicatedTombstone{
			{
				NetworkID: networkID,
				PublicKey: "peer-a",
				RemovedAt: lastSeenAt.Add(time.Second),
			},
		},
	})

	snapshot := registry.snapshot(networkID)
	if len(snapshot.Registrations) != 0 {
		t.Fatalf("expected tombstone to remove registration, got %d registration(s)", len(snapshot.Registrations))
	}
	if len(snapshot.Tombstones) != 1 {
		t.Fatalf("expected one tombstone, got %d", len(snapshot.Tombstones))
	}
}

func TestAuthorizeClusterICEOfferRequest(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "secret",
			CIDR: "10.50.0.0/24",
		},
	}

	req := ClusterICEOfferRequest{
		NetworkName: "demo",
		NetworkCIDR: "10.50.0.0/24",
		Offer: ReplicatedICEOffer{
			NetworkID: "network-1",
			Offer: ICEOffer{
				PublicKey:     "peer-a",
				PeerPublicKey: "peer-b",
				Ufrag:         "ufrag-a",
				Pwd:           "pwd-a",
				Candidates:    []string{"candidate-a"},
				ExpiresAt:     time.Now().Add(time.Minute).UTC(),
			},
		},
		SignedRequest: SignedRequest{
			Timestamp: time.Now().Unix(),
		},
	}
	req.Signature = signClusterICEOfferRequest(req, cfg.Network.Key)

	if err := authorizeClusterICEOfferRequest(cfg, req, time.Now()); err != nil {
		t.Fatalf("authorizeClusterICEOfferRequest() error = %v", err)
	}
}

func TestRegistrySnapshotIncludesICEOffers(t *testing.T) {
	registry := newRegistry()
	networkID := "network-1"
	registry.applyICEOffer(networkID, ICEOffer{
		PublicKey:     "peer-a",
		PeerPublicKey: "peer-b",
		Ufrag:         "ufrag-a",
		Pwd:           "pwd-a",
		Candidates:    []string{"candidate-a"},
		ExpiresAt:     time.Now().Add(time.Minute).UTC(),
	})

	snapshot := registry.snapshot(networkID)
	if len(snapshot.ICEOffers) != 1 {
		t.Fatalf("expected 1 ICE offer in snapshot, got %d", len(snapshot.ICEOffers))
	}

	replica := newRegistry()
	replica.applySnapshot(&snapshot)
	remote := replica.upsertICEOffer(networkID, ICEOffer{
		PublicKey:     "peer-b",
		PeerPublicKey: "peer-a",
		Ufrag:         "ufrag-b",
		Pwd:           "pwd-b",
		Candidates:    []string{"candidate-b"},
		ExpiresAt:     time.Now().Add(time.Minute).UTC(),
	})
	if remote == nil || remote.PublicKey != "peer-a" {
		t.Fatalf("expected replicated ICE offer to be available after snapshot restore")
	}
}
