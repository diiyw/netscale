//go:build linux

package system

import (
	"fmt"
	"os/exec"
)

func ConfigureInterface(name string, mtu int, address string, routes []string) error {
	commands := [][]string{
		{"ip", "link", "set", "dev", name, "mtu", fmt.Sprintf("%d", mtu), "up"},
		{"ip", "address", "flush", "dev", name},
		{"ip", "address", "replace", address, "dev", name},
	}
	for _, route := range routes {
		commands = append(commands, []string{"ip", "route", "replace", route, "dev", name})
	}

	for _, args := range commands {
		cmd := exec.Command(args[0], args[1:]...)
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w: %s", args[0], err, string(output))
		}
	}

	return nil
}
