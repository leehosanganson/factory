package gateway_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
)

// The fake resolver answers these public-looking documentation addresses for
// the allowed hosts; the fake dialer maps them to local test listeners.
const (
	tlsUpstreamIP  = "203.0.113.7"
	echoUpstreamIP = "203.0.113.9"
)

// privateHosts are allowlisted names whose resolved addresses the gateway
// must never connect to.
var privateHosts = map[string][]string{
	"loopback.anthropic.test":    {"127.0.0.1"},
	"loopback6.anthropic.test":   {"::1"},
	"rfc1918-10.anthropic.test":  {"10.1.2.3"},
	"rfc1918-172.anthropic.test": {"172.16.5.4"},
	"rfc1918-192.anthropic.test": {"192.168.1.10"},
	"metadata.anthropic.test":    {"169.254.169.254"},
	"metadata6.anthropic.test":   {"fd00:ec2::254"},
	"linklocal6.anthropic.test":  {"fe80::1"},
	"ula.anthropic.test":         {"fd12:3456::1"},
	"mapped.anthropic.test":      {"::ffff:10.0.0.1"},
	"cgnat.anthropic.test":       {"100.100.100.200"},
	"unspecified.anthropic.test": {"0.0.0.0"},
	"mixed.anthropic.test":       {tlsUpstreamIP, "10.0.0.1"},
}

type tunnelSetup struct {
	gw       *gateway.Gateway
	server   *httptest.Server
	tls      *httptest.Server
	echo     *echoUpstream
	routes   *setup
	logs     *syncBuffer
	mu       sync.Mutex
	tlsSeen  []seen
	lookups  []string
	dialed   []string
	resolver map[string][]netip.Addr
}

