//go:build !linux && !darwin && !windows

package system

import "fmt"

func ConfigureInterface(name string, mtu int, address string, routes []string) error {
	return fmt.Errorf("interface configuration is currently implemented for Linux, macOS, and Windows")
}
