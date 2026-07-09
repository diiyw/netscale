//go:build windows

package system

import (
	"fmt"
	"os/exec"
	"strings"
)

func ConfigureInterface(name string, mtu int, address string, routes []string) error {
	ifaceAddr, err := parseInterfaceAddress(address)
	if err != nil {
		return err
	}

	family := "IPv6"
	nextHop := "::"
	if ifaceAddr.ip.Is4() {
		family = "IPv4"
		nextHop = "0.0.0.0"
	}

	var script strings.Builder
	script.WriteString(`$ErrorActionPreference = 'Stop';`)
	script.WriteString(fmt.Sprintf(
		`if (-not (Get-NetIPInterface -InterfaceAlias '%s' -AddressFamily %s -ErrorAction SilentlyContinue)) { throw 'interface not found: %s' };`,
		escapePowerShell(name), family, escapePowerShell(name),
	))
	script.WriteString(fmt.Sprintf(
		`Set-NetIPInterface -InterfaceAlias '%s' -AddressFamily %s -NlMtuBytes %d;`,
		escapePowerShell(name), family, mtu,
	))
	script.WriteString(fmt.Sprintf(
		`Get-NetIPAddress -InterfaceAlias '%s' -AddressFamily %s -ErrorAction SilentlyContinue | Remove-NetIPAddress -Confirm:$false -ErrorAction SilentlyContinue;`,
		escapePowerShell(name), family,
	))
	script.WriteString(fmt.Sprintf(
		`New-NetIPAddress -InterfaceAlias '%s' -IPAddress '%s' -PrefixLength %d -AddressFamily %s;`,
		escapePowerShell(name), ifaceAddr.ip.String(), ifaceAddr.prefixLen, family,
	))

	for _, route := range routes {
		routeFamilyName, err := routeFamily(route)
		if err != nil {
			return err
		}
		nextHopValue := nextHop
		if routeFamilyName == "IPv6" {
			nextHopValue = "::"
		}
		script.WriteString(fmt.Sprintf(
			`Get-NetRoute -InterfaceAlias '%s' -AddressFamily %s -DestinationPrefix '%s' -ErrorAction SilentlyContinue | Remove-NetRoute -Confirm:$false -ErrorAction SilentlyContinue;`,
			escapePowerShell(name), routeFamilyName, route,
		))
		script.WriteString(fmt.Sprintf(
			`New-NetRoute -InterfaceAlias '%s' -AddressFamily %s -DestinationPrefix '%s' -NextHop '%s';`,
			escapePowerShell(name), routeFamilyName, route, nextHopValue,
		))
	}

	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script.String())
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("powershell: %w: %s", err, string(output))
	}

	return nil
}

func escapePowerShell(value string) string {
	return strings.ReplaceAll(value, `'`, `''`)
}
