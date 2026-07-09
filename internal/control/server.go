package control

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"sync"
	"time"

	"github.com/zhuoh/netscale/internal/config"
	"github.com/zhuoh/netscale/internal/discovery"
)

type registry struct {
	mu         sync.Mutex
	networks   map[string]map[string]Registration
	iceOffers  map[string]map[string]map[string]ICEOffer
	tombstones map[string]map[string]Tombstone
	db         *sql.DB
}

type Tombstone struct {
	PublicKey string
	NodeName  string
	Address   string
	OnlineAt  time.Time
	RemovedAt time.Time
}

func (r Registration) onlineAt() time.Time {
	if !r.OnlineAt.IsZero() {
		return r.OnlineAt
	}
	return r.Node.LastSeenAt
}

func newRegistry() *registry {
	return &registry{
		networks:   make(map[string]map[string]Registration),
		iceOffers:  make(map[string]map[string]map[string]ICEOffer),
		tombstones: make(map[string]map[string]Tombstone),
	}
}

func (r *registry) upsert(networkID string, node Registration) []PeerLease {
	peers, _ := r.upsertRegistration(networkID, node)
	return peers
}

func (r *registry) upsertRegistration(networkID string, node Registration) ([]PeerLease, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	peers, changed, dirty := r.upsertRegistrationLocked(networkID, node)
	if dirty {
		r.logFlushErrorLocked("persist registration state")
	}
	return peers, changed
}

func (r *registry) upsertRegistrationLocked(networkID string, node Registration) ([]PeerLease, bool, bool) {
	if _, ok := r.networks[networkID]; !ok {
		r.networks[networkID] = make(map[string]Registration)
	}
	if _, ok := r.tombstones[networkID]; !ok {
		r.tombstones[networkID] = make(map[string]Tombstone)
	}
	if node.OnlineAt.IsZero() {
		node.OnlineAt = node.Node.LastSeenAt
	}
	if tombstone, ok := r.tombstones[networkID][node.Node.PublicKey]; ok && !node.Node.LastSeenAt.After(tombstone.RemovedAt) {
		peers, dirty := r.currentPeersLocked(networkID, node.Node.PublicKey)
		return peers, false, dirty
	}
	if existing, ok := r.networks[networkID][node.Node.PublicKey]; ok {
		if node.Node.LastSeenAt.Before(existing.Node.LastSeenAt) {
			peers, dirty := r.currentPeersLocked(networkID, node.Node.PublicKey)
			return peers, false, dirty
		}
		if node.Node.LastSeenAt.Equal(existing.Node.LastSeenAt) && !node.ExpiresAt.After(existing.ExpiresAt) {
			peers, dirty := r.currentPeersLocked(networkID, node.Node.PublicKey)
			return peers, false, dirty
		}
		if !existing.OnlineAt.IsZero() {
			node.OnlineAt = existing.OnlineAt
		}
	}
	dirty := false
	if _, ok := r.tombstones[networkID][node.Node.PublicKey]; ok {
		dirty = true
	}
	delete(r.tombstones[networkID], node.Node.PublicKey)
	r.networks[networkID][node.Node.PublicKey] = node
	dirty = true

	peers, peersDirty := r.currentPeersLocked(networkID, node.Node.PublicKey)
	return peers, true, dirty || peersDirty
}

func (r *registry) currentPeersLocked(networkID, selfPublicKey string) ([]PeerLease, bool) {
	peers := make([]PeerLease, 0, len(r.networks[networkID]))
	now := time.Now()
	dirty := false
	for publicKey, peer := range r.networks[networkID] {
		if now.After(peer.ExpiresAt) {
			delete(r.networks[networkID], publicKey)
			if r.recordTombstoneLocked(networkID, Tombstone{
				PublicKey: publicKey,
				NodeName:  peer.Node.NodeName,
				Address:   peer.Node.Address,
				OnlineAt:  peer.onlineAt(),
				RemovedAt: peer.ExpiresAt,
			}) {
				dirty = true
			}
			dirty = true
			continue
		}
		if publicKey == selfPublicKey {
			continue
		}
		peers = append(peers, peer.Node)
	}
	return peers, dirty
}

