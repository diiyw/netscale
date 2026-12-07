package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/zhuoh/netscale/internal/controlserver"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx); err != nil {
		log.Fatalf("netscale-dashboard: %v", err)
	}
}

func run(ctx context.Context) error {
	config := controlserver.ConfigFromEnv()
	app, err := controlserver.New(config)
	if err != nil {
		return err
	}
	defer app.Close()

	server := &http.Server{
		Addr: config.Address, Handler: app,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	maintenance, stop := context.WithCancel(ctx)
	defer stop()
	go app.Maintain(maintenance)

	listenErr := make(chan error, 1)
	go func() {
		log.Printf("netscale-dashboard listening on http://%s", config.Address)
		listenErr <- server.ListenAndServe()
	}()
	select {
	case err := <-listenErr:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := server.Shutdown(shutdown)
		if err != nil {
			err = errors.Join(err, server.Close())
		}
		return errors.Join(err, app.Close())
	}
}
