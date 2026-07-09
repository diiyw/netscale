package system

import (
	"fmt"
	"net/netip"
)

type interfaceAddress struct {
	ip        netip.Addr
	prefixLen int
}

func parseInterfaceAddress(value string) (interfaceAddress, error) {
	prefix, err := netip.ParsePrefix(value)
	if err != nil {
		return interfaceAddress{}, fmt.Errorf("parse interface address %q: %w", value, err)
	}
	return interfaceAddress{
		ip:        prefix.Addr(),
		prefixLen: prefix.Bits(),
	}, nil
}

func routeFamily(route string) (string, error) {
	prefix, err := netip.ParsePrefix(route)
	if err != nil {
		return "", fmt.Errorf("parse route %q: %w", route, err)
	}
	if prefix.Addr().Is4() {
		return "IPv4", nil
	}
	return "IPv6", nil
}