func (r *registry) cleanup(expiredBefore, tombstoneBefore time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()

	dirty := r.cleanupLocked(expiredBefore, tombstoneBefore)
	if dirty {
		r.logFlushErrorLocked("persist cleanup state")
	}
}

func (r *registry) cleanupLocked(expiredBefore, tombstoneBefore time.Time) bool {
	dirty := false
	for networkID, peers := range r.networks {
		for publicKey, peer := range peers {
			if expiredBefore.After(peer.ExpiresAt) || expiredBefore.Equal(peer.ExpiresAt) {
				delete(peers, publicKey)
				if r.recordTombstoneLocked(networkID, Tombstone{
					PublicKey: publicKey,
					NodeName:  peer.Node.NodeName,
					Address:   peer.Node.Address,
					OnlineAt:  peer.onlineAt(),
					RemovedAt: peer.ExpiresAt,
				}) {
					dirty = true
				}
				dirty = true
			}
		}
		if len(peers) == 0 {
			delete(r.networks, networkID)
			dirty = true
		}
	}

	for networkID, pairs := range r.iceOffers {
		for pairID, offers := range pairs {
			for publicKey, offer := range offers {
				if expiredBefore.After(offer.ExpiresAt) || expiredBefore.Equal(offer.ExpiresAt) {
					delete(offers, publicKey)
					dirty = true
				}
			}
			if len(offers) == 0 {
				delete(pairs, pairID)
				dirty = true
			}
		}
		if len(pairs) == 0 {
			delete(r.iceOffers, networkID)
			dirty = true
		}
	}

	for networkID, tombstones := range r.tombstones {
		for publicKey, tombstone := range tombstones {
			if tombstone.RemovedAt.Before(tombstoneBefore) || tombstone.RemovedAt.Equal(tombstoneBefore) {
				delete(tombstones, publicKey)
				dirty = true
			}
		}
		if len(tombstones) == 0 {
			delete(r.tombstones, networkID)
			dirty = true
		}
	}
	return dirty
}

func (r *registry) remove(networkID, publicKey string, removedAt time.Time) Tombstone {
	r.mu.Lock()
	defer r.mu.Unlock()

	tombstone, dirty := r.removeLocked(networkID, publicKey, removedAt)
	if dirty {
		r.logFlushErrorLocked("persist unregister state")
	}
	return tombstone
}

func (r *registry) removeTombstone(networkID string, tombstone Tombstone) Tombstone {
	r.mu.Lock()
	defer r.mu.Unlock()

	stored, dirty := r.removeTombstoneLocked(networkID, tombstone)
	if dirty {
		r.logFlushErrorLocked("persist unregister state")
	}
	return stored
}

func (r *registry) removeLocked(networkID, publicKey string, removedAt time.Time) (Tombstone, bool) {
	return r.removeTombstoneLocked(networkID, Tombstone{PublicKey: publicKey, RemovedAt: removedAt})
}

func (r *registry) removeTombstoneLocked(networkID string, tombstone Tombstone) (Tombstone, bool) {
	dirty := false
	peers, ok := r.networks[networkID]
	if !ok {
		if r.recordTombstoneLocked(networkID, tombstone) {
			dirty = true
		}
	} else {
		if existing, exists := peers[tombstone.PublicKey]; exists {
			if tombstone.NodeName == "" {
				tombstone.NodeName = existing.Node.NodeName
			}
			if tombstone.Address == "" {
				tombstone.Address = existing.Node.Address
			}
			if tombstone.OnlineAt.IsZero() {
				tombstone.OnlineAt = existing.onlineAt()
			}
			delete(peers, tombstone.PublicKey)
			dirty = true
		}
		if len(peers) == 0 {
			delete(r.networks, networkID)
			dirty = true
		}
		if r.recordTombstoneLocked(networkID, tombstone) {
			dirty = true
		}
	}

	pairs, ok := r.iceOffers[networkID]
	if !ok {
		return r.tombstones[networkID][tombstone.PublicKey], dirty
	}
	for pairID, offers := range pairs {
		if _, exists := offers[tombstone.PublicKey]; exists {
			delete(offers, tombstone.PublicKey)
			dirty = true
		}
		if len(offers) == 0 {
			delete(pairs, pairID)
			dirty = true
		}
	}
	if len(pairs) == 0 {
		delete(r.iceOffers, networkID)
		dirty = true
	}
	return r.tombstones[networkID][tombstone.PublicKey], dirty
}

