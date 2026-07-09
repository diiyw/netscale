package node

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zhuoh/netscale/internal/config"
	"github.com/zhuoh/netscale/internal/control"
	"github.com/zhuoh/netscale/internal/discovery"
	"github.com/zhuoh/netscale/internal/icepreflight"
	"github.com/zhuoh/netscale/internal/nat"
	"github.com/zhuoh/netscale/internal/system"
	"github.com/zhuoh/netscale/internal/wgkey"
	"github.com/zhuoh/netscale/internal/wgruntime"
)

func Run(ctx context.Context, cfg *config.Config) error {
	client, registration, err := connectControlPlane(ctx, cfg, "")
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	defer func() {
		unregisterBestEffort(client, cfg)
	}()

	if registration.AdvertisedEndpoint != "" && registration.AdvertisedEndpoint != registration.ObservedEndpoint {
		log.Printf(
			"registered with control plane, observed endpoint %s, advertised endpoint %s",
			registration.ObservedEndpoint,
			registration.AdvertisedEndpoint,
		)
	} else {
		log.Printf("registered with control plane, observed endpoint %s", registration.ObservedEndpoint)
	}

	publicKey, err := wgkey.PublicHexFromPrivateHex(cfg.Client.PrivateKey)
	if err != nil {
		return fmt.Errorf("derive public key: %w", err)
	}
	registration.Peers = icepreflight.ResolvePeerEndpoints(ctx, cfg, client, publicKey, registration.Peers)

	runner, err := wgruntime.New(cfg)
	if err != nil {
		return err
	}
	defer runner.Close()

	if err := system.ConfigureInterface(cfg.Client.Interface, cfg.Client.MTU, cfg.Client.Address, cfg.ClientRoutes()); err != nil {
		return fmt.Errorf("configure interface: %w", err)
	}

	if err := runner.ApplyPeers(registration.Peers); err != nil {
		return err
	}
	if err := runner.Up(); err != nil {
		return err
	}

	ticker := time.NewTicker(cfg.ClientRegisterInterval())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			options := registerOptions(ctx, cfg)
			registration, err := client.RegisterWithOptions(ctx, cfg, options)
			if err != nil {
				log.Printf("control plane refresh failed on %s: %v", cfg.Client.ActiveControlURL, err)
				client, registration, err = connectControlPlane(ctx, cfg, cfg.Client.ActiveControlURL)
				if err != nil {
					log.Printf("control plane reconnect failed: %v", err)
					continue
				}
				log.Printf("reconnected control plane via %s", cfg.Client.ActiveControlURL)
			}
			if err := runner.ApplyPeers(registration.Peers); err != nil {
				log.Printf("failed to apply peer update: %v", err)
				continue
			}
			log.Printf("peer lease set refreshed, %d peer(s) currently registered", len(registration.Peers))
		}
	}
}

func connectControlPlane(ctx context.Context, cfg *config.Config, preferredURL string) (*control.Client, *control.RegisterResponse, error) {
	retryEvery := 2 * time.Second
	if interval := cfg.ClientRegisterInterval(); interval > 0 && interval < retryEvery {
		retryEvery = interval
	}

	for {
		candidates, discoveryErr := controlPlaneCandidates(ctx, cfg, preferredURL)
		for _, candidate := range candidates {
			cfg.Client.ActiveControlURL = candidate
			client := control.NewClientForURL(cfg, candidate)
			registration, err := client.RegisterWithOptions(ctx, cfg, registerOptions(ctx, cfg))
			if err == nil {
				return client, registration, nil
			}
			log.Printf("control plane register failed via %s: %v", candidate, err)
		}

		if discoveryErr != nil {
			log.Printf("control plane discovery failed, retrying in %s: %v", retryEvery, discoveryErr)
		} else {
			log.Printf("control plane unavailable, retrying in %s", retryEvery)
		}

		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(retryEvery):
		}
	}
}

