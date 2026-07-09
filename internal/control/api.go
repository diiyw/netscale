package control

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/zhuoh/netscale/internal/config"
	"github.com/zhuoh/netscale/internal/wgkey"
)

const (
	registerPath    = "/v1/register"
	unregisterPath  = "/v1/unregister"
	iceExchangePath = "/v1/ice/exchange"
	healthPath      = "/v1/health"
	nodesPath       = "/v1/nodes"
	adminNodesPath  = "/admin/nodes"
)

type RegisterRequest struct {
	NetworkName                string              `json:"network_name"`
	NetworkCIDR                string              `json:"network_cidr"`
	NodeName                   string              `json:"node_name"`
	Address                    string              `json:"address"`
	PublicKey                  string              `json:"public_key"`
	ListenPort                 int                 `json:"listen_port"`
	Endpoint                   string              `json:"endpoint,omitempty"`
	EndpointCandidates         []EndpointCandidate `json:"endpoint_candidates,omitempty"`
	PersistentKeepaliveSeconds int                 `json:"persistent_keepalive_seconds"`
	SignedRequest
}

type RegisterResponse struct {
	NetworkID            string              `json:"network_id"`
	ObservedEndpoint     string              `json:"observed_endpoint"`
	AdvertisedEndpoint   string              `json:"advertised_endpoint,omitempty"`
	AdvertisedCandidates []EndpointCandidate `json:"advertised_candidates,omitempty"`
	Peers                []PeerLease         `json:"peers"`
	ExpiresAt            time.Time           `json:"expires_at"`
}

type UnregisterRequest struct {
	NetworkName string `json:"network_name"`
	NetworkCIDR string `json:"network_cidr"`
	PublicKey   string `json:"public_key"`
	SignedRequest
}

type ICEExchangeRequest struct {
	NetworkName   string   `json:"network_name"`
	NetworkCIDR   string   `json:"network_cidr"`
	PublicKey     string   `json:"public_key"`
	PeerPublicKey string   `json:"peer_public_key"`
	Ufrag         string   `json:"ufrag"`
	Pwd           string   `json:"pwd"`
	Candidates    []string `json:"candidates"`
	SignedRequest
}

type ICEExchangeResponse struct {
	RemotePublicKey  string    `json:"remote_public_key,omitempty"`
	RemoteUfrag      string    `json:"remote_ufrag,omitempty"`
	RemotePwd        string    `json:"remote_pwd,omitempty"`
	RemoteCandidates []string  `json:"remote_candidates,omitempty"`
	ExpiresAt        time.Time `json:"expires_at,omitempty"`
}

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
	LastSeenAt         time.Time           `json:"last_seen_at"`
}

type Registration struct {
	NetworkID string
	Node      PeerLease
	OnlineAt  time.Time
	ExpiresAt time.Time
}

type ICEOffer struct {
	PublicKey     string
	PeerPublicKey string
	Ufrag         string
	Pwd           string
	Candidates    []string
	ExpiresAt     time.Time
}

type HealthResponse struct {
	Status      string    `json:"status"`
	NetworkID   string    `json:"network_id"`
	NetworkName string    `json:"network_name"`
	NetworkCIDR string    `json:"network_cidr"`
	ServerTime  time.Time `json:"server_time"`
}

type NodesResponse struct {
	NetworkID   string     `json:"network_id"`
	NetworkName string     `json:"network_name"`
	NetworkCIDR string     `json:"network_cidr"`
	GeneratedAt time.Time  `json:"generated_at"`
	Nodes       []NodeView `json:"nodes"`
}

