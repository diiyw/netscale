package control

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/zhuoh/netscale/internal/config"
	"github.com/zhuoh/netscale/internal/wgkey"
)

type Client struct {
	baseURL    string
	httpClient *http.Client
}

type RegisterOptions struct {
	Endpoint           string
	EndpointCandidates []EndpointCandidate
}

type ICEExchangeOptions struct {
	PeerPublicKey string
	Ufrag         string
	Pwd           string
	Candidates    []string
}

func NewClient(cfg *config.Config) *Client {
	return NewClientForURL(cfg, cfg.Client.ActiveControlURL)
}

func NewClientForURL(cfg *config.Config, rawURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(rawURL, "/"),
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					InsecureSkipVerify: cfg.Client.InsecureSkipVerify,
				},
			},
		},
	}
}

func (c *Client) Register(ctx context.Context, cfg *config.Config) (*RegisterResponse, error) {
	return c.RegisterWithOptions(ctx, cfg, RegisterOptions{})
}

func (c *Client) RegisterWithOptions(ctx context.Context, cfg *config.Config, options RegisterOptions) (*RegisterResponse, error) {
	publicKey, err := publicKeyFromConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("derive public key: %w", err)
	}

	endpoint := cfg.Client.Endpoint
	if strings.TrimSpace(options.Endpoint) != "" {
		endpoint = strings.TrimSpace(options.Endpoint)
	}
	candidates, err := NormalizeEndpointCandidates(options.EndpointCandidates)
	if err != nil {
		return nil, err
	}

	reqBody := RegisterRequest{
		NetworkName:                cfg.Network.Name,
		NetworkCIDR:                cfg.Network.CIDR,
		NodeName:                   cfg.Client.NodeName,
		Address:                    cfg.Client.Address,
		PublicKey:                  publicKey,
		ListenPort:                 cfg.Client.ListenPort,
		Endpoint:                   endpoint,
		EndpointCandidates:         candidates,
		PersistentKeepaliveSeconds: cfg.Client.PersistentKeepaliveSeconds,
	}
	reqBody.Timestamp = time.Now().Unix()
	reqBody.Signature = signRegisterRequest(reqBody, cfg.Network.Key)

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+registerPath, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&failure)
		if failure.Error == "" {
			failure.Error = resp.Status
		}
		return nil, fmt.Errorf("register with control server: %s", failure.Error)
	}

	var out RegisterResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode control response: %w", err)
	}

	return &out, nil
}

func (c *Client) Unregister(ctx context.Context, cfg *config.Config) error {
	publicKey, err := publicKeyFromConfig(cfg)
	if err != nil {
		return fmt.Errorf("derive public key: %w", err)
	}

	reqBody := UnregisterRequest{
		NetworkName: cfg.Network.Name,
		NetworkCIDR: cfg.Network.CIDR,
		PublicKey:   publicKey,
	}
	reqBody.Timestamp = time.Now().Unix()
	reqBody.Signature = signUnregisterRequest(reqBody, cfg.Network.Key)

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+unregisterPath, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&failure)
		if failure.Error == "" {
			failure.Error = resp.Status
		}
		return fmt.Errorf("unregister from control server: %s", failure.Error)
	}

	return nil
}

func (c *Client) ExchangeICEOffer(ctx context.Context, cfg *config.Config, options ICEExchangeOptions) (*ICEExchangeResponse, error) {
	publicKey, err := publicKeyFromConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("derive public key: %w", err)
	}

	reqBody := ICEExchangeRequest{
		NetworkName:   cfg.Network.Name,
		NetworkCIDR:   cfg.Network.CIDR,
		PublicKey:     publicKey,
		PeerPublicKey: strings.TrimSpace(options.PeerPublicKey),
		Ufrag:         strings.TrimSpace(options.Ufrag),
		Pwd:           strings.TrimSpace(options.Pwd),
		Candidates:    append([]string(nil), options.Candidates...),
	}
	reqBody.Timestamp = time.Now().Unix()
	reqBody.Signature = signICEExchangeRequest(reqBody, cfg.Network.Key)

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+iceExchangePath, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		var failure struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&failure)
		if failure.Error == "" {
			failure.Error = resp.Status
		}
		return nil, fmt.Errorf("exchange ICE offer with control server: %s", failure.Error)
	}

	var out ICEExchangeResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode ICE exchange response: %w", err)
	}

	return &out, nil
}

func (c *Client) Health(ctx context.Context, cfg *config.Config) (*HealthResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+healthPath, nil)
	if err != nil {
		return nil, err
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("health check failed: %s", resp.Status)
	}

	var out HealthResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode health response: %w", err)
	}

	expectedNetworkID := NetworkID(cfg.Network)
	if out.Status != "ok" {
		return nil, fmt.Errorf("health check status %q", out.Status)
	}
	if out.NetworkID != expectedNetworkID {
		return nil, fmt.Errorf("health check network mismatch")
	}
	if out.NetworkName != cfg.Network.Name || out.NetworkCIDR != cfg.Network.CIDR {
		return nil, fmt.Errorf("health check network identity mismatch")
	}

	return &out, nil
}

func publicKeyFromConfig(cfg *config.Config) (string, error) {
	return wgkey.PublicHexFromPrivateHex(cfg.Client.PrivateKey)
}
