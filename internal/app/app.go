package app

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/zhuoh/netscale/internal/config"
	"github.com/zhuoh/netscale/internal/control"
	"github.com/zhuoh/netscale/internal/node"
)

func Run(ctx context.Context, configPath string, stdout io.Writer) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	switch {
	case cfg.RunsServer() && cfg.RunsClient():
		fmt.Fprintf(stdout, "netscale server listening on %s\n", cfg.Server.Listen)
		fmt.Fprintf(stdout, "netscale client joining %s via %s\n", cfg.Network.Name, cfg.Client.ActiveControlURL)
		return runBoth(ctx, cfg)
	case cfg.RunsServer():
		fmt.Fprintf(stdout, "netscale server listening on %s\n", cfg.Server.Listen)
		return control.RunServer(ctx, cfg)
	case cfg.RunsClient():
		fmt.Fprintf(stdout, "netscale client joining %s via %s\n", cfg.Network.Name, cfg.Client.ActiveControlURL)
		return node.Run(ctx, cfg)
	default:
		return fmt.Errorf("unsupported mode %q", cfg.Mode)
	}
}

func runBoth(ctx context.Context, cfg *config.Config) error {
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, 2)
	done := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		if err := control.RunServer(childCtx, cfg); err != nil {
			errCh <- fmt.Errorf("server: %w", err)
			cancel()
		}
	}()

	go func() {
		defer wg.Done()
		if err := node.Run(childCtx, cfg); err != nil {
			errCh <- fmt.Errorf("client: %w", err)
			cancel()
		}
	}()

	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case err := <-errCh:
		<-done
		return err
	case <-done:
		return nil
	}
}
