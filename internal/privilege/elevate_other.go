//go:build !linux && !darwin && !windows

package privilege

import "context"

func Required() bool {
	return false
}

func Run(context.Context, string) error {
	return nil
}
