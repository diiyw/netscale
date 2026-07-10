package system

import "testing"

func TestParseInterfaceAddress(t *testing.T) {
	address, err := parseInterfaceAddress("10.50.0.2/32")
	if err != nil {
		t.Fatalf("parseInterfaceAddress() error = %v", err)
	}
	if address.ip.String() != "10.50.0.2" || address.prefixLen != 32 {
		t.Fatalf("unexpected interface address: %+v", address)
	}
}

func TestRouteFamily(t *testing.T) {
	if got, err := routeFamily("10.50.0.0/24"); err != nil || got != "IPv4" {
		t.Fatalf("routeFamily(IPv4) = %q, %v", got, err)
	}
	if got, err := routeFamily("fd00::/64"); err != nil || got != "IPv6" {
		t.Fatalf("routeFamily(IPv6) = %q, %v", got, err)
	}
}