func registerOptions(ctx context.Context, cfg *config.Config) control.RegisterOptions {
	candidates, err := nat.GatherEndpointCandidates(ctx, cfg)
	if err != nil {
		log.Printf("STUN candidate gather degraded: %v", err)
	}
	if len(candidates) > 0 {
		log.Printf("gathered %d STUN endpoint candidate(s)", len(candidates))
	}
	return control.RegisterOptions{
		EndpointCandidates: candidates,
	}
}

func unregisterBestEffort(client *control.Client, cfg *config.Config) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := client.Unregister(ctx, cfg); err != nil {
		log.Printf("control plane unregister skipped: %v", err)
	}
}

func controlPlaneCandidates(ctx context.Context, cfg *config.Config, preferredURL string) ([]string, error) {
	candidates := orderedCandidates(preferredURL, cfg.ControlURLCandidates())
	if strings.TrimSpace(cfg.Client.ActiveControlURL) == "" && cfg.Discovery.Enabled {
		controlURL, err := discovery.Resolve(ctx, cfg)
		if err == nil {
			log.Printf("discovered control plane via mDNS: %s", controlURL)
			return prioritizeHealthyControlPlanes(ctx, cfg, orderedCandidates(controlURL, candidates)), nil
		}
		if len(candidates) > 0 {
			log.Printf("mDNS discovery failed, falling back to static control URLs: %v", err)
			return prioritizeHealthyControlPlanes(ctx, cfg, candidates), err
		}
		return nil, err
	}
	if strings.TrimSpace(preferredURL) == "" && cfg.Discovery.Enabled {
		controlURL, err := discovery.Resolve(ctx, cfg)
		if err == nil {
			log.Printf("discovered control plane via mDNS: %s", controlURL)
			return prioritizeHealthyControlPlanes(ctx, cfg, orderedCandidates(controlURL, candidates)), nil
		}
		if len(candidates) > 0 {
			log.Printf("mDNS rediscovery failed, falling back to static control URLs: %v", err)
			return prioritizeHealthyControlPlanes(ctx, cfg, candidates), err
		}
		return nil, err
	}
	return prioritizeHealthyControlPlanes(ctx, cfg, candidates), nil
}

func orderedCandidates(first string, rest []string) []string {
	var out []string
	if strings.TrimSpace(first) != "" {
		out = append(out, strings.TrimSpace(first))
	}
	for _, candidate := range rest {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || slices.Contains(out, candidate) {
			continue
		}
		out = append(out, candidate)
	}
	return out
}

func prioritizeHealthyControlPlanes(ctx context.Context, cfg *config.Config, candidates []string) []string {
	if len(candidates) < 2 {
		return candidates
	}

	type result struct {
		url     string
		healthy bool
	}

	results := make(chan result, len(candidates))
	var wg sync.WaitGroup

	for _, candidate := range candidates {
		wg.Add(1)
		go func(candidate string) {
			defer wg.Done()

			healthCtx, cancel := context.WithTimeout(ctx, cfg.ClientHealthCheckTimeout())
			defer cancel()

			client := control.NewClientForURL(cfg, candidate)
			_, err := client.Health(healthCtx, cfg)
			results <- result{
				url:     candidate,
				healthy: err == nil,
			}
		}(candidate)
	}

	wg.Wait()
	close(results)

	statusByURL := make(map[string]bool, len(candidates))
	for result := range results {
		statusByURL[result.url] = result.healthy
	}

	healthy := make([]string, 0, len(candidates))
	unhealthy := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if statusByURL[candidate] {
			healthy = append(healthy, candidate)
		} else {
			unhealthy = append(unhealthy, candidate)
		}
	}

	if len(healthy) > 0 && len(unhealthy) > 0 {
		log.Printf("control plane health prioritized %d healthy and %d unhealthy endpoint(s)", len(healthy), len(unhealthy))
	}

	return append(healthy, unhealthy...)
}
