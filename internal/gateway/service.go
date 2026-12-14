package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"
)

// ServiceConfig configures the gateway service that `factory gateway` runs.
type ServiceConfig struct {
	// Listen is the address for sandbox traffic, such as ":8080".
	Listen string
	// AdminListen is the address for the admin API: one IP address and a
	// port, such as "10.20.0.5:9090" on a network the worker shares with the
	// gateway, or "127.0.0.1:9090". See Validate.
	AdminListen string
	Gateway     Config
	Admin       AdminConfig
}

// Validate checks the listen addresses. The admin API must bind one specific
// IP address, never a wildcard or a host name: the gateway joins every
// attempt network, so a wildcard would also listen on the address sandboxes
// reach it by. A sandbox on an attempt network has no route to any other
// address, so it cannot reach an admin API bound elsewhere.
func (c ServiceConfig) Validate() error {
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return errors.New("listen must be a host:port address, such as :8080")
	}
	host, port, err := net.SplitHostPort(c.AdminListen)
	addr, addrErr := netip.ParseAddr(host)
	portNumber, portErr := strconv.Atoi(port)
	if err != nil || addrErr != nil || addr.IsUnspecified() || portErr != nil || portNumber < 1 || portNumber > 65535 {
		return errors.New("admin_listen must be one IP address and port, such as 10.20.0.5:9090 on a network the worker shares with the gateway or 127.0.0.1:9090, never a wildcard or host name: the gateway joins every attempt network, and a wildcard would let sandboxes reach the admin API")
	}
	if c.Listen == c.AdminListen {
		return errors.New("listen and admin_listen must differ: the admin API never shares the sandbox listener")
	}
	return nil
}

// Serve runs the gateway on its two listeners until ctx ends, then shuts both
// down.
func Serve(ctx context.Context, cfg ServiceConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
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