func (r *registry) recordTombstoneLocked(networkID string, tombstone Tombstone) bool {
	if _, ok := r.tombstones[networkID]; !ok {
		r.tombstones[networkID] = make(map[string]Tombstone)
	}
	existing, ok := r.tombstones[networkID][tombstone.PublicKey]
	if !ok || tombstone.RemovedAt.After(existing.RemovedAt) {
		if tombstone.NodeName == "" {
			tombstone.NodeName = existing.NodeName
		}
		if tombstone.Address == "" {
			tombstone.Address = existing.Address
		}
		if tombstone.OnlineAt.IsZero() {
			tombstone.OnlineAt = existing.OnlineAt
		}
		r.tombstones[networkID][tombstone.PublicKey] = tombstone
		return true
	}
	if tombstone.RemovedAt.Equal(existing.RemovedAt) {
		updated := existing
		if updated.NodeName == "" && tombstone.NodeName != "" {
			updated.NodeName = tombstone.NodeName
		}
		if updated.Address == "" && tombstone.Address != "" {
			updated.Address = tombstone.Address
		}
		if updated.OnlineAt.IsZero() && !tombstone.OnlineAt.IsZero() {
			updated.OnlineAt = tombstone.OnlineAt
		}
		if updated != existing {
			r.tombstones[networkID][tombstone.PublicKey] = updated
			return true
		}
	}
	return false
}

func (r *registry) upsertICEOffer(networkID string, offer ICEOffer) *ICEOffer {
	r.mu.Lock()
	defer r.mu.Unlock()

	dirty := r.upsertICEOfferLocked(networkID, offer)

	pairID := icePairID(offer.PublicKey, offer.PeerPublicKey)
	remote, ok := r.iceOffers[networkID][pairID][offer.PeerPublicKey]
	if !ok {
		if dirty {
			r.logFlushErrorLocked("persist ICE offer state")
		}
		return nil
	}
	now := time.Now()
	if now.After(remote.ExpiresAt) {
		delete(r.iceOffers[networkID][pairID], offer.PeerPublicKey)
		dirty = true
		r.logFlushErrorLocked("persist ICE offer expiry")
		return nil
	}
	if dirty {
		r.logFlushErrorLocked("persist ICE offer state")
	}

	clone := remote
	clone.Candidates = append([]string(nil), remote.Candidates...)
	return &clone
}

func (r *registry) applyICEOffer(networkID string, offer ICEOffer) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.upsertICEOfferLocked(networkID, offer) {
		r.logFlushErrorLocked("persist replicated ICE offer")
	}
}

func (r *registry) upsertICEOfferLocked(networkID string, offer ICEOffer) bool {
	if time.Now().After(offer.ExpiresAt) {
		return false
	}
	if _, ok := r.iceOffers[networkID]; !ok {
		r.iceOffers[networkID] = make(map[string]map[string]ICEOffer)
	}

	pairID := icePairID(offer.PublicKey, offer.PeerPublicKey)
	if _, ok := r.iceOffers[networkID][pairID]; !ok {
		r.iceOffers[networkID][pairID] = make(map[string]ICEOffer)
	}
	if existing, ok := r.iceOffers[networkID][pairID][offer.PublicKey]; ok {
		if offer.ExpiresAt.Before(existing.ExpiresAt) {
			return false
		}
		if offer.ExpiresAt.Equal(existing.ExpiresAt) && len(offer.Candidates) <= len(existing.Candidates) {
			return false
		}
	}
	r.iceOffers[networkID][pairID][offer.PublicKey] = offer
	return true
}

func icePairID(a, b string) string {
	if a < b {
		return a + ":" + b
	}
	return b + ":" + a
}

