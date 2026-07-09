package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/zhuoh/netscale/internal/wgkey"
)

type Mode string

const (
	ModeServer Mode = "server"
	ModeClient Mode = "client"
	ModeBoth   Mode = "both"
)

type Config struct {
	Mode      Mode            `toml:"mode"`
	Network   NetworkConfig   `toml:"network"`
	Server    ServerConfig    `toml:"server"`
	Client    ClientConfig    `toml:"client"`
	Discovery DiscoveryConfig `toml:"discovery"`
	NAT       NATConfig       `toml:"nat"`
	ICE       ICEConfig       `toml:"ice"`
}

type NetworkConfig struct {
	Name string `toml:"name"`
	Key  string `toml:"key"`
	CIDR string `toml:"cidr"`
}

type ServerConfig struct {
	Listen                    string `toml:"listen"`
	PeerTTL                   string `toml:"peer_ttl"`
	peerTTLDuration           time.Duration
	CleanupInterval           string `toml:"cleanup_interval"`
	cleanupEvery              time.Duration
	ReadHeaderTimeout         string `toml:"read_header_timeout"`
	readHeaderTimeout         time.Duration
	StateDBPath               string   `toml:"state_db_path"`
	AdminPassword             string   `toml:"admin_password"`
	TLSCertFile               string   `toml:"tls_cert_file"`
	TLSKeyFile                string   `toml:"tls_key_file"`
	ClusterPeers              []string `toml:"cluster_peers"`
	ClusterSyncInterval       string   `toml:"cluster_sync_interval"`
	clusterSyncEvery          time.Duration
	ClusterInsecureSkipVerify bool `toml:"cluster_insecure_skip_verify"`
}

type ClientConfig struct {
	NodeName                   string   `toml:"node_name"`
	ActiveControlURL           string   `toml:"active_control_url"`
	LegacyControlURL           string   `toml:"control_url"`
	ControlURLs                []string `toml:"control_urls"`
	Interface                  string   `toml:"interface"`
	Address                    string   `toml:"address"`
	Routes                     []string `toml:"routes"`
	ListenPort                 int      `toml:"listen_port"`
	PrivateKey                 string   `toml:"private_key"`
	Endpoint                   string   `toml:"endpoint"`
	InsecureSkipVerify         bool     `toml:"insecure_skip_verify"`
	PersistentKeepaliveSeconds int      `toml:"persistent_keepalive_seconds"`
	RegisterInterval           string   `toml:"register_interval"`
	registerEvery              time.Duration
	HealthCheckTimeout         string `toml:"healthcheck_timeout"`
	healthCheckEvery           time.Duration
	MTU                        int `toml:"mtu"`
}

type DiscoveryConfig struct {
	Enabled       bool   `toml:"enabled"`
	Service       string `toml:"service"`
	Domain        string `toml:"domain"`
	Instance      string `toml:"instance"`
	BrowseTimeout string `toml:"browse_timeout"`
	browseEvery   time.Duration
}

type NATConfig struct {
	STUNServers   []string `toml:"stun_servers"`
	GatherTimeout string   `toml:"gather_timeout"`
	gatherEvery   time.Duration
}

type ICEConfig struct {
	Enabled        bool   `toml:"enabled"`
	ConnectTimeout string `toml:"connect_timeout"`
	connectEvery   time.Duration
	PollInterval   string `toml:"poll_interval"`
	pollEvery      time.Duration
}

