package gateway

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// tunnelHosts are the only hosts a tunnel grant may reach, by provider, and
// only on port 443.
//
// VERIFY before adding: Claude Code's OAuth refresh hosts
// (console.anthropic.com, platform.claude.com) and Codex's ChatGPT sign-in
// hosts (chatgpt.com, auth.openai.com) are not confirmed from this repository.
var tunnelHosts = map[Provider][]string{
	Anthropic: {"api.anthropic.com"},
	OpenAI:    {"api.openai.com"},
	// The Gemini API, which Gemini CLI calls with an API key.
	Google: {"generativelanguage.googleapis.com"},
}

// tunnelNet is how the gateway finds and reaches tunnel hosts. Tests replace
// it so no tunnel test touches the real network.
type tunnelNet struct {
	hosts  map[Provider][]string
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	dial   func(ctx context.Context, network, address string) (net.Conn, error)
}

func defaultTunnelNet() tunnelNet {
	return tunnelNet{
		hosts: tunnelHosts,
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		dial: (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
	}
}

const (
	tunnelPort           = "443"
	tunnelSetupTimeout   = 15 * time.Second
	tunnelCopyChunk      = 32 << 10
	maxLoggedTargetLen   = 256
	msgTunnelAuth        = "gateway proxy credentials are not valid for a tunnel"
	msgTunnelHost        = "this host and port are not available through the gateway tunnel"
	msgTunnelAddress     = "the tunnel host resolves to an address the gateway does not connect to"
	msgTunnelBudget      = "the attempt's tunnel budget is used up"
	msgTunnelUnreachable = "the gateway could not reach the tunnel host"
)

// nonPublicPrefixes are ranges netip's predicates do not cover that a tunnel
// must never reach: "this network", shared address space (which holds some
// clouds' metadata services), IETF protocol assignments, benchmarking,
// reserved, and IPv6 prefixes that embed an IPv4 address.
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2002::/16"),
}

// publicAddress reports whether a tunnel may connect to a. Loopback,
// link-local (including the 169.254.169.254 metadata address), private
// (RFC 1918 and ULA, including fd00:ec2::254), multicast, unspecified, and
// the ranges above are refused.
func publicAddress(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.Zone() != "" {
		return false
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(a) {
			return false
		}
	}
	return true
}

// proxyToken reads the grant token from Proxy-Authorization Basic: the
// password is the token, and the user name is ignored.
func proxyToken(h http.Header) string {
	const prefix = "Basic "
	auth := h.Get("Proxy-Authorization")
	if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		return ""
	}
	raw, err := base64.StdEncoding.DecodeString(auth[len(prefix):])
	if err != nil {
		return ""
	}
	_, password, _ := strings.Cut(string(raw), ":")
	return password
}

// tunnelTarget returns the host of a CONNECT target that may be tunnelled
// at all, a host name on port 443, or "" for anything else, an IP literal
// included.
func tunnelTarget(authority string) string {
	host, port, err := net.SplitHostPort(authority)
	if err != nil || port != tunnelPort {
		return ""
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return ""
	}
	return strings.ToLower(host)
}

// admitTunnel checks token and host and takes one connection from the
// grant's budget. It returns the grant, when the token named one, and the
// HTTP status, message, and log result of a refusal, or 0.
func (gw *Gateway) admitTunnel(token, host string) (*grant, int, string, string) {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	id, entry := gw.lookupLocked(token)
	if entry == nil {
		return nil, http.StatusProxyAuthRequired, msgTunnelAuth, "auth_refused"
	}
	if !time.Now().Before(entry.expiresAt) {
		gw.dropLocked(id, entry)
		return nil, http.StatusProxyAuthRequired, msgTunnelAuth, "auth_refused"
	}
	if !entry.tunnel {
		return entry, http.StatusProxyAuthRequired, msgTunnelAuth, "auth_refused"
	}
	if host == "" || !gw.tunnelHostAllowedLocked(entry, host) {
		return entry, http.StatusForbidden, msgTunnelHost, "host_refused"
	}
	if entry.requestsLeft <= 0 || entry.bytesLeft <= 0 {
		return entry, http.StatusTooManyRequests, msgTunnelBudget, "budget"
	}
	entry.requestsLeft--
	entry.inFlight++
	return entry, 0, "", ""
}

func (gw *Gateway) tunnelHostAllowedLocked(entry *grant, host string) bool {
	for provider := range entry.providers {
		if slices.Contains(gw.tunnel.hosts[provider], host) {
			return true
		}
	}
	return false
}

// spend takes n bytes from the grant's budget, or reports that they do not
// fit and spends the rest, so every other tunnel of the grant stops too.
func (gw *Gateway) spend(entry *grant, n int64) bool {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	if n > entry.bytesLeft {
		entry.bytesLeft = 0
		return false
	}
	entry.bytesLeft -= n
	return true
}

// resolveTunnelHost resolves host and returns its addresses, or the status,
// message, and log result of a refusal. Every address must be public, so a
// name that also points inside is refused outright.
func (gw *Gateway) resolveTunnelHost(ctx context.Context, host string) ([]netip.Addr, int, string, string) {
	addrs, err := gw.tunnel.lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, http.StatusBadGateway, msgTunnelUnreachable, "resolve_failed"
	}
	for _, addr := range addrs {
		if !publicAddress(addr) {
			return nil, http.StatusForbidden, msgTunnelAddress, "address_refused"
		}
	}
	return addrs, 0, "", ""
}