func (r *registry) snapshot(networkID string) ClusterSnapshotResponse {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := ClusterSnapshotResponse{
		NetworkID:      networkID,
		GeneratedAtUTC: time.Now().UTC(),
	}

	for _, registration := range r.networks[networkID] {
		out.Registrations = append(out.Registrations, ReplicatedRegistration{
			NetworkID: networkID,
			Node:      registration.Node,
			OnlineAt:  registration.OnlineAt,
			ExpiresAt: registration.ExpiresAt,
		})
	}

	for publicKey, tombstone := range r.tombstones[networkID] {
		out.Tombstones = append(out.Tombstones, ReplicatedTombstone{
			NetworkID: networkID,
			PublicKey: publicKey,
			NodeName:  tombstone.NodeName,
			Address:   tombstone.Address,
			OnlineAt:  tombstone.OnlineAt,
			RemovedAt: tombstone.RemovedAt,
		})
	}

	now := time.Now()
	for _, pairOffers := range r.iceOffers[networkID] {
		for _, offer := range pairOffers {
			if now.After(offer.ExpiresAt) {
				continue
			}
			out.ICEOffers = append(out.ICEOffers, ReplicatedICEOffer{
				NetworkID: networkID,
				Offer:     offer,
			})
		}
	}

	return out
}

func (r *registry) applySnapshot(snapshot *ClusterSnapshotResponse) {
	r.mu.Lock()
	defer r.mu.Unlock()

	dirty := false
	for _, registration := range snapshot.Registrations {
		_, _, changed := r.upsertRegistrationLocked(snapshot.NetworkID, Registration{
			NetworkID: snapshot.NetworkID,
			Node:      registration.Node,
			OnlineAt:  registration.OnlineAt,
			ExpiresAt: registration.ExpiresAt,
		})
		if changed {
			dirty = true
		}
	}
	for _, tombstone := range snapshot.Tombstones {
		_, changed := r.removeTombstoneLocked(snapshot.NetworkID, Tombstone{
			PublicKey: tombstone.PublicKey,
			NodeName:  tombstone.NodeName,
			Address:   tombstone.Address,
			OnlineAt:  tombstone.OnlineAt,
			RemovedAt: tombstone.RemovedAt,
		})
		if changed {
			dirty = true
		}
	}
	for _, replicated := range snapshot.ICEOffers {
		if r.upsertICEOfferLocked(snapshot.NetworkID, replicated.Offer) {
			dirty = true
		}
	}
	if dirty {
		r.logFlushErrorLocked("persist replicated snapshot")
	}
}

func (r *registry) listNodes(networkID string, now time.Time) []NodeView {
	r.mu.Lock()
	defer r.mu.Unlock()

	nodes := make([]NodeView, 0, len(r.networks[networkID])+len(r.tombstones[networkID]))
	seen := make(map[string]struct{}, len(r.networks[networkID]))

	for publicKey, registration := range r.networks[networkID] {
		seen[publicKey] = struct{}{}
		onlineAt := registration.onlineAt().UTC()
		expiresAt := registration.ExpiresAt.UTC()
		node := NodeView{
			NodeName:  registration.Node.NodeName,
			Address:   registration.Node.Address,
			PublicKey: publicKey,
			Status:    "online",
			OnlineAt:  &onlineAt,
			ExpiresAt: &expiresAt,
		}
		if now.After(registration.ExpiresAt) || now.Equal(registration.ExpiresAt) {
			offlineAt := registration.ExpiresAt.UTC()
			node.Status = "offline"
			node.OfflineAt = &offlineAt
		}
		nodes = append(nodes, node)
	}

	for publicKey, tombstone := range r.tombstones[networkID] {
		if _, ok := seen[publicKey]; ok {
			continue
		}
		offlineAt := tombstone.RemovedAt.UTC()
		onlineAt := tombstone.OnlineAt.UTC()
		var onlineAtPtr *time.Time
		if !tombstone.OnlineAt.IsZero() {
			onlineAtPtr = &onlineAt
		}
		nodes = append(nodes, NodeView{
			NodeName:  tombstone.NodeName,
			Address:   tombstone.Address,
			PublicKey: publicKey,
			Status:    "offline",
			OnlineAt:  onlineAtPtr,
			OfflineAt: &offlineAt,
		})
	}

	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].Status != nodes[j].Status {
			return nodes[i].Status == "online"
		}
		if nodes[i].NodeName != nodes[j].NodeName {
			return nodes[i].NodeName < nodes[j].NodeName
		}
		if nodes[i].Address != nodes[j].Address {
			return nodes[i].Address < nodes[j].Address
		}
		return nodes[i].PublicKey < nodes[j].PublicKey
	})

	return nodes
}