func newTunnelSetup(t *testing.T) *tunnelSetup {
	t.Helper()
	s := &tunnelSetup{logs: &syncBuffer{}, echo: newEchoUpstream(t)}
	s.tls = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.tlsSeen = append(s.tlsSeen, seen{Method: r.Method, Path: r.URL.Path, Host: r.Host, Header: r.Header.Clone(), Body: string(body)})
		s.mu.Unlock()
		fmt.Fprint(w, `{"from":"provider"}`)
	}))
	// Tests that open a tunnel to this host without TLS end in a harmless
	// handshake error.
	s.tls.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.tls.StartTLS()
	t.Cleanup(s.tls.Close)

	// The route upstreams are plain fakes that must never see tunnel traffic.
	s.routes = &setup{anthropic: newUpstream(t, nil), openai: newUpstream(t, nil)}
	gw, err := gateway.New(gateway.Config{
		Upstreams: map[gateway.Provider]gateway.Upstream{
			gateway.Anthropic: {BaseURL: s.routes.anthropic.URL},
			gateway.OpenAI:    {BaseURL: s.routes.openai.URL, Key: openAIKey},
		},
		Logger: log.New(s.logs, "", 0),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.resolver = map[string][]netip.Addr{
		"api.anthropic.test":  {netip.MustParseAddr(tlsUpstreamIP)},
		"echo.anthropic.test": {netip.MustParseAddr(echoUpstreamIP)},
		"api.openai.test":     {netip.MustParseAddr(tlsUpstreamIP)},
	}
	hosts := map[gateway.Provider][]string{gateway.OpenAI: {"api.openai.test"}}
	for host, addrs := range privateHosts {
		for _, a := range addrs {
			s.resolver[host] = append(s.resolver[host], netip.MustParseAddr(a))
		}
		hosts[gateway.Anthropic] = append(hosts[gateway.Anthropic], host)
	}
	hosts[gateway.Anthropic] = append(hosts[gateway.Anthropic], "api.anthropic.test", "echo.anthropic.test")
	gateway.SetTunnelNet(gw, hosts, s.lookup, s.dial)
	s.gw = gw
	s.server = httptest.NewServer(gw)
	t.Cleanup(s.server.Close)
	return s
}

func (s *tunnelSetup) lookup(_ context.Context, host string) ([]netip.Addr, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookups = append(s.lookups, host)
	if addrs, ok := s.resolver[host]; ok {
		return addrs, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func (s *tunnelSetup) dial(ctx context.Context, network, address string) (net.Conn, error) {
	s.mu.Lock()
	s.dialed = append(s.dialed, address)
	s.mu.Unlock()
	var target string
	switch address {
	case tlsUpstreamIP + ":443":
		target = s.tls.Listener.Addr().String()
	case echoUpstreamIP + ":443":
		target = s.echo.Addr().String()
	default:
		return nil, fmt.Errorf("test dialer: unexpected address %s", address)
	}
	var d net.Dialer
	return d.DialContext(ctx, network, target)
}

func (s *tunnelSetup) network() (lookups, dialed []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.lookups...), append([]string(nil), s.dialed...)
}

func (s *tunnelSetup) issue(t *testing.T, g gateway.Grant) string {
	t.Helper()
	token, err := s.gw.Issue(g)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	return token
}

func tunnelGrant(providers ...gateway.Provider) gateway.Grant {
	g := grant(providers...)
	g.Tunnel = true
	return g
}

func basicAuth(token string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte("factory:"+token))
}

// connect sends a CONNECT for target with proxyAuth as Proxy-Authorization
// (none when empty) followed by early, the bytes a client sends before it
// sees the reply. It returns the reply and, on 200, the open tunnel.
func (s *tunnelSetup) connect(t *testing.T, target, proxyAuth string, early []byte) (*http.Response, net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.Dial("tcp", s.server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	var req bytes.Buffer
	fmt.Fprintf(&req, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if proxyAuth != "" {
		fmt.Fprintf(&req, "Proxy-Authorization: %s\r\n", proxyAuth)
	}
	req.WriteString("\r\n")
	req.Write(early)
	if _, err := conn.Write(req.Bytes()); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		t.Fatalf("CONNECT %s: %v", target, err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	return resp, conn, reader
}

func (s *tunnelSetup) wantRefused(t *testing.T, target, proxyAuth string, want int) {
	t.Helper()
	resp, _, _ := s.connect(t, target, proxyAuth, nil)
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("CONNECT %s: status %d, want %d; body %q", target, resp.StatusCode, want, body)
	}
	if want == http.StatusProxyAuthRequired && !strings.HasPrefix(resp.Header.Get("Proxy-Authenticate"), "Basic") {
		t.Errorf("CONNECT %s: 407 without a Basic Proxy-Authenticate challenge", target)
	}
}

func TestTunnelIsTLSEndToEndAndAddsNothing(t *testing.T) {
	s := newTunnelSetup(t)
	token := s.issue(t, tunnelGrant(gateway.Anthropic))

	roots := x509.NewCertPool()
	roots.AddCert(s.tls.Certificate())
	transport := s.tls.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.RootCAs = roots
	// httptest's certificate is for example.com; the client still checks it,
	// so a gateway that read or rewrote the TLS stream would fail here.
	transport.TLSClientConfig.ServerName = "example.com"
	transport.Proxy = http.ProxyURL(&url.URL{Scheme: "http", User: url.UserPassword("factory", token), Host: s.server.Listener.Addr().String()})
	transport.DisableCompression = true
	client := &http.Client{Transport: transport}
	t.Cleanup(transport.CloseIdleConnections)

	const login = "operator-own-login-value"
	req, _ := http.NewRequest(http.MethodPost, "https://api.anthropic.test/v1/messages?beta=true", strings.NewReader(`{"model":"m"}`))
	req.Header.Set("X-Api-Key", login)
	req.Header.Set("User-Agent", "harness/1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("request through the tunnel: %v", err)
	}
	if body := wantStatus(t, resp, http.StatusOK); body != `{"from":"provider"}` {
		t.Fatalf("body = %q", body)
	}

	s.mu.Lock()
	got := s.tlsSeen
	s.mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("TLS upstream saw %d requests, want 1", len(got))
	}
	want := http.Header{
		"X-Api-Key":      {login},
		"User-Agent":     {"harness/1"},
		"Content-Type":   {"application/json"},
		"Content-Length": {"13"},
	}
	if !reflect.DeepEqual(got[0].Header, want) || got[0].Host != "api.anthropic.test" || got[0].Path != "/v1/messages" || got[0].Body != `{"model":"m"}` {
		t.Fatalf("upstream saw %+v; want exactly the client's request with headers %v", got[0], want)
	}
	if _, dialed := s.network(); !reflect.DeepEqual(dialed, []string{tlsUpstreamIP + ":443"}) {
		t.Fatalf("dialed %v, want only the resolved address on port 443", dialed)
	}
	if n := s.routes.anthropic.count() + s.routes.openai.count(); n != 0 {
		t.Fatalf("route upstreams saw %d requests", n)
	}

	transport.CloseIdleConnections()
	logs := waitForLog(t, s.logs, "result=")
	for _, part := range []string{"tunnel job=job-7 generation=3", `host="api.anthropic.test:443"`, "status=200", "result=closed", "client_bytes=", "upstream_bytes="} {
		if !strings.Contains(logs, part) {
			t.Errorf("log lacks %q: %q", part, logs)
		}
	}
	for _, secret := range []string{token, login, base64.StdEncoding.EncodeToString([]byte("factory:" + token))} {
		if strings.Contains(logs, secret) {
			t.Fatalf("log holds a secret or header value: %q", logs)
		}
	}
}

func waitForLog(t *testing.T, logs *syncBuffer, part string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), part) {
		if time.Now().After(deadline) {
			t.Fatalf("log never got %q: %q", part, logs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	return logs.String()
}

func TestTunnelForwardsBytesExactlyIncludingEarlyBytes(t *testing.T) {
	s := newTunnelSetup(t)
	token := s.issue(t, tunnelGrant(gateway.Anthropic))
	early := []byte("\x16\x03\x01early-client-hello")
	resp, conn, reader := s.connect(t, "echo.anthropic.test:443", basicAuth(token), early)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	later := []byte("GET / HTTP/1.1\r\nX-Api-Key: not-parsed\r\n\r\n\x00\xff")
	if _, err := conn.Write(later); err != nil {
		t.Fatal(err)
	}
	sent := append(append([]byte(nil), early...), later...)
	echoed := make([]byte, len(sent))
	if _, err := io.ReadFull(reader, echoed); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if !bytes.Equal(echoed, sent) || !bytes.Equal(s.echo.received(), sent) {
		t.Fatalf("upstream got %q and echoed %q; want exactly %q", s.echo.received(), echoed, sent)
	}
}

func TestTunnelRefusesBadExpiredRevokedAndRouteTokens(t *testing.T) {
	s := newTunnelSetup(t)
	valid := s.issue(t, tunnelGrant(gateway.Anthropic))
	short := tunnelGrant(gateway.Anthropic)
	short.ExpiresAt = time.Now().Add(30 * time.Millisecond)
	expired := s.issue(t, short)
	revoked := s.issue(t, tunnelGrant(gateway.Anthropic))
	s.gw.Revoke(revoked)
	routeOnly := s.issue(t, grant(gateway.OpenAI))
	time.Sleep(60 * time.Millisecond)

	tampered := valid[:len(valid)-1] + string("0123456789abcdef"[(strings.IndexByte("0123456789abcdef", valid[len(valid)-1])+1)%16])
	for name, auth := range map[string]string{
		"missing":          "",
		"not basic":        "Bearer " + valid,
		"bad base64":       "Basic !!!",
		"token as user":    "Basic " + base64.StdEncoding.EncodeToString([]byte(valid+":")),
		"garbage":          basicAuth("not-a-token"),
		"tampered":         basicAuth(tampered),
		"expired":          basicAuth(expired),
		"revoked":          basicAuth(revoked),
		"route-only grant": basicAuth(routeOnly),
	} {
		t.Run(name, func(t *testing.T) { s.wantRefused(t, "api.anthropic.test:443", auth, http.StatusProxyAuthRequired) })
	}
	if lookups, dialed := s.network(); len(lookups)+len(dialed) != 0 {
		t.Fatalf("refused tokens reached the network: lookups %v, dials %v", lookups, dialed)
	}

	// A tunnel grant never opens a route: it carries no key to send.
	wantStatus(t, routePost(t, s.server.URL, "/anthropic/v1/messages", valid), http.StatusUnauthorized)
	if n := s.routes.anthropic.count(); n != 0 {
		t.Fatalf("a tunnel token reached a route upstream %d times", n)
	}
	// A route grant still works as before.
	wantStatus(t, routePost(t, s.server.URL, "/openai/v1/responses", routeOnly), http.StatusOK)

	resp, _, _ := s.connect(t, "echo.anthropic.test:443", basicAuth(valid), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a valid tunnel token was refused: %d", resp.StatusCode)
	}
}

// routePost sends a route request with token as the bearer key to the
// gateway at base.
func routePost(t *testing.T, base, path, token string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+path, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	return do(t, req)
}

func TestTunnelAllowsOnlyTheGrantsHostsOnPort443(t *testing.T) {
	s := newTunnelSetup(t)
	auth := basicAuth(s.issue(t, tunnelGrant(gateway.Anthropic)))
	for _, target := range []string{
		"api.anthropic.test:80",
		"api.anthropic.test:8443",
		"api.anthropic.test",
		"api.anthropic.test.:443",
		"evil.test:443",
		"api.openai.test:443", // another provider's host
		tlsUpstreamIP + ":443",
		"[2001:db8::1]:443",
		"127.0.0.1:443",
		"[::ffff:203.0.113.7]:443",
	} {
		t.Run(target, func(t *testing.T) { s.wantRefused(t, target, auth, http.StatusForbidden) })
	}
	if lookups, dialed := s.network(); len(lookups)+len(dialed) != 0 {
		t.Fatalf("refused targets reached the network: lookups %v, dials %v", lookups, dialed)
	}
	openAI := basicAuth(s.issue(t, tunnelGrant(gateway.OpenAI)))
	if resp, _, _ := s.connect(t, "api.openai.test:443", openAI, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("an OpenAI tunnel grant could not reach its host: %d", resp.StatusCode)
	}
}

func TestTunnelRefusesHostsThatResolveToPrivateAddresses(t *testing.T) {
	s := newTunnelSetup(t)
	auth := basicAuth(s.issue(t, tunnelGrant(gateway.Anthropic)))
	for host := range privateHosts {
		t.Run(host, func(t *testing.T) { s.wantRefused(t, host+":443", auth, http.StatusForbidden) })
	}
	if _, dialed := s.network(); len(dialed) != 0 {
		t.Fatalf("the gateway dialed a private address: %v", dialed)
	}
	if logs := s.logs.String(); !strings.Contains(logs, "result=address_refused") {
		t.Fatalf("log lacks the refusal: %q", logs)
	}
}

func TestTunnelConnectionBudget(t *testing.T) {
	s := newTunnelSetup(t)
	g := tunnelGrant(gateway.Anthropic)
	g.MaxRequests = 2
	auth := basicAuth(s.issue(t, g))
	for range 2 {
		if resp, _, _ := s.connect(t, "echo.anthropic.test:443", auth, nil); resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d within the connection budget", resp.StatusCode)
		}
	}
	s.wantRefused(t, "echo.anthropic.test:443", auth, http.StatusTooManyRequests)
}

func TestTunnelByteBudgetClosesTheTunnel(t *testing.T) {
	s := newTunnelSetup(t)
	g := tunnelGrant(gateway.Anthropic)
	g.MaxRequestBytes = 100
	auth := basicAuth(s.issue(t, g))
	resp, conn, reader := s.connect(t, "echo.anthropic.test:443", auth, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	first := bytes.Repeat([]byte("a"), 40)
	if _, err := conn.Write(first); err != nil {
		t.Fatal(err)
	}
	// 40 bytes up and 40 echoed back leave 20 of the 100.
	if _, err := io.ReadFull(reader, make([]byte, 40)); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if _, err := conn.Write(bytes.Repeat([]byte("b"), 40)); err != nil {
		t.Fatal(err)
	}
	if n, err := reader.Read(make([]byte, 64)); err == nil {
		t.Fatalf("the tunnel stayed open past its byte budget and returned %d bytes", n)
	}
	if got := s.echo.received(); !bytes.Equal(got, first) {
		t.Fatalf("upstream received %q; the bytes past the budget must not reach it", got)
	}
	waitForLog(t, s.logs, "result=byte_budget")
	s.wantRefused(t, "echo.anthropic.test:443", auth, http.StatusTooManyRequests)
}

func TestRevokeClosesAnOpenTunnel(t *testing.T) {
	s := newTunnelSetup(t)
	token := s.issue(t, tunnelGrant(gateway.Anthropic))
	resp, _, reader := s.connect(t, "echo.anthropic.test:443", basicAuth(token), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	s.gw.Revoke(token)
	if _, err := reader.Read(make([]byte, 1)); err == nil || errors.Is(err, context.DeadlineExceeded) || isTimeoutErr(err) {
		t.Fatalf("read after revoke = %v, want the tunnel closed", err)
	}
	waitForLog(t, s.logs, "result=grant_ended")
}

func isTimeoutErr(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func TestTunnelGrantsNeverCarryKeys(t *testing.T) {
	s := newTunnelSetup(t)
	withKey := tunnelGrant(gateway.Anthropic)
	withKey.Keys = map[gateway.Provider]string{gateway.Anthropic: "sk-ant-should-not-be-here"}
	if _, err := s.gw.Issue(withKey); err == nil {
		t.Fatal("Issue accepted a tunnel grant with a key")
	}
	unknown := tunnelGrant("gemini")
	if _, err := s.gw.Issue(unknown); err == nil {
		t.Fatal("Issue accepted a tunnel grant for a provider with no tunnel hosts")
	}
	// The Anthropic upstream has no static key, and a tunnel grant needs none.
	if _, err := s.gw.Issue(tunnelGrant(gateway.Anthropic)); err != nil {
		t.Fatalf("Issue refused a keyless tunnel grant: %v", err)
	}
	if held := gateway.HeldKeys(s.gw); held != 0 {
		t.Fatalf("tunnel grants hold %d keys", held)
	}

	server, client := newAdmin(t, &setup{gw: s.gw})
	resp := adminRequest(t, http.MethodPost, server.URL+"/v1/grants", adminSecret,
		`{"job_id":"job-1","generation":1,"providers":["anthropic"],"ttl_seconds":60,"tunnel":true,"keys":{"anthropic":"sk-ant-stray"}}`)
	if body := wantStatus(t, resp, http.StatusBadRequest); strings.Contains(body, "sk-ant-stray") {
		t.Fatalf("the reply shows the key: %q", body)
	}
	issued, err := client.Issue(context.Background(), gateway.GrantRequest{JobID: "job-1", Generation: 1, Providers: []gateway.Provider{gateway.Anthropic}, TTLSeconds: 60, Tunnel: true})
	if err != nil {
		t.Fatalf("admin Issue of a tunnel grant: %v", err)
	}
	if resp, _, _ := s.connect(t, "echo.anthropic.test:443", basicAuth(issued.Token), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("an admin-issued tunnel grant was refused: %d", resp.StatusCode)
	}
	if logs := s.logs.String(); !strings.Contains(logs, "issued grant job=job-1 generation=1 providers=[anthropic]") || !strings.Contains(logs, "tunnel=true") {
		t.Fatalf("the issue log does not show the tunnel grant: %q", logs)
	}

	// The client refuses before sending, so the keys never leave the worker.
	var calls int
	var mu sync.Mutex
	recorder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(recorder.Close)
	local, err := gateway.NewAdminClient(recorder.URL, adminSecret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := local.Issue(context.Background(), gateway.GrantRequest{JobID: "job-1", Providers: []gateway.Provider{gateway.Anthropic}, TTLSeconds: 60, Tunnel: true, Keys: withKey.Keys}); err == nil || strings.Contains(err.Error(), "sk-ant") {
		t.Fatalf("client Issue = %v, want a refusal without the key", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 0 {
		t.Fatalf("the client sent a tunnel grant request with keys")
	}
}

type echoUpstream struct {
	net.Listener
	mu   sync.Mutex
	data []byte
}

// newEchoUpstream is a plain TCP upstream that records and echoes every byte,
// so tests can see exactly what crossed the tunnel.
func newEchoUpstream(t *testing.T) *echoUpstream {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e := &echoUpstream{Listener: ln}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 4096)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						e.mu.Lock()
						e.data = append(e.data, buf[:n]...)
						e.mu.Unlock()
						if _, werr := conn.Write(buf[:n]); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return e
}

func (e *echoUpstream) received() []byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]byte(nil), e.data...)
}