// dialTunnel connects to the first address that answers. It dials the
// checked addresses, never the name, so DNS cannot change the answer between
// the check and the connection.
func (gw *Gateway) dialTunnel(ctx context.Context, addrs []netip.Addr) (net.Conn, error) {
	var lastErr error
	for _, addr := range addrs {
		conn, err := gw.tunnel.dial(ctx, "tcp", netip.AddrPortFrom(addr.Unmap(), 443).String())
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// serveTunnel handles CONNECT: it authenticates a tunnel grant, checks the
// target against the grant's providers' hosts and its resolved addresses,
// and splices the client to the host within the grant's budget. It never
// reads or changes the tunnelled bytes, so the client's TLS runs end to end
// and the gateway adds no credential.
func (gw *Gateway) serveTunnel(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	entry := tunnelLog{target: r.URL.Host}
	defer func() { gw.log.Print(entry.String(time.Since(start))) }()

	// An unusable target gives an empty host, which admitTunnel refuses
	// only after the token, so an unauthenticated client learns nothing
	// about the allowlist.
	host := tunnelTarget(r.URL.Host)
	admitted, status, message, result := gw.admitTunnel(proxyToken(r.Header), host)
	if admitted != nil {
		entry.job, entry.generation = admitted.jobID, admitted.generation
	}
	if status != 0 {
		entry.status, entry.result = writeTunnelError(w, status, message), result
		return
	}
	defer func() {
		gw.mu.Lock()
		defer gw.mu.Unlock()
		admitted.settledLocked()
	}()

	ctx, cancel := context.WithTimeout(r.Context(), tunnelSetupTimeout)
	defer cancel()
	stop := context.AfterFunc(admitted.ctx, cancel)
	defer stop()
	addrs, status, message, result := gw.resolveTunnelHost(ctx, host)
	if status != 0 {
		entry.status, entry.result = writeTunnelError(w, status, message), result
		return
	}
	upstream, err := gw.dialTunnel(ctx, addrs)
	if err != nil {
		entry.status, entry.result = writeTunnelError(w, http.StatusBadGateway, msgTunnelUnreachable), "dial_failed"
		return
	}
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		upstream.Close()
		entry.status, entry.result = writeTunnelError(w, http.StatusInternalServerError, msgTunnelUnreachable), "hijack_failed"
		return
	}
	// The server's header read deadline must not cut the tunnel.
	_ = client.SetDeadline(time.Time{})
	entry.status = http.StatusOK
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		client.Close()
		upstream.Close()
		entry.result = "closed"
		return
	}
	// The reader holds any bytes the client sent before the reply, such as
	// its TLS hello, and then reads on from the connection.
	entry.clientBytes, entry.upstreamBytes, entry.result = gw.splice(admitted, client, buffered.Reader, upstream)
}

// splice copies both ways until either side closes, the grant is revoked or
// expires, or the grant's byte budget runs out, then closes both
// connections. It returns the bytes forwarded each way and why it stopped.
func (gw *Gateway) splice(entry *grant, client net.Conn, clientIn io.Reader, upstream net.Conn) (int64, int64, string) {
	var once sync.Once
	result := ""
	closeBoth := func(why string) {
		once.Do(func() {
			result = why
			client.Close()
			upstream.Close()
		})
	}
	stop := context.AfterFunc(entry.ctx, func() { closeBoth("grant_ended") })
	defer stop()

	var fromClient, fromUpstream atomic.Int64
	pipe := func(dst io.Writer, src io.Reader, count *atomic.Int64) {
		buf := make([]byte, tunnelCopyChunk)
		for {
			n, err := src.Read(buf)
			if n > 0 {
				if !gw.spend(entry, int64(n)) {
					closeBoth("byte_budget")
					return
				}
				written, werr := dst.Write(buf[:n])
				count.Add(int64(written))
				if werr != nil {
					closeBoth("closed")
					return
				}
			}
			if err != nil {
				closeBoth("closed")
				return
			}
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); pipe(upstream, clientIn, &fromClient) }()
	go func() { defer wg.Done(); pipe(client, upstream, &fromUpstream) }()
	wg.Wait()
	return fromClient.Load(), fromUpstream.Load(), result
}

func writeTunnelError(w http.ResponseWriter, status int, message string) int {
	if status == http.StatusProxyAuthRequired {
		w.Header().Set("Proxy-Authenticate", `Basic realm="factory-gateway"`)
	}
	return writeError(w, status, message)
}

// tunnelLog is the one line logged per CONNECT. It never holds the token or
// any header value; the target is quoted and cut short because the client
// chose it.
type tunnelLog struct {
	job                        string
	generation                 int64
	target                     string
	status                     int
	result                     string
	clientBytes, upstreamBytes int64
}

func (e tunnelLog) String(elapsed time.Duration) string {
	job := "job=- generation=-"
	if e.job != "" {
		job = fmt.Sprintf("job=%s generation=%d", e.job, e.generation)
	}
	target := e.target
	if len(target) > maxLoggedTargetLen {
		target = target[:maxLoggedTargetLen]
	}
	return fmt.Sprintf("model gateway: tunnel %s host=%q status=%d result=%s client_bytes=%d upstream_bytes=%d duration=%s",
		job, target, e.status, cmp.Or(e.result, "-"), e.clientBytes, e.upstreamBytes, elapsed.Round(time.Millisecond))
}
