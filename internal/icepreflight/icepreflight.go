package icepreflight

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	pionice "github.com/pion/ice/v4"
	"github.com/pion/stun/v3"

	"github.com/zhuoh/netscale/internal/config"
	"github.com/zhuoh/netscale/internal/control"
)

type localOffer struct {
	ufrag      string
	pwd        string
	candidates []string
	agent      *pionice.Agent
}

func ResolvePeerEndpoints(ctx context.Context, cfg *config.Config, client *control.Client, localPublicKey string, peers []control.PeerLease) []control.PeerLease {
	if !cfg.ICE.Enabled || len(peers) == 0 {
		return peers
	}

	out := append([]control.PeerLease(nil), peers...)
	slices.SortFunc(out, func(a, b control.PeerLease) int {
		return strings.Compare(a.PublicKey, b.PublicKey)
	})

	for i, peer := range out {
		if peer.PublicKey == localPublicKey {
			continue
		}

		peerCtx, cancel := context.WithTimeout(ctx, cfg.ICEConnectTimeout())
		endpoint, err := resolvePeerEndpoint(peerCtx, cfg, client, localPublicKey, peer)
		cancel()
		if err != nil {
			continue
		}
		out[i].Endpoint = endpoint
		out[i].EndpointCandidates = prependEndpointCandidate(out[i].EndpointCandidates, control.EndpointCandidate{
			Address: endpoint,
			Kind:    "ice-selected",
		})
	}

	return out
}

func resolvePeerEndpoint(ctx context.Context, cfg *config.Config, client *control.Client, localPublicKey string, peer control.PeerLease) (string, error) {
	offer, err := gatherLocalOffer(cfg)
	if err != nil {
		return "", err
	}
	defer offer.agent.Close()

	remote, err := waitForRemoteOffer(ctx, cfg, client, peer.PublicKey, offer)
	if err != nil {
		return "", err
	}
	if len(remote.RemoteCandidates) == 0 {
		return "", fmt.Errorf("peer %s has no remote ICE candidates yet", peer.PublicKey)
	}

	for _, raw := range remote.RemoteCandidates {
		candidate, err := pionice.UnmarshalCandidate(raw)
		if err != nil {
			return "", fmt.Errorf("unmarshal remote candidate: %w", err)
		}
		if err := offer.agent.AddRemoteCandidate(candidate); err != nil {
			return "", fmt.Errorf("add remote candidate: %w", err)
		}
	}

	var conn *pionice.Conn
	if localPublicKey < peer.PublicKey {
		conn, err = offer.agent.Accept(ctx, remote.RemoteUfrag, remote.RemotePwd)
	} else {
		conn, err = offer.agent.Dial(ctx, remote.RemoteUfrag, remote.RemotePwd)
	}
	if err != nil {
		return "", fmt.Errorf("run ICE checks with %s: %w", peer.PublicKey, err)
	}
	defer conn.Close()

	pair, err := offer.agent.GetSelectedCandidatePair()
	if err != nil {
		return "", fmt.Errorf("get selected ICE pair: %w", err)
	}
	if pair == nil || pair.Remote == nil {
		return "", fmt.Errorf("no selected ICE pair for %s", peer.PublicKey)
	}

	return netip.AddrPortFrom(mustAddr(pair.Remote.Address()), uint16(pair.Remote.Port())).String(), nil
}

func gatherLocalOffer(cfg *config.Config) (*localOffer, error) {
	uris, err := stunURIs(cfg.STUNServers())
	if err != nil {
		return nil, err
	}

	timeout := cfg.NATGatherTimeout()
	agent, err := pionice.NewAgent(&pionice.AgentConfig{
		Urls:              uris,
		PortMin:           uint16(cfg.Client.ListenPort),
		PortMax:           uint16(cfg.Client.ListenPort),
		NetworkTypes:      []pionice.NetworkType{pionice.NetworkTypeUDP4},
		CandidateTypes:    []pionice.CandidateType{pionice.CandidateTypeHost, pionice.CandidateTypeServerReflexive},
		STUNGatherTimeout: &timeout,
	})
	if err != nil {
		return nil, fmt.Errorf("create ICE agent: %w", err)
	}

	done := make(chan struct{})
	var candidates []string
	if err := agent.OnCandidate(func(c pionice.Candidate) {
		if c == nil {
			close(done)
			return
		}
		candidates = append(candidates, c.Marshal())
	}); err != nil {
		agent.Close()
		return nil, fmt.Errorf("set ICE candidate handler: %w", err)
	}

	ufrag, pwd, err := agent.GetLocalUserCredentials()
	if err != nil {
		agent.Close()
		return nil, fmt.Errorf("get ICE credentials: %w", err)
	}
	if err := agent.GatherCandidates(); err != nil {
		agent.Close()
		return nil, fmt.Errorf("gather ICE candidates: %w", err)
	}
	<-done

	return &localOffer{
		ufrag:      ufrag,
		pwd:        pwd,
		candidates: append([]string(nil), candidates...),
		agent:      agent,
	}, nil
}

func waitForRemoteOffer(ctx context.Context, cfg *config.Config, client *control.Client, peerPublicKey string, offer *localOffer) (*control.ICEExchangeResponse, error) {
	ticker := time.NewTicker(cfg.ICEPollInterval())
	defer ticker.Stop()

	for {
		resp, err := client.ExchangeICEOffer(ctx, cfg, control.ICEExchangeOptions{
			PeerPublicKey: peerPublicKey,
			Ufrag:         offer.ufrag,
			Pwd:           offer.pwd,
			Candidates:    offer.candidates,
		})
		if err == nil && strings.TrimSpace(resp.RemoteUfrag) != "" && strings.TrimSpace(resp.RemotePwd) != "" {
			return resp, nil
		}
		if ctx.Err() != nil {
			if err != nil {
				return nil, err
			}
			return nil, ctx.Err()
		}

		select {
		case <-ctx.Done():
			if err != nil {
				return nil, err
			}
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func stunURIs(servers []string) ([]*stun.URI, error) {
	out := make([]*stun.URI, 0, len(servers))
	for _, server := range servers {
		server = strings.TrimSpace(server)
		if server == "" {
			continue
		}
		if !strings.HasPrefix(server, "stun:") {
			server = "stun:" + server
		}
		uri, err := stun.ParseURI(server)
		if err != nil {
			return nil, fmt.Errorf("parse STUN URI %q: %w", server, err)
		}
		out = append(out, uri)
	}
	return out, nil
}

func prependEndpointCandidate(candidates []control.EndpointCandidate, candidate control.EndpointCandidate) []control.EndpointCandidate {
	out := append([]control.EndpointCandidate{candidate}, candidates...)
	normalized, err := control.NormalizeEndpointCandidates(out)
	if err != nil {
		return candidates
	}
	return normalized
}

func mustAddr(raw string) netip.Addr {
	ip := net.ParseIP(raw)
	if ip == nil {
		return netip.Addr{}
	}
	addr, _ := netip.AddrFromSlice(ip)
	return addr.Unmap()
}
