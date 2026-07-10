package nat

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/pion/stun/v3"

	"github.com/zhuoh/netscale/internal/control"
)

const EndpointCandidateKindSTUN = "stun"

func GatherEndpointCandidates(
	ctx context.Context,
	servers []string,
	listenPort int,
	timeout time.Duration,
) ([]control.EndpointCandidate, error) {
	if len(servers) == 0 {
		return nil, nil
	}

	var (
		candidates []control.EndpointCandidate
		errs       []error
	)

	for _, server := range servers {
		candidate, err := gatherSTUNCandidate(ctx, server, listenPort, timeout)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", server, err))
			continue
		}
		candidates = append(candidates, candidate)
		break
	}

	candidates = deduplicateCandidates(candidates)
	if len(candidates) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(errs) > 0 {
		return candidates, errors.Join(errs...)
	}
	return candidates, nil
}

func deduplicateCandidates(candidates []control.EndpointCandidate) []control.EndpointCandidate {
	seen := make(map[string]struct{}, len(candidates))
	out := make([]control.EndpointCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		candidate.Address = strings.TrimSpace(candidate.Address)
		if candidate.Address == "" {
			continue
		}
		if _, exists := seen[candidate.Address]; exists {
			continue
		}
		seen[candidate.Address] = struct{}{}
		out = append(out, candidate)
	}
	return out
}

func gatherSTUNCandidate(ctx context.Context, rawServer string, listenPort int, timeout time.Duration) (control.EndpointCandidate, error) {
	addr, network, err := resolveSTUNServer(rawServer)
	if err != nil {
		return control.EndpointCandidate{}, err
	}

	conn, err := net.ListenUDP(network, &net.UDPAddr{Port: listenPort})
	if err != nil {
		return control.EndpointCandidate{}, fmt.Errorf("listen %s on %d: %w", network, listenPort, err)
	}
	defer conn.Close()

	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return control.EndpointCandidate{}, fmt.Errorf("set deadline: %w", err)
	}

	request := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	if _, err := conn.WriteToUDP(request.Raw, addr); err != nil {
		return control.EndpointCandidate{}, fmt.Errorf("send binding request: %w", err)
	}

	buf := make([]byte, 1500)
	for {
		n, responseAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				return control.EndpointCandidate{}, ctx.Err()
			}
			return control.EndpointCandidate{}, fmt.Errorf("read binding response: %w", err)
		}

		var message stun.Message
		message.Raw = append(message.Raw[:0], buf[:n]...)
		if err := message.Decode(); err != nil {
			continue
		}
		sameServer := addr.IP.IsUnspecified() || responseAddr.IP.Equal(addr.IP)
		if responseAddr.Port != addr.Port || !sameServer || message.TransactionID != request.TransactionID {
			continue
		}

		var xorAddr stun.XORMappedAddress
		if err := xorAddr.GetFrom(&message); err != nil {
			continue
		}

		addrPort, err := stunAddressToAddrPort(xorAddr)
		if err != nil {
			return control.EndpointCandidate{}, err
		}
		return control.EndpointCandidate{
			Address: addrPort.String(),
			Kind:    EndpointCandidateKindSTUN,
		}, nil
	}
}

func resolveSTUNServer(raw string) (*net.UDPAddr, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", fmt.Errorf("empty STUN server")
	}

	if strings.HasPrefix(raw, "stun:") {
		uri, err := stun.ParseURI(raw)
		if err != nil {
			return nil, "", fmt.Errorf("parse STUN URI: %w", err)
		}
		if uri.Scheme != stun.SchemeTypeSTUN {
			return nil, "", fmt.Errorf("unsupported STUN URI scheme %q", raw)
		}
		return resolveUDPAddr(net.JoinHostPort(uri.Host, fmt.Sprintf("%d", uri.Port)))
	}

	return resolveUDPAddr(raw)
}

func resolveUDPAddr(address string) (*net.UDPAddr, string, error) {
	addr, err := net.ResolveUDPAddr("udp", address)
	if err != nil {
		return nil, "", fmt.Errorf("resolve UDP addr %q: %w", address, err)
	}
	network := "udp4"
	if addr.IP != nil && addr.IP.To4() == nil {
		network = "udp6"
	}
	return addr, network, nil
}

func stunAddressToAddrPort(address stun.XORMappedAddress) (netip.AddrPort, error) {
	ip, ok := netip.AddrFromSlice(address.IP)
	if !ok {
		return netip.AddrPort{}, fmt.Errorf("invalid STUN mapped address %v", address.IP)
	}
	return netip.AddrPortFrom(ip.Unmap(), uint16(address.Port)), nil
}
