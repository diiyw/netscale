package control

import (
	"fmt"
	"net/netip"
	"strings"
)

const (
	EndpointCandidateKindExplicit = "explicit"
	EndpointCandidateKindObserved = "observed"
)

func NormalizeEndpointCandidates(candidates []EndpointCandidate) ([]EndpointCandidate, error) {
	seen := make(map[string]struct{}, len(candidates))
	out := make([]EndpointCandidate, 0, len(candidates))

	for _, candidate := range candidates {
		candidate.Address = strings.TrimSpace(candidate.Address)
		candidate.Kind = strings.TrimSpace(candidate.Kind)
		if candidate.Address == "" {
			continue
		}
		if _, err := netip.ParseAddrPort(candidate.Address); err != nil {
			return nil, fmt.Errorf("invalid endpoint candidate %q: %w", candidate.Address, err)
		}
		if _, ok := seen[candidate.Address]; ok {
			continue
		}
		seen[candidate.Address] = struct{}{}
		out = append(out, candidate)
	}

	return out, nil
}
