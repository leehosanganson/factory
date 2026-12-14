//go:build e2efake

package gateway

import (
	"context"
	"net"
	"net/netip"
)

// RouteTunnelsTo sends every tunnel gw admits to addr, as though each allowed
// host resolved to a public address there, so a test's fake provider without
// a public address can stand in for a provider's API host. Only the end-to-end
// build has it, and only test fixtures call it. Call it before gw serves any
// request.
func RouteTunnelsTo(gw *Gateway, addr string) {
	gw.tunnel.lookup = func(context.Context, string) ([]netip.Addr, error) {
		// TEST-NET-1 passes the public-address check and is never dialled.
		return []netip.Addr{netip.MustParseAddr("192.0.2.1")}, nil
	}
	gw.tunnel.dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, addr)
	}
}
