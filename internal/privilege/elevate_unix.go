//go:build linux || darwin

package privilege

import (
	"context"
	"fmt"
	"os"
	"os/exec"
)

func Required() bool {
	return os.Geteuid() != 0
}

func Run(ctx context.Context, statePath string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	cmd := exec.CommandContext(ctx, "sudo", executable, "up", "-state", statePath)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run with elevated privileges: %w", err)
	}
	return nil
}
