package discovery

import (
	"net"
	"testing"

	"github.com/grandcat/zeroconf"

	"github.com/zhuoh/netscale/internal/config"
)

func TestControlURLFromEntry(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "shared-secret",
			CIDR: "10.88.0.0/24",
		},
	}

	entry := &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{
			Instance: "netscale-demo-host",
			Service:  "_netscale._tcp",
			Domain:   "local.",
		},
		Port:     8080,
		AddrIPv4: []net.IP{net.ParseIP("192.168.1.20")},
	}
	entry.Text = txtRecords(withDiscoveryDefaults(cfg), entry.Instance, entry.Port)

	controlURL, ok := controlURLFromEntry(cfg, entry)
	if !ok {
		t.Fatalf("expected entry to verify")
	}
	if controlURL != "http://192.168.1.20:8080" {
		t.Fatalf("unexpected control url %q", controlURL)
	}
}

func TestControlURLFromEntryRejectsWrongKey(t *testing.T) {
	cfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "shared-secret",
			CIDR: "10.88.0.0/24",
		},
	}
	wrongCfg := &config.Config{
		Network: config.NetworkConfig{
			Name: "demo",
			Key:  "other-secret",
			CIDR: "10.88.0.0/24",
		},
	}

	entry := &zeroconf.ServiceEntry{
		ServiceRecord: zeroconf.ServiceRecord{
			Instance: "netscale-demo-host",
			Service:  "_netscale._tcp",
			Domain:   "local.",
		},
		Port:     8080,
		AddrIPv4: []net.IP{net.ParseIP("192.168.1.20")},
	}
	entry.Text = txtRecords(withDiscoveryDefaults(cfg), entry.Instance, entry.Port)

	if _, ok := controlURLFromEntry(wrongCfg, entry); ok {
		t.Fatalf("expected mismatched key to be rejected")
	}
}

func withDiscoveryDefaults(cfg *config.Config) *config.Config {
	clone := *cfg
	clone.Discovery = config.DiscoveryConfig{
		Enabled: true,
		Service: "_netscale._tcp",
		Domain:  "local.",
	}
	return &clone
}