func Load(path string) (*Config, error) {
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	var cfg Config
	if err := toml.Unmarshal(payload, &cfg); err != nil {
		return nil, fmt.Errorf("decode TOML: %w", err)
	}

	if err := cfg.applyDefaults(); err != nil {
		return nil, err
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	return &cfg, nil
}

func (c *Config) applyDefaults() error {
	if strings.TrimSpace(c.Client.ActiveControlURL) == "" {
		c.Client.ActiveControlURL = strings.TrimSpace(c.Client.LegacyControlURL)
	}
	if c.Server.Listen == "" {
		c.Server.Listen = ":8080"
	}
	if c.Server.PeerTTL == "" {
		c.Server.PeerTTL = "90s"
	}
	if c.Server.CleanupInterval == "" {
		c.Server.CleanupInterval = "30s"
	}
	if c.Server.ReadHeaderTimeout == "" {
		c.Server.ReadHeaderTimeout = "5s"
	}
	if c.Server.StateDBPath == "" {
		c.Server.StateDBPath = "netscale-control.db"
	}
	if c.Server.ClusterSyncInterval == "" {
		c.Server.ClusterSyncInterval = "30s"
	}
	if c.Client.Interface == "" {
		c.Client.Interface = "netscale0"
	}
	if c.Client.PersistentKeepaliveSeconds == 0 {
		c.Client.PersistentKeepaliveSeconds = 25
	}
	if c.Client.RegisterInterval == "" {
		c.Client.RegisterInterval = "20s"
	}
	if c.Client.HealthCheckTimeout == "" {
		c.Client.HealthCheckTimeout = "2s"
	}
	if c.Client.MTU == 0 {
		c.Client.MTU = 1420
	}
	if c.Discovery.Service == "" {
		c.Discovery.Service = "_netscale._tcp"
	}
	if c.Discovery.Domain == "" {
		c.Discovery.Domain = "local."
	}
	if c.Discovery.BrowseTimeout == "" {
		c.Discovery.BrowseTimeout = "5s"
	}
	if c.NAT.GatherTimeout == "" {
		c.NAT.GatherTimeout = "3s"
	}
	if c.ICE.ConnectTimeout == "" {
		c.ICE.ConnectTimeout = "8s"
	}
	if c.ICE.PollInterval == "" {
		c.ICE.PollInterval = "500ms"
	}

	var err error
	if c.Server.peerTTLDuration, err = time.ParseDuration(c.Server.PeerTTL); err != nil {
		return fmt.Errorf("server.peer_ttl: %w", err)
	}
	if c.Server.cleanupEvery, err = time.ParseDuration(c.Server.CleanupInterval); err != nil {
		return fmt.Errorf("server.cleanup_interval: %w", err)
	}
	if c.Server.readHeaderTimeout, err = time.ParseDuration(c.Server.ReadHeaderTimeout); err != nil {
		return fmt.Errorf("server.read_header_timeout: %w", err)
	}
	if c.Server.clusterSyncEvery, err = time.ParseDuration(c.Server.ClusterSyncInterval); err != nil {
		return fmt.Errorf("server.cluster_sync_interval: %w", err)
	}
	if c.Client.registerEvery, err = time.ParseDuration(c.Client.RegisterInterval); err != nil {
		return fmt.Errorf("client.register_interval: %w", err)
	}
	if c.Client.healthCheckEvery, err = time.ParseDuration(c.Client.HealthCheckTimeout); err != nil {
		return fmt.Errorf("client.healthcheck_timeout: %w", err)
	}
	if c.Discovery.browseEvery, err = time.ParseDuration(c.Discovery.BrowseTimeout); err != nil {
		return fmt.Errorf("discovery.browse_timeout: %w", err)
	}
	if c.NAT.gatherEvery, err = time.ParseDuration(c.NAT.GatherTimeout); err != nil {
		return fmt.Errorf("nat.gather_timeout: %w", err)
	}
	if c.ICE.connectEvery, err = time.ParseDuration(c.ICE.ConnectTimeout); err != nil {
		return fmt.Errorf("ice.connect_timeout: %w", err)
	}
	if c.ICE.pollEvery, err = time.ParseDuration(c.ICE.PollInterval); err != nil {
		return fmt.Errorf("ice.poll_interval: %w", err)
	}

	return nil
}

func (c *Config) validate() error {
	switch c.Mode {
	case ModeServer, ModeClient, ModeBoth:
	default:
		return fmt.Errorf("mode must be %q, %q, or %q", ModeServer, ModeClient, ModeBoth)
	}

	if strings.TrimSpace(c.Network.Name) == "" {
		return fmt.Errorf("network.name is required")
	}
	if strings.TrimSpace(c.Network.Key) == "" {
		return fmt.Errorf("network.key is required")
	}
	if _, err := netip.ParsePrefix(c.Network.CIDR); err != nil {
		return fmt.Errorf("network.cidr: %w", err)
	}
	if err := c.validateServer(); err != nil {
		return err
	}
	if err := c.validateDiscovery(); err != nil {
		return err
	}
	if err := c.validateNAT(); err != nil {
		return err
	}
	if err := c.validateICE(); err != nil {
		return err
	}

	if c.RunsClient() {
		if strings.TrimSpace(c.Client.ActiveControlURL) == "" && c.RunsServer() {
			controlURL, err := localControlURLFromListen(c.Server.Listen, c.Server.HasTLS())
			if err != nil {
				return fmt.Errorf("derive client.active_control_url from server.listen: %w", err)
			}
			c.Client.ActiveControlURL = controlURL
		}

		if err := c.validateClient(); err != nil {
			return err
		}
	}

	return nil
}

func (c *Config) validateServer() error {
	if c.Server.HasTLS() {
		if strings.TrimSpace(c.Server.TLSCertFile) == "" || strings.TrimSpace(c.Server.TLSKeyFile) == "" {
			return fmt.Errorf("server.tls_cert_file and server.tls_key_file must be set together")
		}
	}
	for _, rawURL := range c.Server.ClusterPeers {
		peerURL, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil {
			return fmt.Errorf("server.cluster_peers: %w", err)
		}
		if peerURL.Scheme != "http" && peerURL.Scheme != "https" {
			return fmt.Errorf("server.cluster_peers must start with http:// or https://")
		}
	}
	if c.Server.clusterSyncEvery <= 0 {
		return fmt.Errorf("server.cluster_sync_interval must be > 0")
	}
	return nil
}

func (c *Config) validateClient() error {
	if strings.TrimSpace(c.Client.NodeName) == "" {
		return fmt.Errorf("client.node_name is required")
	}
	if len(c.ControlURLCandidates()) == 0 && !c.Discovery.Enabled {
		return fmt.Errorf("client.active_control_url or client.control_urls is required")
	}
	for _, rawURL := range c.ControlURLCandidates() {
		controlURL, err := url.Parse(rawURL)
		if err != nil {
			return fmt.Errorf("client.active_control_url/control_urls: %w", err)
		}
		if controlURL.Scheme != "http" && controlURL.Scheme != "https" {
			return fmt.Errorf("client.active_control_url and client.control_urls must start with http:// or https://")
		}
	}
	if c.Client.ListenPort <= 0 || c.Client.ListenPort > 65535 {
		return fmt.Errorf("client.listen_port must be between 1 and 65535")
	}
	if c.Client.PersistentKeepaliveSeconds < 0 {
		return fmt.Errorf("client.persistent_keepalive_seconds must be >= 0")
	}
	if c.Client.healthCheckEvery <= 0 {
		return fmt.Errorf("client.healthcheck_timeout must be > 0")
	}
	if c.Client.MTU < 1280 {
		return fmt.Errorf("client.mtu must be >= 1280")
	}
	if _, err := netip.ParsePrefix(c.Client.Address); err != nil {
		return fmt.Errorf("client.address: %w", err)
	}
	if !wgkey.IsPrivateKeyHex(c.Client.PrivateKey) {
		return fmt.Errorf("client.private_key must be a 32-byte hex WireGuard private key")
	}
	if err := ensureAddressInsideNetwork(c.Network.CIDR, c.Client.Address); err != nil {
		return err
	}
	for _, route := range c.ClientRoutes() {
		if _, err := netip.ParsePrefix(route); err != nil {
			return fmt.Errorf("client.routes: invalid prefix %q: %w", route, err)
		}
	}

	return nil
}

func (c *Config) validateDiscovery() error {
	if !c.Discovery.Enabled {
		return nil
	}
	if strings.TrimSpace(c.Discovery.Service) == "" {
		return fmt.Errorf("discovery.service is required when discovery is enabled")
	}
	if !strings.HasPrefix(c.Discovery.Service, "_") || !strings.HasSuffix(c.Discovery.Service, "._tcp") {
		return fmt.Errorf("discovery.service must look like _name._tcp")
	}
	if strings.TrimSpace(c.Discovery.Domain) == "" {
		return fmt.Errorf("discovery.domain is required when discovery is enabled")
	}
	return nil
}

func (c *Config) validateNAT() error {
	for _, server := range c.NAT.STUNServers {
		server = strings.TrimSpace(server)
		if server == "" {
			return fmt.Errorf("nat.stun_servers must not contain empty values")
		}
	}
	if c.NAT.gatherEvery <= 0 {
		return fmt.Errorf("nat.gather_timeout must be > 0")
	}
	return nil
}

func (c *Config) validateICE() error {
	if c.ICE.connectEvery <= 0 {
		return fmt.Errorf("ice.connect_timeout must be > 0")
	}
	if c.ICE.pollEvery <= 0 {
		return fmt.Errorf("ice.poll_interval must be > 0")
	}
	return nil
}

func localControlURLFromListen(listen string, useTLS bool) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", err
	}

	host = strings.TrimSpace(host)
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}

	scheme := "http"
	if useTLS {
		scheme = "https"
	}

	return (&url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(host, port),
	}).String(), nil
}

