package discovery

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/grandcat/zeroconf"

	"github.com/zhuoh/netscale/internal/config"
)

const txtVersion = "1"

type advertiser interface {
	Shutdown()
}

func Start(ctx context.Context, cfg *config.Config) (func(), error) {
	instance, err := instanceName(cfg)
	if err != nil {
		return nil, err
	}
	port, err := listenPort(cfg.Server.Listen)
	if err != nil {
		return nil, err
	}

	server, err := zeroconf.Register(
		instance,
		cfg.Discovery.Service,
		cfg.Discovery.Domain,
		port,
		txtRecords(cfg, instance, port),
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("start mDNS advertisement: %w", err)
	}

	go func() {
		<-ctx.Done()
		server.Shutdown()
	}()

	return server.Shutdown, nil
}

func Resolve(ctx context.Context, cfg *config.Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.DiscoveryBrowseTimeout())
	defer cancel()

	resolver, err := zeroconf.NewResolver()
	if err != nil {
		return "", fmt.Errorf("create mDNS resolver: %w", err)
	}

	entries := make(chan *zeroconf.ServiceEntry)
	results := make(chan string, 1)
	errs := make(chan error, 1)

	go func() {
		for entry := range entries {
			url, ok := controlURLFromEntry(cfg, entry)
			if ok {
				select {
				case results <- url:
				default:
				}
				return
			}
		}
	}()

	go func() {
		if err := resolver.Browse(ctx, cfg.Discovery.Service, cfg.Discovery.Domain, entries); err != nil {
			errs <- err
		}
	}()

	select {
	case url := <-results:
		return url, nil
	case err := <-errs:
		return "", fmt.Errorf("browse mDNS services: %w", err)
	case <-ctx.Done():
		return "", fmt.Errorf("discover control plane via mDNS: %w", ctx.Err())
	}
}

func instanceName(cfg *config.Config) (string, error) {
	if strings.TrimSpace(cfg.Discovery.Instance) != "" {
		return cfg.Discovery.Instance, nil
	}
	hostname, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("lookup hostname: %w", err)
	}
	hostname = strings.ReplaceAll(hostname, ".", "-")
	networkName := strings.ReplaceAll(cfg.Network.Name, " ", "-")
	return fmt.Sprintf("netscale-%s-%s", networkName, hostname), nil
}

func listenPort(listen string) (int, error) {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return 0, fmt.Errorf("parse server.listen: %w", err)
	}
	value, err := strconv.Atoi(port)
	if err != nil {
		return 0, fmt.Errorf("parse server.listen port: %w", err)
	}
	return value, nil
}

func txtRecords(cfg *config.Config, instance string, port int) []string {
	scheme := "http"
	if cfg.Server.HasTLS() {
		scheme = "https"
	}
	auth := signature(cfg, instance, scheme, port)
	records := []string{
		"v=" + txtVersion,
		"network=" + cfg.Network.Name,
		"cidr=" + cfg.Network.CIDR,
		"scheme=" + scheme,
		"auth=" + auth,
	}
	sort.Strings(records)
	return records
}

func signature(cfg *config.Config, instance, scheme string, port int) string {
	mac := hmac.New(sha256.New, []byte(cfg.Network.Key))
	fields := []string{
		cfg.Network.Name,
		cfg.Network.CIDR,
		instance,
		scheme,
		strconv.Itoa(port),
	}
	for _, field := range fields {
		mac.Write([]byte(field))
		mac.Write([]byte{0})
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func controlURLFromEntry(cfg *config.Config, entry *zeroconf.ServiceEntry) (string, bool) {
	fields := parseTXT(entry.Text)
	if fields["v"] != txtVersion {
		return "", false
	}
	if fields["network"] != cfg.Network.Name || fields["cidr"] != cfg.Network.CIDR {
		return "", false
	}
	scheme := fields["scheme"]
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	expected := signature(cfg, entry.Instance, scheme, entry.Port)
	if !hmac.Equal([]byte(fields["auth"]), []byte(expected)) {
		return "", false
	}

	addr, ok := preferredAddr(entry)
	if !ok {
		return "", false
	}

	return (&url.URL{
		Scheme: scheme,
		Host:   net.JoinHostPort(addr, strconv.Itoa(entry.Port)),
	}).String(), true
}

func parseTXT(records []string) map[string]string {
	out := make(map[string]string, len(records))
	for _, record := range records {
		key, value, ok := strings.Cut(record, "=")
		if ok {
			out[key] = value
		}
	}
	return out
}

func preferredAddr(entry *zeroconf.ServiceEntry) (string, bool) {
	for _, addr := range entry.AddrIPv4 {
		if ip, ok := netip.AddrFromSlice(addr); ok && !ip.Unmap().IsLoopback() {
			ip = ip.Unmap()
			return ip.String(), true
		}
	}
	for _, addr := range entry.AddrIPv4 {
		if ip, ok := netip.AddrFromSlice(addr); ok {
			ip = ip.Unmap()
			return ip.String(), true
		}
	}
	for _, addr := range entry.AddrIPv6 {
		if ip, ok := netip.AddrFromSlice(addr); ok {
			return ip.String(), true
		}
	}
	return "", false
}
