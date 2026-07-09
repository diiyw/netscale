package control

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/zhuoh/netscale/internal/config"
)

const (
	clusterRegisterPath   = "/v1/cluster/register"
	clusterUnregisterPath = "/v1/cluster/unregister"
	clusterICEOfferPath   = "/v1/cluster/ice-offer"
	clusterSnapshotPath   = "/v1/cluster/snapshot"
	clusterHTTPTimeout    = 5 * time.Second
)

type ReplicatedRegistration struct {
	NetworkID string    `json:"network_id"`
	Node      PeerLease `json:"node"`
	OnlineAt  time.Time `json:"online_at,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

type ReplicatedTombstone struct {
	NetworkID string    `json:"network_id"`
	PublicKey string    `json:"public_key"`
	NodeName  string    `json:"node_name,omitempty"`
	Address   string    `json:"address,omitempty"`
	OnlineAt  time.Time `json:"online_at,omitempty"`
	RemovedAt time.Time `json:"removed_at"`
}

type ClusterRegisterRequest struct {
	NetworkName  string                 `json:"network_name"`
	NetworkCIDR  string                 `json:"network_cidr"`
	Registration ReplicatedRegistration `json:"registration"`
	SignedRequest
}

type ClusterUnregisterRequest struct {
	NetworkName string              `json:"network_name"`
	NetworkCIDR string              `json:"network_cidr"`
	Tombstone   ReplicatedTombstone `json:"tombstone"`
	SignedRequest
}

type ClusterSnapshotRequest struct {
	NetworkName string `json:"network_name"`
	NetworkCIDR string `json:"network_cidr"`
	SignedRequest
}

type ReplicatedICEOffer struct {
	NetworkID string   `json:"network_id"`
	Offer     ICEOffer `json:"offer"`
}

type ClusterICEOfferRequest struct {
	NetworkName string             `json:"network_name"`
	NetworkCIDR string             `json:"network_cidr"`
	Offer       ReplicatedICEOffer `json:"offer"`
	SignedRequest
}

type ClusterSnapshotResponse struct {
	NetworkID      string                   `json:"network_id"`
	Registrations  []ReplicatedRegistration `json:"registrations"`
	Tombstones     []ReplicatedTombstone    `json:"tombstones"`
	ICEOffers      []ReplicatedICEOffer     `json:"ice_offers"`
	GeneratedAtUTC time.Time                `json:"generated_at_utc"`
}

type clusterReplicator struct {
	cfg        *config.Config
	httpClient *http.Client
}

func newClusterReplicator(cfg *config.Config) *clusterReplicator {
	return &clusterReplicator{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: clusterHTTPTimeout,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: cfg.Server.ClusterInsecureSkipVerify,
				},
			},
		},
	}
}

func (r *clusterReplicator) enabled() bool {
	return len(r.cfg.ServerClusterPeers()) > 0
}

func (r *clusterReplicator) replicateRegistration(ctx context.Context, registration Registration) {
	if !r.enabled() {
		return
	}

	reqBody := ClusterRegisterRequest{
		NetworkName: r.cfg.Network.Name,
		NetworkCIDR: r.cfg.Network.CIDR,
		Registration: ReplicatedRegistration{
			NetworkID: registration.NetworkID,
			Node:      registration.Node,
			OnlineAt:  registration.OnlineAt,
			ExpiresAt: registration.ExpiresAt,
		},
	}
	reqBody.Timestamp = time.Now().Unix()
	reqBody.Signature = signClusterRegisterRequest(reqBody, r.cfg.Network.Key)
	r.broadcast(ctx, clusterRegisterPath, reqBody)
}

func (r *clusterReplicator) replicateUnregister(ctx context.Context, tombstone ReplicatedTombstone) {
	if !r.enabled() {
		return
	}

	reqBody := ClusterUnregisterRequest{
		NetworkName: r.cfg.Network.Name,
		NetworkCIDR: r.cfg.Network.CIDR,
		Tombstone:   tombstone,
	}
	reqBody.Timestamp = time.Now().Unix()
	reqBody.Signature = signClusterUnregisterRequest(reqBody, r.cfg.Network.Key)
	r.broadcast(ctx, clusterUnregisterPath, reqBody)
}

func (r *clusterReplicator) replicateICEOffer(ctx context.Context, networkID string, offer ICEOffer) {
	if !r.enabled() {
		return
	}

	reqBody := ClusterICEOfferRequest{
		NetworkName: r.cfg.Network.Name,
		NetworkCIDR: r.cfg.Network.CIDR,
		Offer: ReplicatedICEOffer{
			NetworkID: networkID,
			Offer:     offer,
		},
	}
	reqBody.Timestamp = time.Now().Unix()
	reqBody.Signature = signClusterICEOfferRequest(reqBody, r.cfg.Network.Key)
	r.broadcast(ctx, clusterICEOfferPath, reqBody)
}

func (r *clusterReplicator) broadcast(ctx context.Context, path string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		log.Printf("cluster replication marshal failed: %v", err)
		return
	}

	for _, peerURL := range r.cfg.ServerClusterPeers() {
		peerURL := strings.TrimRight(peerURL, "/") + path
		go func(target string) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
			if err != nil {
				log.Printf("cluster replication request build failed for %s: %v", target, err)
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := r.httpClient.Do(req)
			if err != nil {
				log.Printf("cluster replication to %s failed: %v", target, err)
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				log.Printf("cluster replication to %s returned %s", target, resp.Status)
			}
		}(peerURL)
	}
}

func (r *clusterReplicator) syncLoop(ctx context.Context, registry *registry) {
	if !r.enabled() {
		return
	}

	r.syncOnce(ctx, registry)

	ticker := time.NewTicker(r.cfg.ServerClusterSyncInterval())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.syncOnce(ctx, registry)
		}
	}
}

func (r *clusterReplicator) syncOnce(ctx context.Context, registry *registry) {
	for _, peerURL := range r.cfg.ServerClusterPeers() {
		snapshot, err := r.fetchSnapshot(ctx, peerURL)
		if err != nil {
			log.Printf("cluster snapshot from %s failed: %v", peerURL, err)
			continue
		}
		registry.applySnapshot(snapshot)
	}
}

func (r *clusterReplicator) fetchSnapshot(ctx context.Context, peerURL string) (*ClusterSnapshotResponse, error) {
	reqBody := ClusterSnapshotRequest{
		NetworkName: r.cfg.Network.Name,
		NetworkCIDR: r.cfg.Network.CIDR,
	}
	reqBody.Timestamp = time.Now().Unix()
	reqBody.Signature = signClusterSnapshotRequest(reqBody, r.cfg.Network.Key)

	data, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(peerURL, "/")+clusterSnapshotPath, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := r.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("snapshot returned %s", resp.Status)
	}

	var out ClusterSnapshotResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	if out.NetworkID != NetworkID(r.cfg.Network) {
		return nil, fmt.Errorf("snapshot network mismatch")
	}
	return &out, nil
}
