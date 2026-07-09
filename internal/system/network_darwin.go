//go:build darwin

package system

import (
	"fmt"
	"net/netip"
	"os/exec"
	"strconv"
)

func ConfigureInterface(name string, mtu int, address string, routes []string) error {
	ifaceAddr, err := parseInterfaceAddress(address)
	if err != nil {
		return err
	}

	commands := [][]string{
		{"ifconfig", name, "mtu", strconv.Itoa(mtu), "up"},
	}

	if ifaceAddr.ip.Is4() {
		commands = append(commands, []string{
			"ifconfig",
			name,
			"inet",
			ifaceAddr.ip.String(),
			ifaceAddr.ip.String(),
			"netmask",
			ipv4MaskString(ifaceAddr.prefixLen),
			"up",
		})
	} else {
		commands = append(commands, []string{
			"ifconfig",
			name,
			"inet6",
			ifaceAddr.ip.String(),
			"prefixlen",
			strconv.Itoa(ifaceAddr.prefixLen),
			"up",
		})
	}

	for _, route := range routes {
		deleteArgs := []string{"route", "-q", "-n", "delete", routeType(route), route, "-interface", name}
		addArgs := []string{"route", "-q", "-n", "add", routeType(route), route, "-interface", name}
		commands = append(commands, deleteArgs, addArgs)
	}

	for i, args := range commands {
		cmd := exec.Command(args[0], args[1:]...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			// Route deletes are best-effort because the route may not exist yet.
			if args[0] == "route" && len(args) >= 4 && args[3] == "delete" {
				continue
			}
			return fmt.Errorf("%s: %w: %s", args[0], err, string(output))
		}
		if i == 0 {
			continue
		}
	}

	return nil
}

func ipv4MaskString(prefixLen int) string {
	var mask uint32
	if prefixLen > 0 {
		mask = ^uint32(0) << (32 - prefixLen)
	}
	return fmt.Sprintf(
		"%d.%d.%d.%d",
		byte(mask>>24),
		byte(mask>>16),
		byte(mask>>8),
		byte(mask),
	)
}

func routeType(route string) string {
	prefix, err := netip.ParsePrefix(route)
	if err != nil {
		return "-net"
	}
	if prefix.Addr().Is4() {
		return "-inet"
	}
	return "-inet6"
}
