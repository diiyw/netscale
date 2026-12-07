package node

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"sort"
	"time"

	"github.com/zhuoh/netscale/internal/control"
	"github.com/zhuoh/netscale/internal/nat"
	"github.com/zhuoh/netscale/internal/state"
	"github.com/zhuoh/netscale/internal/system"
	"github.com/zhuoh/netscale/internal/wgruntime"
)

const (
	reconnectDelay       = 2 * time.Second
	stunGatherTimeout    = 3 * time.Second
	directConnectTimeout = 5 * time.Second
)

func Run(ctx context.Context, profile *state.Profile) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := runSession(ctx, profile); err != nil && ctx.Err() == nil {
			var fatal permanentError
			if errors.As(err, &fatal) {
				return fatal.err
			}
			log.Printf("connection lost: %v; retrying in %s", err, reconnectDelay)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(reconnectDelay):
		}
	}
}

type permanentError struct {
	err error
}

func (e permanentError) Error() string {
	return e.err.Error()
}

func runSession(ctx context.Context, profile *state.Profile) error {
	candidates, err := nat.GatherEndpointCandidates(
		ctx,
		profile.STUNServers,
		profile.Runtime.ListenPort,
		stunGatherTimeout,
	)
	if err != nil {
		log.Printf("STUN discovery degraded: %v", err)
	}
	session, welcome, err := control.Dial(ctx, profile, candidates)
	if err != nil {
		if errors.Is(err, control.ErrDeviceUnauthorized) {
			return permanentError{err: fmt.Errorf("device authorization was revoked; run netscale up -reset")}
		}
		return err
	}
	defer session.Close()
	address, cidr, err := sessionNetwork(profile, welcome)
	if err != nil {
		return err
	}

	runner, err := wgruntime.New(wgruntime.Config{
		InterfaceName:       profile.Runtime.InterfaceName,
		PrivateKey:          profile.PrivateKey,
		ListenPort:          profile.Runtime.ListenPort,
		MTU:                 profile.Runtime.MTU,
		PersistentKeepalive: profile.Runtime.PersistentKeepalive,
	}, session)
	if err != nil {
		return permanentError{err: err}
	}
	defer runner.Close()

	if err := system.ConfigureInterface(
		profile.Runtime.InterfaceName,
		profile.Runtime.MTU,
		address,
		[]string{cidr},
	); err != nil {
		return permanentError{err: fmt.Errorf("configure interface: %w", err)}
	}

	peers := make(map[string]control.PeerLease, len(welcome.Peers))
	for _, peer := range welcome.Peers {
		if peer.Online {
			peers[peer.PublicKey] = peer
		}
	}
	if err := runner.ApplyPeers(peerList(peers)); err != nil {
		return permanentError{err: err}
	}
	if err := runner.Up(); err != nil {
		return permanentError{err: err}
	}
	log.Printf("mesh is up on %s with %d peer(s)", profile.Runtime.InterfaceName, len(peers))

	fallback := make(chan string, 64)
	timers := make(map[string]*time.Timer)
	defer func() {
		for _, timer := range timers {
			timer.Stop()
		}
	}()
	scheduleFallbacks(peers, timers, fallback)

	for {
		select {
		case <-ctx.Done():
			return nil
		case err, ok := <-session.Done():
			if !ok || err == nil {
				return fmt.Errorf("control websocket closed")
			}
			return err
		case event, ok := <-session.Events():
			if !ok {
				return fmt.Errorf("control event stream closed")
			}
			changedKey, changed := applyEvent(peers, event)
			if event.Type == "error" {
				log.Printf("control plane error: %s", event.Error)
			}
			if !changed {
				continue
			}
			if err := runner.ApplyPeers(peerList(peers)); err != nil {
				return permanentError{err: err}
			}
			if peer, exists := peers[changedKey]; exists {
				scheduleFallback(peer, timers, fallback)
			} else if timer := timers[changedKey]; timer != nil {
				timer.Stop()
				delete(timers, changedKey)
			}
		case publicKey := <-fallback:
			delete(timers, publicKey)
			if _, exists := peers[publicKey]; !exists || runner.HasHandshake(publicKey) {
				continue
			}
			if err := runner.UseRelay(publicKey); err != nil {
				log.Printf("relay fallback for %s failed: %v", shortKey(publicKey), err)
				continue
			}
			log.Printf("peer %s switched to encrypted WebSocket relay", shortKey(publicKey))
		}
	}
}

func sessionNetwork(profile *state.Profile, welcome control.Welcome) (address, cidr string, err error) {
	address, cidr = welcome.Self.Address, welcome.Network.CIDR
	if address == "" && cidr == "" {
		return profile.Node.Address, profile.Network.CIDR, nil
	}
	network, err := netip.ParsePrefix(cidr)
	if err != nil {
		return "", "", fmt.Errorf("control welcome network CIDR: %w", err)
	}
	host, err := netip.ParsePrefix(address)
	if err != nil {
		return "", "", fmt.Errorf("control welcome node address: %w", err)
	}
	if host.Bits() != host.Addr().BitLen() || !network.Contains(host.Addr()) {
		return "", "", fmt.Errorf("control welcome node address %q must be a host prefix within %q", address, cidr)
	}
	return address, network.Masked().String(), nil
}

func applyEvent(peers map[string]control.PeerLease, event control.Event) (string, bool) {
	switch event.Type {
	case "peer.upsert":
		if !event.Peer.Online {
			return event.Peer.PublicKey, false
		}
		peers[event.Peer.PublicKey] = event.Peer
		return event.Peer.PublicKey, true
	case "peer.offline", "peer.removed":
		if _, exists := peers[event.PublicKey]; !exists {
			return event.PublicKey, false
		}
		delete(peers, event.PublicKey)
		return event.PublicKey, true
	default:
		return "", false
	}
}

func peerList(peers map[string]control.PeerLease) []control.PeerLease {
	keys := make([]string, 0, len(peers))
	for publicKey := range peers {
		keys = append(keys, publicKey)
	}
	sort.Strings(keys)
	out := make([]control.PeerLease, 0, len(keys))
	for _, publicKey := range keys {
		out = append(out, peers[publicKey])
	}
	return out
}

func scheduleFallbacks(
	peers map[string]control.PeerLease,
	timers map[string]*time.Timer,
	fallback chan<- string,
) {
	for _, peer := range peers {
		scheduleFallback(peer, timers, fallback)
	}
}

func scheduleFallback(peer control.PeerLease, timers map[string]*time.Timer, fallback chan<- string) {
	if timer := timers[peer.PublicKey]; timer != nil {
		timer.Stop()
	}
	if peer.PreferredEndpoint() == "" {
		return
	}
	publicKey := peer.PublicKey
	timers[publicKey] = time.AfterFunc(directConnectTimeout, func() {
		select {
		case fallback <- publicKey:
		default:
		}
	})
}

func shortKey(publicKey string) string {
	if len(publicKey) <= 12 {
		return publicKey
	}
	return publicKey[:12]
}