func (c *Config) RunsServer() bool {
	return c.Mode == ModeServer || c.Mode == ModeBoth
}

func (c *Config) RunsClient() bool {
	return c.Mode == ModeClient || c.Mode == ModeBoth
}

func ensureAddressInsideNetwork(networkCIDR, nodeAddress string) error {
	networkPrefix, _ := netip.ParsePrefix(networkCIDR)
	nodePrefix, _ := netip.ParsePrefix(nodeAddress)
	if !networkPrefix.Contains(nodePrefix.Addr()) {
		return fmt.Errorf("client.address %s is outside network.cidr %s", nodeAddress, networkCIDR)
	}
	return nil
}

func (c *Config) ServerPeerTTL() time.Duration {
	return c.Server.peerTTLDuration
}

func (c *Config) ServerCleanupInterval() time.Duration {
	return c.Server.cleanupEvery
}

func (c *Config) ServerReadHeaderTimeout() time.Duration {
	return c.Server.readHeaderTimeout
}

func (c *Config) ServerClusterSyncInterval() time.Duration {
	return c.Server.clusterSyncEvery
}

func (c *Config) ServerStateDBPath() string {
	return strings.TrimSpace(c.Server.StateDBPath)
}

func (c *Config) ServerClusterPeers() []string {
	return append([]string(nil), c.Server.ClusterPeers...)
}

