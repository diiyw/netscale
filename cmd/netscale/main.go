package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/zhuoh/netscale/internal/app"
)

var defaultControlURL = "http://127.0.0.1:8787"

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatalf("netscale: %v", err)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return usageError()
	}
	switch args[0] {
	case "up":
		return upCommand(args[1:])
	case "-h", "--help", "help":
		return usageError()
	default:
		return fmt.Errorf("unknown command %q\n\n%s", args[0], usage())
	}
}

func upCommand(args []string) error {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	fs.SetOutput(os.Stdout)
	controlURL := fs.String("control-url", envOr("NETSCALE_CONTROL_URL", defaultControlURL), "Worker control plane URL")
	statePath := fs.String("state", "", "local device state path")
	nodeName := fs.String("name", "", "device name; defaults to hostname")
	reset := fs.Bool("reset", false, "discard local authorization and enroll again")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("up does not accept positional arguments")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return app.Up(ctx, app.UpOptions{
		ControlURL: *controlURL,
		StatePath:  *statePath,
		NodeName:   *nodeName,
		Reset:      *reset,
	}, os.Stdout)
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func usageError() error {
	return errors.New(usage())
}

func usage() string {
	return `netscale - one-command private mesh

Usage:
  netscale up

Options:
  -control-url URL  Worker control plane URL
  -name NAME        device name; defaults to hostname
  -reset            authorize this device again`
}
