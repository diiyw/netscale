package control

import "strings"

type EndpointCandidate struct {
	Address string `json:"address"`
	Kind    string `json:"kind,omitempty"`
}

type PeerLease struct {
	NodeName           string              `json:"node_name"`
	Address            string              `json:"address"`
	PublicKey          string              `json:"public_key"`
	Endpoint           string              `json:"endpoint"`
	EndpointCandidates []EndpointCandidate `json:"endpoint_candidates,omitempty"`
	Online             bool                `json:"online"`
}

func (p PeerLease) PreferredEndpoint() string {
	if endpoint := strings.TrimSpace(p.Endpoint); endpoint != "" {
		return endpoint
	}
	for _, candidate := range p.EndpointCandidates {
		if endpoint := strings.TrimSpace(candidate.Address); endpoint != "" {
			return endpoint
		}
	}
	return ""
}

type RelayPacket struct {
	SourcePublicKey string
	Payload         []byte
}

type Event struct {
	Type      string
	Peer      PeerLease
	PublicKey string
	Error     string
}

type Welcome struct {
	Type         string      `json:"type"`
	Self         PeerLease   `json:"self"`
	Peers        []PeerLease `json:"peers"`
	LeaseSeconds int         `json:"lease_seconds"`
}