func (r *registry) logFlushErrorLocked(action string) {
	if err := r.flushLocked(); err != nil {
		log.Printf("%s failed: %v", action, err)
	}
}

func RunServer(ctx context.Context, cfg *config.Config) error {
	registry, err := newPersistentRegistry(cfg)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := registry.Close(); closeErr != nil {
			log.Printf("close registry state db failed: %v", closeErr)
		}
	}()
	replicator := newClusterReplicator(cfg)
	mux := http.NewServeMux()

	if cfg.Discovery.Enabled {
		stopDiscovery, err := discovery.Start(ctx, cfg)
		if err != nil {
			return err
		}
		defer stopDiscovery()
		log.Printf("mDNS discovery advertising %s on %s", cfg.Network.Name, cfg.Discovery.Service)
	}

	mux.HandleFunc(healthPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		writeJSON(w, http.StatusOK, HealthResponse{
			Status:      "ok",
			NetworkID:   NetworkID(cfg.Network),
			NetworkName: cfg.Network.Name,
			NetworkCIDR: cfg.Network.CIDR,
			ServerTime:  time.Now().UTC(),
		})
	})
	registerNodeRoutes(mux, cfg, registry)

	mux.HandleFunc(clusterRegisterPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		var req ClusterRegisterRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if err := authorizeClusterRegisterRequest(cfg, req, time.Now()); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		_, _ = registry.upsertRegistration(req.Registration.NetworkID, Registration{
			NetworkID: req.Registration.NetworkID,
			Node:      req.Registration.Node,
			ExpiresAt: req.Registration.ExpiresAt,
		})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc(clusterUnregisterPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		var req ClusterUnregisterRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if err := authorizeClusterUnregisterRequest(cfg, req, time.Now()); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		registry.removeTombstone(req.Tombstone.NetworkID, Tombstone{
			PublicKey: req.Tombstone.PublicKey,
			NodeName:  req.Tombstone.NodeName,
			Address:   req.Tombstone.Address,
			OnlineAt:  req.Tombstone.OnlineAt,
			RemovedAt: req.Tombstone.RemovedAt,
		})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc(clusterICEOfferPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		var req ClusterICEOfferRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if err := authorizeClusterICEOfferRequest(cfg, req, time.Now()); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}

		registry.applyICEOffer(req.Offer.NetworkID, req.Offer.Offer)
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc(clusterSnapshotPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		var req ClusterSnapshotRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if err := authorizeClusterSnapshotRequest(cfg, req, time.Now()); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}

		networkID := NetworkID(config.NetworkConfig{
			Name: req.NetworkName,
			Key:  cfg.Network.Key,
			CIDR: req.NetworkCIDR,
		})
		writeJSON(w, http.StatusOK, registry.snapshot(networkID))
	})

	mux.HandleFunc(registerPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		var req RegisterRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if err := ValidateRegisterRequest(req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := authorizeRegisterRequest(cfg, req, time.Now()); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}

		networkID := NetworkID(config.NetworkConfig{
			Name: req.NetworkName,
			Key:  cfg.Network.Key,
			CIDR: req.NetworkCIDR,
		})

		endpoint, observed, candidates, err := resolveEndpointAdvertisement(r, req)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}

		now := time.Now()
		registration := Registration{
			NetworkID: networkID,
			Node: PeerLease{
				NodeName:           req.NodeName,
				Address:            req.Address,
				PublicKey:          req.PublicKey,
				Endpoint:           endpoint,
				EndpointCandidates: candidates,
				LastSeenAt:         now,
			},
			OnlineAt:  now,
			ExpiresAt: now.Add(cfg.ServerPeerTTL()),
		}

		peers := registry.upsert(networkID, registration)
		go replicator.replicateRegistration(context.Background(), registration)
		writeJSON(w, http.StatusOK, RegisterResponse{
			NetworkID:            networkID,
			ObservedEndpoint:     observed,
			AdvertisedEndpoint:   endpoint,
			AdvertisedCandidates: candidates,
			Peers:                peers,
			ExpiresAt:            registration.ExpiresAt,
		})
	})

	mux.HandleFunc(unregisterPath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		var req UnregisterRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if err := ValidateUnregisterRequest(req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := authorizeUnregisterRequest(cfg, req, time.Now()); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}

		networkID := NetworkID(config.NetworkConfig{
			Name: req.NetworkName,
			Key:  cfg.Network.Key,
			CIDR: req.NetworkCIDR,
		})
		removedAt := time.Now().UTC()
		tombstone := registry.remove(networkID, req.PublicKey, removedAt)
		go replicator.replicateUnregister(context.Background(), ReplicatedTombstone{
			NetworkID: networkID,
			PublicKey: tombstone.PublicKey,
			NodeName:  tombstone.NodeName,
			Address:   tombstone.Address,
			OnlineAt:  tombstone.OnlineAt,
			RemovedAt: tombstone.RemovedAt,
		})
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc(iceExchangePath, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		var req ICEExchangeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON payload")
			return
		}
		if err := ValidateICEExchangeRequest(req); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := authorizeICEExchangeRequest(cfg, req, time.Now()); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}

		networkID := NetworkID(config.NetworkConfig{
			Name: req.NetworkName,
			Key:  cfg.Network.Key,
			CIDR: req.NetworkCIDR,
		})

		offer := ICEOffer{
			PublicKey:     req.PublicKey,
			PeerPublicKey: req.PeerPublicKey,
			Ufrag:         req.Ufrag,
			Pwd:           req.Pwd,
			Candidates:    append([]string(nil), req.Candidates...),
			ExpiresAt:     time.Now().Add(cfg.ServerPeerTTL()),
		}
		remote := registry.upsertICEOffer(networkID, offer)
		go replicator.replicateICEOffer(context.Background(), networkID, offer)

		resp := ICEExchangeResponse{}
		if remote != nil {
			resp = ICEExchangeResponse{
				RemotePublicKey:  remote.PublicKey,
				RemoteUfrag:      remote.Ufrag,
				RemotePwd:        remote.Pwd,
				RemoteCandidates: append([]string(nil), remote.Candidates...),
				ExpiresAt:        remote.ExpiresAt,
			}
		}
		writeJSON(w, http.StatusOK, resp)
	})

	server := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           mux,
		ReadHeaderTimeout: cfg.ServerReadHeaderTimeout(),
	}

	go func() {
		ticker := time.NewTicker(cfg.ServerCleanupInterval())
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				now := time.Now().UTC()
				registry.cleanup(now, now.Add(-2*cfg.ServerPeerTTL()))
			}
		}
	}()

	go replicator.syncLoop(ctx, registry)

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	log.Printf("control plane listening on %s", cfg.Server.Listen)
	if cfg.Server.HasTLS() {
		err = server.ListenAndServeTLS(cfg.Server.TLSCertFile, cfg.Server.TLSKeyFile)
	} else {
		err = server.ListenAndServe()
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}

	return nil
}