type NodeView struct {
	NodeName  string     `json:"node_name"`
	Address   string     `json:"address"`
	PublicKey string     `json:"public_key"`
	Status    string     `json:"status"`
	OnlineAt  *time.Time `json:"online_at,omitempty"`
	OfflineAt *time.Time `json:"offline_at,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

func NetworkID(cfg config.NetworkConfig) string {
	sum := sha256.Sum256([]byte(cfg.Name + "\x00" + cfg.Key))
	return hex.EncodeToString(sum[:16])
}

func NetworkPSKHex(networkKey string) string {
	sum := sha256.Sum256([]byte(networkKey))
	return hex.EncodeToString(sum[:])
}

func ValidateRegisterRequest(req RegisterRequest) error {
	if req.NetworkName == "" || req.NetworkCIDR == "" {
		return fmt.Errorf("network_name and network_cidr are required")
	}
	if req.NodeName == "" {
		return fmt.Errorf("node_name is required")
	}
	if _, err := netip.ParsePrefix(req.NetworkCIDR); err != nil {
		return fmt.Errorf("invalid network_cidr: %w", err)
	}
	address, err := netip.ParsePrefix(req.Address)
	if err != nil {
		return fmt.Errorf("invalid address: %w", err)
	}
	networkPrefix, _ := netip.ParsePrefix(req.NetworkCIDR)
	if !networkPrefix.Contains(address.Addr()) {
		return fmt.Errorf("address %s is outside network %s", req.Address, req.NetworkCIDR)
	}
	if !wgkey.IsPublicKeyHex(req.PublicKey) {
		return fmt.Errorf("public_key must be a 32-byte hex WireGuard public key")
	}
	if req.ListenPort <= 0 || req.ListenPort > 65535 {
		return fmt.Errorf("listen_port must be between 1 and 65535")
	}
	if req.PersistentKeepaliveSeconds < 0 {
		return fmt.Errorf("persistent_keepalive_seconds must be >= 0")
	}
	if req.Endpoint != "" {
		if _, err := netip.ParseAddrPort(req.Endpoint); err != nil {
			return fmt.Errorf("invalid endpoint: %w", err)
		}
	}
	if _, err := NormalizeEndpointCandidates(req.EndpointCandidates); err != nil {
		return err
	}
	if !validHexMAC(req.Signature) {
		return fmt.Errorf("signature must be a 32-byte hex HMAC")
	}

	return nil
}

func ValidateUnregisterRequest(req UnregisterRequest) error {
	if req.NetworkName == "" || req.NetworkCIDR == "" {
		return fmt.Errorf("network_name and network_cidr are required")
	}
	if !wgkey.IsPublicKeyHex(req.PublicKey) {
		return fmt.Errorf("public_key must be a 32-byte hex WireGuard public key")
	}
	if _, err := netip.ParsePrefix(req.NetworkCIDR); err != nil {
		return fmt.Errorf("invalid network_cidr: %w", err)
	}
	if !validHexMAC(req.Signature) {
		return fmt.Errorf("signature must be a 32-byte hex HMAC")
	}
	return nil
}

func ValidateICEExchangeRequest(req ICEExchangeRequest) error {
	if req.NetworkName == "" || req.NetworkCIDR == "" {
		return fmt.Errorf("network_name and network_cidr are required")
	}
	if !wgkey.IsPublicKeyHex(req.PublicKey) {
		return fmt.Errorf("public_key must be a 32-byte hex WireGuard public key")
	}
	if !wgkey.IsPublicKeyHex(req.PeerPublicKey) {
		return fmt.Errorf("peer_public_key must be a 32-byte hex WireGuard public key")
	}
	if req.PublicKey == req.PeerPublicKey {
		return fmt.Errorf("peer_public_key must be different from public_key")
	}
	if _, err := netip.ParsePrefix(req.NetworkCIDR); err != nil {
		return fmt.Errorf("invalid network_cidr: %w", err)
	}
	if strings.TrimSpace(req.Ufrag) == "" {
		return fmt.Errorf("ufrag is required")
	}
	if strings.TrimSpace(req.Pwd) == "" {
		return fmt.Errorf("pwd is required")
	}
	for _, candidate := range req.Candidates {
		if strings.TrimSpace(candidate) == "" {
			return fmt.Errorf("candidates must not contain empty values")
		}
	}
	if !validHexMAC(req.Signature) {
		return fmt.Errorf("signature must be a 32-byte hex HMAC")
	}
	return nil
}

func (p PeerLease) PreferredEndpoint() string {
	if value := strings.TrimSpace(p.Endpoint); value != "" {
		return value
	}
	for _, candidate := range p.EndpointCandidates {
		if value := strings.TrimSpace(candidate.Address); value != "" {
			return value
		}
	}
	return ""
}
