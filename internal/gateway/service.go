package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

// ServiceConfig configures the gateway service that `factory gateway` runs.
type ServiceConfig struct {
	// Listen is the address for sandbox traffic, such as ":8080".
	Listen string
	// AdminListen is the address for the admin API. It must differ from
	// Listen.
	AdminListen string
	Gateway     Config
	Admin       AdminConfig
}

// Serve runs the gateway on its two listeners until ctx ends, then shuts both
// down.
func Serve(ctx context.Context, cfg ServiceConfig) error {
	if cfg.Listen == "" || cfg.AdminListen == "" || cfg.Listen == cfg.AdminListen {
		return errors.New("gateway needs two different listen addresses, for sandbox traffic and for the admin API")
	}
	gw, err := New(cfg.Gateway)
	if err != nil {
		return err
	}
	adminHandler, err := gw.AdminHandler(cfg.Admin)
	if err != nil {
		return err
	}
	sandboxServer := gw.Server()
	sandboxServer.Addr = cfg.Listen
	adminServer := &http.Server{
		Addr:              cfg.AdminListen,
		Handler:           adminHandler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	errs := make(chan error, 2)
	for _, server := range []*http.Server{sandboxServer, adminServer} {
		go func() {
			if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errs <- fmt.Errorf("gateway listener %s: %w", server.Addr, err)
			}
		}()
	}
	gw.log.Printf("model gateway: serving sandbox traffic on %s and the admin API on %s for providers %v", cfg.Listen, cfg.AdminListen, gw.providerList())
	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errs:
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = sandboxServer.Shutdown(shutdownCtx)
	_ = adminServer.Shutdown(shutdownCtx)
	return runErr
}
