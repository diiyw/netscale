package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zhuoh/netscale/internal/state"
)

type DeviceAuthorization struct {
	ControlURL      string
	DeviceCode      string
	UserCode        string
	VerificationURL string
	ExpiresAt       time.Time
	PollInterval    time.Duration
}

type deviceStartResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type deviceConfiguration struct {
	ControlURL   string `json:"control_url"`
	WebSocketURL string `json:"websocket_url"`
	DeviceToken  string `json:"device_token"`
	Network      struct {
		ID   string `json:"networkId"`
		Name string `json:"name"`
		CIDR string `json:"cidr"`
	} `json:"network"`
	Node struct {
		Name      string `json:"node_name"`
		PublicKey string `json:"public_key"`
		Address   string `json:"address"`
	} `json:"node"`
	STUNServers []string `json:"stun_servers"`
	Settings    struct {
		InterfaceName       string `json:"interface_name"`
		ListenPort          int    `json:"listen_port"`
		MTU                 int    `json:"mtu"`
		PersistentKeepalive int    `json:"persistent_keepalive_seconds"`
	} `json:"settings"`
}

type apiError struct {
	Error  string `json:"error"`
	Status string `json:"status"`
}

func StartDeviceAuthorization(
	ctx context.Context,
	controlURL string,
	nodeName string,
	publicKey string,
) (*DeviceAuthorization, error) {
	controlURL, err := normalizeControlURL(controlURL)
	if err != nil {
		return nil, err
	}
	body := map[string]string{"node_name": nodeName, "public_key": publicKey}
	var response deviceStartResponse
	if err := postJSON(ctx, controlURL+"/v1/device/start", body, &response); err != nil {
		return nil, fmt.Errorf("start device authorization: %w", err)
	}
	if response.DeviceCode == "" || response.UserCode == "" || response.VerificationURIComplete == "" {
		return nil, fmt.Errorf("start device authorization: incomplete response")
	}
	interval := time.Duration(response.Interval) * time.Second
	if interval < time.Second {
		interval = 2 * time.Second
	}
	return &DeviceAuthorization{
		ControlURL:      controlURL,
		DeviceCode:      response.DeviceCode,
		UserCode:        response.UserCode,
		VerificationURL: response.VerificationURIComplete,
		ExpiresAt:       time.Now().Add(time.Duration(response.ExpiresIn) * time.Second),
		PollInterval:    interval,
	}, nil
}

func WaitForDeviceAuthorization(
	ctx context.Context,
	authorization *DeviceAuthorization,
	privateKey string,
) (*state.Profile, error) {
	ticker := time.NewTicker(authorization.PollInterval)
	defer ticker.Stop()

	for {
		configuration, pending, err := pollDeviceAuthorization(ctx, authorization)
		if err == nil && !pending {
			profile := &state.Profile{
				Version:      state.Version,
				ControlURL:   configuration.ControlURL,
				WebSocketURL: configuration.WebSocketURL,
				DeviceToken:  configuration.DeviceToken,
				PrivateKey:   privateKey,
				Network: state.Network{
					ID: configuration.Network.ID, Name: configuration.Network.Name, CIDR: configuration.Network.CIDR,
				},
				Node: state.Node{
					Name: configuration.Node.Name, PublicKey: configuration.Node.PublicKey, Address: configuration.Node.Address,
				},
				STUNServers: append([]string(nil), configuration.STUNServers...),
				Runtime: state.RuntimeSettings{
					InterfaceName:       configuration.Settings.InterfaceName,
					ListenPort:          configuration.Settings.ListenPort,
					MTU:                 configuration.Settings.MTU,
					PersistentKeepalive: configuration.Settings.PersistentKeepalive,
				},
			}
			if err := profile.Validate(); err != nil {
				return nil, fmt.Errorf("validate authorized configuration: %w", err)
			}
			return profile, nil
		}
		if err != nil {
			return nil, err
		}
		if time.Now().After(authorization.ExpiresAt) {
			return nil, fmt.Errorf("device authorization expired")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func pollDeviceAuthorization(
	ctx context.Context,
	authorization *DeviceAuthorization,
) (*deviceConfiguration, bool, error) {
	payload, err := json.Marshal(map[string]string{"device_code": authorization.DeviceCode})
	if err != nil {
		return nil, false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, authorization.ControlURL+"/v1/device/token", bytes.NewReader(payload))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := defaultHTTPClient().Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("poll device authorization: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted {
		return nil, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		var apiErr apiError
		_ = json.NewDecoder(resp.Body).Decode(&apiErr)
		if apiErr.Error == "" {
			apiErr.Error = resp.Status
		}
		return nil, false, fmt.Errorf("poll device authorization: %s", apiErr.Error)
	}
	var configuration deviceConfiguration
	if err := json.NewDecoder(resp.Body).Decode(&configuration); err != nil {
		return nil, false, fmt.Errorf("decode authorized configuration: %w", err)
	}
	return &configuration, false, nil
}

func postJSON(ctx context.Context, endpoint string, input, output any) error {
	payload, err := json.Marshal(input)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := defaultHTTPClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr apiError
		_ = json.NewDecoder(resp.Body).Decode(&apiErr)
		if apiErr.Error == "" {
			apiErr.Error = resp.Status
		}
		return fmt.Errorf("%s", apiErr.Error)
	}
	return json.NewDecoder(resp.Body).Decode(output)
}

func normalizeControlURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("parse control URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("control URL must be an absolute http or https URL")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: 15 * time.Second}
}