func (s ServerConfig) HasTLS() bool {
	return strings.TrimSpace(s.TLSCertFile) != "" && strings.TrimSpace(s.TLSKeyFile) != ""
}

func (c *Config) ClientRegisterInterval() time.Duration {
	return c.Client.registerEvery
}

func (c *Config) ClientRoutes() []string {
	if len(c.Client.Routes) == 0 {
		return []string{c.Network.CIDR}
	}
	return append([]string(nil), c.Client.Routes...)
}

func (c *Config) DiscoveryBrowseTimeout() time.Duration {
	return c.Discovery.browseEvery
}

func (c *Config) ClientHealthCheckTimeout() time.Duration {
	if c.Client.healthCheckEvery <= 0 {
		return 2 * time.Second
	}
	return c.Client.healthCheckEvery
}

func (c *Config) NATGatherTimeout() time.Duration {
	return c.NAT.gatherEvery
}

func (c *Config) STUNServers() []string {
	return append([]string(nil), c.NAT.STUNServers...)
}

func (c *Config) ICEConnectTimeout() time.Duration {
	return c.ICE.connectEvery
}

func (c *Config) ICEPollInterval() time.Duration {
	return c.ICE.pollEvery
}

func (c *Config) ControlURLCandidates() []string {
	seen := make(map[string]struct{})
	var out []string

	appendURL := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}

	appendURL(c.Client.ActiveControlURL)
	for _, value := range c.Client.ControlURLs {
		appendURL(value)
	}

	return out
}