func authorizeRegisterRequest(cfg *config.Config, req RegisterRequest, now time.Time) error {
	if err := authorizeNetworkIdentity(cfg, req.NetworkName, req.NetworkCIDR); err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now); err != nil {
		return err
	}
	expected := signRegisterRequest(req, cfg.Network.Key)
	if subtle.ConstantTimeCompare([]byte(req.Signature), []byte(expected)) != 1 {
		return errors.New("invalid request signature")
	}
	return nil
}

func authorizeClusterRegisterRequest(cfg *config.Config, req ClusterRegisterRequest, now time.Time) error {
	if err := authorizeNetworkIdentity(cfg, req.NetworkName, req.NetworkCIDR); err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now); err != nil {
		return err
	}
	expected := signClusterRegisterRequest(req, cfg.Network.Key)
	if subtle.ConstantTimeCompare([]byte(req.Signature), []byte(expected)) != 1 {
		return errors.New("invalid cluster register signature")
	}
	return nil
}

func authorizeClusterUnregisterRequest(cfg *config.Config, req ClusterUnregisterRequest, now time.Time) error {
	if err := authorizeNetworkIdentity(cfg, req.NetworkName, req.NetworkCIDR); err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now); err != nil {
		return err
	}
	expected := signClusterUnregisterRequest(req, cfg.Network.Key)
	if subtle.ConstantTimeCompare([]byte(req.Signature), []byte(expected)) != 1 {
		return errors.New("invalid cluster unregister signature")
	}
	return nil
}

