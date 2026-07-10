package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/zhuoh/netscale/internal/browser"
	"github.com/zhuoh/netscale/internal/control"
	"github.com/zhuoh/netscale/internal/node"
	"github.com/zhuoh/netscale/internal/privilege"
	"github.com/zhuoh/netscale/internal/state"
	"github.com/zhuoh/netscale/internal/wgkey"
)

type UpOptions struct {
	ControlURL string
	StatePath  string
	NodeName   string
	Reset      bool
}

func Up(ctx context.Context, options UpOptions, stdout io.Writer) error {
	statePath := strings.TrimSpace(options.StatePath)
	if statePath == "" {
		var err error
		statePath, err = state.DefaultPath()
		if err != nil {
			return err
		}
	}
	if options.Reset {
		if err := state.Remove(statePath); err != nil {
			return fmt.Errorf("remove local state: %w", err)
		}
	}

	profile, err := state.Load(statePath)
	if errors.Is(err, os.ErrNotExist) {
		profile, err = authorize(ctx, options, stdout)
		if err != nil {
			return err
		}
		if err := state.Save(statePath, profile); err != nil {
			return fmt.Errorf("save device state: %w", err)
		}
		fmt.Fprintf(stdout, "Device authorized for %s as %s\n", profile.Network.Name, profile.Node.Address)
	} else if err != nil {
		return fmt.Errorf("load device state: %w", err)
	}

	if privilege.Required() {
		fmt.Fprintln(stdout, "Administrator access is required to create the network interface.")
		return privilege.Run(ctx, statePath)
	}
	fmt.Fprintf(stdout, "Connecting %s to %s\n", profile.Node.Name, profile.Network.Name)
	return node.Run(ctx, profile)
}

func authorize(ctx context.Context, options UpOptions, stdout io.Writer) (*state.Profile, error) {
	controlURL := strings.TrimRight(strings.TrimSpace(options.ControlURL), "/")
	if controlURL == "" {
		return nil, errors.New("control URL is not configured; set NETSCALE_CONTROL_URL or rebuild with a default URL")
	}
	nodeName := strings.TrimSpace(options.NodeName)
	if nodeName == "" {
		hostname, err := os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("resolve node name: %w", err)
		}
		nodeName = hostname
	}
	privateKey, err := wgkey.GeneratePrivateKeyHex()
	if err != nil {
		return nil, fmt.Errorf("generate WireGuard key: %w", err)
	}
	publicKey, err := wgkey.PublicHexFromPrivateHex(privateKey)
	if err != nil {
		return nil, fmt.Errorf("derive WireGuard public key: %w", err)
	}

	authorization, err := control.StartDeviceAuthorization(ctx, controlURL, nodeName, publicKey)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(stdout, "Authorize this device in your browser: %s\n", authorization.VerificationURL)
	fmt.Fprintf(stdout, "Device code: %s\n", authorization.UserCode)
	if err := browser.Open(authorization.VerificationURL); err != nil {
		fmt.Fprintf(stdout, "Could not open a browser automatically: %v\n", err)
	}
	profile, err := control.WaitForDeviceAuthorization(ctx, authorization, privateKey)
	if err != nil {
		return nil, err
	}
	return profile, nil
}