func authorizeClusterSnapshotRequest(cfg *config.Config, req ClusterSnapshotRequest, now time.Time) error {
	if err := authorizeNetworkIdentity(cfg, req.NetworkName, req.NetworkCIDR); err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now); err != nil {
		return err
	}
	expected := signClusterSnapshotRequest(req, cfg.Network.Key)
	if subtle.ConstantTimeCompare([]byte(req.Signature), []byte(expected)) != 1 {
		return errors.New("invalid cluster snapshot signature")
	}
	return nil
}

func authorizeClusterICEOfferRequest(cfg *config.Config, req ClusterICEOfferRequest, now time.Time) error {
	if err := authorizeNetworkIdentity(cfg, req.NetworkName, req.NetworkCIDR); err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now); err != nil {
		return err
	}
	expected := signClusterICEOfferRequest(req, cfg.Network.Key)
	if subtle.ConstantTimeCompare([]byte(req.Signature), []byte(expected)) != 1 {
		return errors.New("invalid cluster ICE offer signature")
	}
	return nil
}

func authorizeUnregisterRequest(cfg *config.Config, req UnregisterRequest, now time.Time) error {
	if err := authorizeNetworkIdentity(cfg, req.NetworkName, req.NetworkCIDR); err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now); err != nil {
		return err
	}
	expected := signUnregisterRequest(req, cfg.Network.Key)
	if subtle.ConstantTimeCompare([]byte(req.Signature), []byte(expected)) != 1 {
		return errors.New("invalid request signature")
	}
	return nil
}

func authorizeICEExchangeRequest(cfg *config.Config, req ICEExchangeRequest, now time.Time) error {
	if err := authorizeNetworkIdentity(cfg, req.NetworkName, req.NetworkCIDR); err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now); err != nil {
		return err
	}
	expected := signICEExchangeRequest(req, cfg.Network.Key)
	if subtle.ConstantTimeCompare([]byte(req.Signature), []byte(expected)) != 1 {
		return errors.New("invalid request signature")
	}
	return nil
}

func authorizeNetworkIdentity(cfg *config.Config, networkName, networkCIDR string) error {
	if networkName != cfg.Network.Name {
		return errors.New("network_name does not match server network")
	}
	if networkCIDR != cfg.Network.CIDR {
		return errors.New("network_cidr does not match server network")
	}
	return nil
}

func resolveEndpointAdvertisement(r *http.Request, req RegisterRequest) (string, string, []EndpointCandidate, error) {
	observed, err := observedEndpoint(r, req.ListenPort)
	if err != nil {
		return "", "", nil, err
	}

	rawCandidates := make([]EndpointCandidate, 0, len(req.EndpointCandidates)+2)
	if req.Endpoint != "" {
		rawCandidates = append(rawCandidates, EndpointCandidate{
			Address: req.Endpoint,
			Kind:    EndpointCandidateKindExplicit,
		})
	}
	rawCandidates = append(rawCandidates, req.EndpointCandidates...)
	rawCandidates = append(rawCandidates, EndpointCandidate{
		Address: observed,
		Kind:    EndpointCandidateKindObserved,
	})

	candidates, err := NormalizeEndpointCandidates(rawCandidates)
	if err != nil {
		return "", "", nil, err
	}
	if len(candidates) == 0 {
		return "", "", nil, errors.New("no usable endpoint candidates")
	}

	return candidates[0].Address, observed, candidates, nil
}

func observedEndpoint(r *http.Request, listenPort int) (string, error) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return "", err
	}

	ip, err := netip.ParseAddr(host)
	if err != nil {
		return "", err
	}

	return netip.AddrPortFrom(ip.Unmap(), uint16(listenPort)).String(), nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
