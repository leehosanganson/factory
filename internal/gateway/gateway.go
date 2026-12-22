// Package gateway is the model gateway: a reverse proxy, outside every
// sandbox, that holds the model providers' API keys. A sandboxed run gets an
// attempt-scoped token in place of a key. The gateway checks the token,
// replaces it with the real key, and forwards only allowlisted model API calls
// within the attempt's budget. For a tunnel grant it instead opens CONNECT
// tunnels to the providers' fixed API hosts, so a sandbox can use its own
// login over TLS the gateway never reads; see tunnel.go.
//
// No job path uses it yet. See docs/roadmap/docker-sandbox-execution.md.
package gateway

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Provider names a model API the gateway can forward to. It is also the first
// path segment of the gateway's routes: /anthropic/v1/messages, for example.
type Provider string

const (
	Anthropic Provider = "anthropic"
	OpenAI    Provider = "openai"
	Google    Provider = "google"
)

type providerSpec struct {
	defaultBaseURL string
	// paths are the only upstream paths forwarded, matched exactly. Batch,
	// file, and other endpoints whose work outlives a request are left out.
	paths map[string]bool
	// pathPattern also allows the paths it matches, for an API that names
	// the model in the path.
	pathPattern *regexp.Regexp
	// query, when set, lists the only query parameters forwarded; the rest,
	// such as a key the client put in the URL, are dropped.
	query     []string
	authorize func(header http.Header, key string)
}

var providers = map[Provider]providerSpec{
	Anthropic: {
		defaultBaseURL: "https://api.anthropic.com",
		paths:          map[string]bool{"/v1/messages": true, "/v1/messages/count_tokens": true, "/v1/models": true},
		authorize:      func(h http.Header, key string) { h.Set("X-Api-Key", key) },
	},
	OpenAI: {
		defaultBaseURL: "https://api.openai.com",
		paths:          map[string]bool{"/v1/responses": true, "/v1/chat/completions": true, "/v1/models": true},
		authorize:      func(h http.Header, key string) { h.Set("Authorization", "Bearer "+key) },
	},
	// Google is the Gemini API as Gemini CLI calls it with an API key.
	Google: {
		defaultBaseURL: "https://generativelanguage.googleapis.com",
		pathPattern:    regexp.MustCompile(`^/v1beta/models/[a-z0-9][a-z0-9._-]{0,127}:(streamGenerateContent|generateContent|countTokens)$`),
		query:          []string{"alt"},
		authorize:      func(h http.Header, key string) { h.Set("X-Goog-Api-Key", key) },
	},
}

// clientCredentialHeaders are removed from every forwarded request, so
// nothing the sandbox sends as a credential or client identity goes upstream.
// ReverseProxy already drops hop-by-hop and X-Forwarded-* headers.
var clientCredentialHeaders = []string{"Authorization", "Proxy-Authorization", "X-Api-Key", "Api-Key", "X-Goog-Api-Key", "Cookie", "Forwarded", "X-Real-Ip", "Openai-Organization", "Openai-Project"}

// Upstream is one provider's API and, optionally, a static key the gateway
// sends it.
type Upstream struct {
	// BaseURL is the provider's API origin, optionally with a path prefix for
	// an OpenAI-compatible service. Default: the provider's official API. It
	// must be https; plain http is accepted only for a loopback address.
	BaseURL string
	// Key is an optional static provider API key, used for a grant that
	// brings no key of its own for this provider. It is sent only to BaseURL
	// and never logged or returned.
	Key string
}

// Config configures a Gateway. Zero values take the defaults noted on each
// field; Upstreams has no default.
type Config struct {
	Upstreams map[Provider]Upstream
	// MaxBodyBytes caps one request body. Default 32 MiB.
	MaxBodyBytes int64
	// RequestTimeout bounds one request from arrival to the end of its
	// response, including a streamed response. Default 15 minutes.
	RequestTimeout time.Duration
	// ResponseHeaderTimeout bounds the wait for the upstream's response
	// headers. Default 10 minutes.
	ResponseHeaderTimeout time.Duration
	// Logger receives one line per request. Default: the standard logger.
	Logger *log.Logger
}

// Grant is what one token allows: one job attempt, a set of providers, an
// expiry, and a budget. Every limit is required.
type Grant struct {
	JobID      string
	Generation int64
	Providers  []Provider
	ExpiresAt  time.Time
	// MaxRequests caps forwarded requests over the token's life.
	MaxRequests int
	// MaxRequestBytes caps the total request body bytes over the token's life.
	MaxRequestBytes int64
	// Keys are the provider API keys for this grant only, by provider. A
	// provider without one here uses its upstream's static key. The gateway
	// keeps them in memory and drops them when the grant is revoked or
	// expires.
	Keys map[Provider]string
	// Tunnel makes this a tunnel grant: it may only open CONNECT tunnels to
	// its providers' fixed API hosts, and never use a route. MaxRequests
	// then caps tunnel connections and MaxRequestBytes the bytes spliced in
	// both directions. A tunnel grant must not carry Keys, and the gateway
	// never sends an upstream key for it: the sandbox brings its own login.
	Tunnel bool
}

// Gateway is an http.Handler that forwards model API calls for tokens it has
// issued. It is safe for concurrent use.
type Gateway struct {
	upstreams      map[Provider]upstream
	maxBody        int64
	requestTimeout time.Duration
	transport      *http.Transport
	tunnel         tunnelNet
	log            *log.Logger

	mu     sync.Mutex
	grants map[string]*grant // by token ID
}

type upstream struct {
	base *url.URL
	key  string
	spec providerSpec
}

type grant struct {
	jobID      string
	generation int64
	providers  map[Provider]bool
	tunnel     bool
	expiresAt  time.Time
	secretHash [sha256.Size]byte
	// ctx ends when the grant is revoked or expires, which stops its
	// in-flight requests.
	ctx    context.Context
	cancel context.CancelFunc

	// Guarded by Gateway.mu.
	requestsLeft int
	bytesLeft    int64
	// inFlight counts the admitted requests and tunnels that have not settled.
	// idle, when set, is closed once there are none.
	inFlight int
	idle     chan struct{}
	// keys holds the key sent upstream for each allowed provider. It is
	// cleared when the grant is dropped.
	keys map[Provider]string
}

var (
	jobIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	keyPattern   = regexp.MustCompile(`^[\x21-\x7e]+$`)
)

// New checks cfg and fills its defaults.
func New(cfg Config) (*Gateway, error) {
	if len(cfg.Upstreams) == 0 {
		return nil, errors.New("gateway needs at least one upstream")
	}
	if cfg.MaxBodyBytes < 0 || cfg.RequestTimeout < 0 || cfg.ResponseHeaderTimeout < 0 {
		return nil, errors.New("gateway limits and timeouts must not be negative")
	}
	g := &Gateway{upstreams: map[Provider]upstream{}, maxBody: cfg.MaxBodyBytes, requestTimeout: cfg.RequestTimeout, log: cfg.Logger, grants: map[string]*grant{}, tunnel: defaultTunnelNet()}
	for provider, up := range cfg.Upstreams {
		spec, ok := providers[provider]
		if !ok {
			return nil, fmt.Errorf("gateway does not support provider %q", provider)
		}
		// The key is never put in an error message.
		if up.Key != "" && !keyPattern.MatchString(up.Key) {
			return nil, fmt.Errorf("gateway upstream %s needs an API key of printable characters without spaces", provider)
		}
		base, err := parseBaseURL(cmp.Or(up.BaseURL, spec.defaultBaseURL))
		if err != nil {
			return nil, fmt.Errorf("gateway upstream %s: %w", provider, err)
		}
		g.upstreams[provider] = upstream{base: base, key: up.Key, spec: spec}
	}
	if g.maxBody == 0 {
		g.maxBody = 32 << 20
	}
	if g.requestTimeout == 0 {
		g.requestTimeout = 15 * time.Minute
	}
	if g.log == nil {
		g.log = log.Default()
	}
	headerTimeout := cmp.Or(cfg.ResponseHeaderTimeout, 10*time.Minute)
	g.transport = &http.Transport{
		// No proxy from the environment: the key goes only to the upstream.
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   16,
		ForceAttemptHTTP2:     true,
		// Pass the client's encoding choice through untouched.
		DisableCompression: true,
	}
	return g, nil
}

func parseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("base URL must be an absolute URL with no user, query, or fragment")
	}
	switch u.Scheme {
	case "https":
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) && u.Host != plainHTTPFakeModel {
			return nil, errors.New("base URL must use https unless it is a loopback address")
		}
	default:
		return nil, errors.New("base URL must use https")
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawPath = ""
	return u, nil
}

const (
	tokenPrefix    = "fxgw_"
	tokenIDBytes   = 12
	tokenSecretLen = 32
	tokenLength    = len(tokenPrefix) + 2*tokenIDBytes + 1 + 2*tokenSecretLen
)

// Issue creates a token for g. The token is returned once; the gateway keeps
// only a SHA-256 hash of its secret part.
func (gw *Gateway) Issue(g Grant) (string, error) {
	if !jobIDPattern.MatchString(g.JobID) || g.Generation < 0 {
		return "", errors.New("gateway grant needs a job ID of letters, digits, '.', '_' or '-' and a non-negative generation")
	}
	if g.MaxRequests <= 0 || g.MaxRequestBytes <= 0 {
		return "", errors.New("gateway grant needs a positive request and byte budget")
	}
	now := time.Now()
	if !g.ExpiresAt.After(now) {
		return "", errors.New("gateway grant must expire in the future")
	}
	if len(g.Providers) == 0 {
		return "", errors.New("gateway grant needs at least one provider")
	}
	// A key is never put in an error message.
	if g.Tunnel && len(g.Keys) > 0 {
		return "", errors.New("gateway tunnel grant must not carry provider keys: the sandbox brings its own login")
	}
	allowed := map[Provider]bool{}
	keys := map[Provider]string{}
	for _, provider := range g.Providers {
		if g.Tunnel {
			if len(gw.tunnel.hosts[provider]) == 0 {
				return "", fmt.Errorf("gateway has no tunnel hosts for provider %q", provider)
			}
			allowed[provider] = true
			continue
		}
		up, ok := gw.upstreams[provider]
		if !ok {
			return "", fmt.Errorf("gateway has no upstream for provider %q", provider)
		}
		allowed[provider] = true
		// A key is never put in an error message.
		key := cmp.Or(g.Keys[provider], up.key)
		if key == "" {
			return "", fmt.Errorf("gateway has no key for provider %s: pass one with the grant or configure a static key", provider)
		}
		if !keyPattern.MatchString(key) {
			return "", fmt.Errorf("gateway grant key for provider %s must be printable characters without spaces", provider)
		}
		keys[provider] = key
	}
	for provider := range g.Keys {
		if !allowed[provider] {
			return "", fmt.Errorf("gateway grant has a key for provider %q, which it does not allow", provider)
		}
	}
	var id [tokenIDBytes]byte
	var secret [tokenSecretLen]byte
	_, _ = rand.Read(id[:])
	_, _ = rand.Read(secret[:])
	ctx, cancel := context.WithDeadline(context.Background(), g.ExpiresAt)
	entry := &grant{
		jobID: g.JobID, generation: g.Generation, providers: allowed, tunnel: g.Tunnel, expiresAt: g.ExpiresAt,
		secretHash: sha256.Sum256(secret[:]), ctx: ctx, cancel: cancel,
		requestsLeft: g.MaxRequests, bytesLeft: g.MaxRequestBytes, keys: keys,
	}
	tokenID := hex.EncodeToString(id[:])
	gw.mu.Lock()
	gw.grants[tokenID] = entry
	gw.mu.Unlock()
	// The grant's context ends on revoke or at expiry; either way the grant
	// and its keys go, even if no request ever arrives.
	context.AfterFunc(ctx, func() {
		gw.mu.Lock()
		defer gw.mu.Unlock()
		gw.dropLocked(tokenID, entry)
	})
	return tokenPrefix + tokenID + "_" + hex.EncodeToString(secret[:]), nil
}

// Revoke ends a token at once, including its in-flight requests. Revoking an
// unknown or already revoked token does nothing.
func (gw *Gateway) Revoke(token string) {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	if id, entry := gw.lookupLocked(token); entry != nil {
		gw.dropLocked(id, entry)
	}
}

func (gw *Gateway) dropLocked(id string, entry *grant) {
	entry.cancel()
	if gw.grants[id] == entry {
		delete(gw.grants, id)
	}
	clear(entry.keys)
}

// lookupLocked finds the grant for token, comparing the secret's hash in
// constant time.
func (gw *Gateway) lookupLocked(token string) (string, *grant) {
	if len(token) != tokenLength || !strings.HasPrefix(token, tokenPrefix) || token[len(tokenPrefix)+2*tokenIDBytes] != '_' {
		return "", nil
	}
	id := token[len(tokenPrefix) : len(tokenPrefix)+2*tokenIDBytes]
	secret, err := hex.DecodeString(token[len(tokenPrefix)+2*tokenIDBytes+1:])
	if err != nil {
		return "", nil
	}
	entry := gw.grants[id]
	if entry == nil {
		return "", nil
	}
	sum := sha256.Sum256(secret)
	if subtle.ConstantTimeCompare(sum[:], entry.secretHash[:]) != 1 {
		return "", nil
	}
	return id, entry
}

// admission is one request's claim on a grant: one request and up to
// reserved body bytes, of which the unread part is returned afterwards.
// budgetBound reports that the grant's remaining budget, not the body cap,
// set reserved, so a body that runs past it has spent the budget.
type admission struct {
	grant       *grant
	key         string
	reserved    int64
	budgetBound bool
}

// admit checks token for provider and reserves budget for one request with
// the declared body length (-1 when unknown). It returns the HTTP status and
// message of a refusal, or 0.
func (gw *Gateway) admit(token string, provider Provider, contentLength int64) (*admission, int, string) {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	id, entry := gw.lookupLocked(token)
	if entry == nil {
		return nil, http.StatusUnauthorized, msgInvalidToken
	}
	if !time.Now().Before(entry.expiresAt) {
		gw.dropLocked(id, entry)
		return nil, http.StatusUnauthorized, msgInvalidToken
	}
	// A tunnel grant has no key to send, so it never opens a route.
	if entry.tunnel || !entry.providers[provider] {
		return &admission{grant: entry}, http.StatusUnauthorized, msgInvalidToken
	}
	if contentLength > gw.maxBody {
		return &admission{grant: entry}, http.StatusRequestEntityTooLarge, msgTooLarge
	}
	if entry.requestsLeft <= 0 || contentLength > entry.bytesLeft || (contentLength < 0 && entry.bytesLeft <= 0) {
		return &admission{grant: entry}, http.StatusTooManyRequests, msgBudget
	}
	// A declared length is reserved exactly, so concurrent requests do not
	// starve each other; a body of unknown length may use what is left, up
	// to the body cap.
	reserved, budgetBound := contentLength, false
	if reserved < 0 {
		reserved, budgetBound = min(gw.maxBody, entry.bytesLeft), entry.bytesLeft <= gw.maxBody
	}
	entry.requestsLeft--
	entry.bytesLeft -= reserved
	entry.inFlight++
	return &admission{grant: entry, key: entry.keys[provider], reserved: reserved, budgetBound: budgetBound}, 0, ""
}

// settle ends a request and returns the reserved bytes it did not use. reading
// is the size of a body read still going on. It counts as used once the grant
// has ended, because what is left may then go to the attempt's next grant.
func (gw *Gateway) settle(a *admission, used, reading int64) {
	gw.mu.Lock()
	defer gw.mu.Unlock()
	if a.grant.ctx.Err() != nil {
		used += reading
	}
	a.grant.bytesLeft += a.reserved - min(used, a.reserved)
	a.grant.settledLocked()
}

// settledLocked records that one admitted request or tunnel has ended.
func (g *grant) settledLocked() {
	g.inFlight--
	if g.inFlight == 0 && g.idle != nil {
		close(g.idle)
		g.idle = nil
	}
}

const (
	msgInvalidToken = "gateway token is not valid"
	msgNotFound     = "this model API path is not available through the gateway"
	msgMethod       = "this method is not available through the gateway"
	msgUpgrade      = "protocol upgrades are not available through the gateway"
	msgTooLarge     = "request body is larger than the gateway allows"
	msgBudget       = "the attempt's model request budget is used up"
	msgTimeout      = "the model request timed out"
	msgUpstream     = "the gateway could not reach the model provider"
	msgUpstreamAuth = "the model provider refused the gateway's credentials"
)

// route returns the provider and upstream path for an allowlisted request.
func (gw *Gateway) route(r *http.Request) (Provider, upstream, string, bool) {
	name, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	provider := Provider(name)
	up, configured := gw.upstreams[provider]
	if !ok || !configured || !up.spec.paths["/"+rest] && (up.spec.pathPattern == nil || !up.spec.pathPattern.MatchString("/"+rest)) {
		return "", upstream{}, "", false
	}
	return provider, up, "/" + rest, true
}

// clientToken reads the token from where the provider SDKs send their key.
func clientToken(h http.Header) string {
	if key := cmp.Or(h.Get("X-Api-Key"), h.Get("X-Goog-Api-Key")); key != "" {
		return key
	}
	auth := h.Get("Authorization")
	if len(auth) > len("Bearer ") && strings.EqualFold(auth[:len("Bearer ")], "Bearer ") {
		return auth[len("Bearer "):]
	}
	return ""
}

func (gw *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A tunnel request names host:port; a CONNECT to a path is a route
	// request with a method routes refuse.
	if r.Method == http.MethodConnect && !strings.HasPrefix(r.RequestURI, "/") {
		gw.serveTunnel(w, r)
		return
	}
	start := time.Now()
	entry := logEntry{method: r.Method}
	defer func() { gw.log.Print(entry.String(time.Since(start))) }()

	provider, up, upstreamPath, ok := gw.route(r)
	if !ok {
		entry.status = writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	entry.provider, entry.path = provider, upstreamPath
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		entry.status = writeError(w, http.StatusMethodNotAllowed, msgMethod)
		return
	}
	if r.Header.Get("Upgrade") != "" {
		entry.status = writeError(w, http.StatusBadRequest, msgUpgrade)
		return
	}
	admitted, status, message := gw.admit(clientToken(r.Header), provider, r.ContentLength)
	if admitted != nil {
		entry.job, entry.generation = admitted.grant.jobID, admitted.grant.generation
	}
	if status != 0 {
		entry.status = writeError(w, status, message)
		return
	}
	body := &countingReader{r: http.MaxBytesReader(w, r.Body, admitted.reserved)}
	defer func() {
		var reading int64
		entry.requestBytes, reading = body.finish()
		gw.settle(admitted, entry.requestBytes, reading)
	}()

	ctx, cancel := context.WithTimeout(r.Context(), gw.requestTimeout)
	defer cancel()
	stop := context.AfterFunc(admitted.grant.ctx, cancel)
	defer stop()
	out := r.WithContext(ctx)
	out.Body = body

	rw := &countingWriter{ResponseWriter: w}
	defer func() {
		entry.status = cmp.Or(rw.status, http.StatusOK)
		entry.responseBytes = rw.n
	}()
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			query := pr.In.URL.RawQuery
			if up.spec.query != nil {
				in, kept := pr.In.URL.Query(), url.Values{}
				for _, name := range up.spec.query {
					if values, ok := in[name]; ok {
						kept[name] = values
					}
				}
				query = kept.Encode()
			}
			pr.Out.URL = &url.URL{Scheme: up.base.Scheme, Host: up.base.Host, Path: up.base.Path + upstreamPath, RawQuery: query}
			pr.Out.Host = ""
			for _, name := range clientCredentialHeaders {
				pr.Out.Header.Del(name)
			}
			up.spec.authorize(pr.Out.Header, admitted.key)
		},
		Transport:     gw.transport,
		FlushInterval: -1,
		ErrorLog:      log.New(io.Discard, "", 0),
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
				// Providers echo part of a rejected key in the error body.
				resp.Body.Close()
				replaceBody(resp, errorBody(msgUpstreamAuth))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			var tooLarge *http.MaxBytesError
			switch {
			case errors.As(err, &tooLarge) && admitted.budgetBound:
				writeError(w, http.StatusTooManyRequests, msgBudget)
			case errors.As(err, &tooLarge):
				writeError(w, http.StatusRequestEntityTooLarge, msgTooLarge)
			case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
				writeError(w, http.StatusGatewayTimeout, msgTimeout)
			default:
				writeError(w, http.StatusBadGateway, msgUpstream)
			}
		},
	}
	proxy.ServeHTTP(rw, out)
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func errorBody(message string) []byte {
	data, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "gateway_error", "message": message}})
	return data
}

func replaceBody(resp *http.Response, body []byte) {
	resp.Body = io.NopCloser(strings.NewReader(string(body)))
	resp.ContentLength = int64(len(body))
	resp.TransferEncoding = nil
	for _, name := range []string{"Content-Encoding", "Content-Length", "Content-Type"} {
		resp.Header.Del(name)
	}
	resp.Header.Set("Content-Type", "application/json")
}

func writeError(w http.ResponseWriter, status int, message string) int {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(errorBody(message))
	return status
}

// logEntry is the one line logged per request. It never holds the token or
// the key, and the path is logged only once it matched the allowlist.
type logEntry struct {
	job                         string
	generation                  int64
	provider                    Provider
	method, path                string
	status                      int
	requestBytes, responseBytes int64
}

func (e logEntry) String(elapsed time.Duration) string {
	job := "job=- generation=-"
	if e.job != "" {
		job = fmt.Sprintf("job=%s generation=%d", e.job, e.generation)
	}
	return fmt.Sprintf("model gateway: %s provider=%s method=%q path=%s status=%d request_bytes=%d response_bytes=%d duration=%s",
		job, cmp.Or(string(e.provider), "-"), e.method, cmp.Or(e.path, "-"), e.status, e.requestBytes, e.responseBytes, elapsed.Round(time.Millisecond))
}

// countingReader counts request body bytes. The transport may still be
// reading the body after the response is done, so finish stops further reads
// and returns the count settled against the budget, and the size of a read
// that is still going on, whose bytes the count may lack.
type countingReader struct {
	r        io.ReadCloser
	n        atomic.Int64
	reading  atomic.Int64
	finished atomic.Bool
}

var errBodyFinished = errors.New("gateway: request already finished")

func (c *countingReader) Read(p []byte) (int, error) {
	// Set before finished is checked and cleared after n is added, so finish
	// sees every byte in one or the other.
	c.reading.Store(int64(len(p)))
	defer c.reading.Store(0)
	if c.finished.Load() {
		return 0, errBodyFinished
	}
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

func (c *countingReader) finish() (n, reading int64) {
	c.finished.Store(true)
	reading = c.reading.Load()
	return c.n.Load(), reading
}

func (c *countingReader) Close() error { return c.r.Close() }

// countingWriter records the status and response bytes. Unwrap keeps
// ReverseProxy's per-write flushing working through it.
type countingWriter struct {
	http.ResponseWriter
	status int
	n      int64
}

func (c *countingWriter) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
	c.ResponseWriter.WriteHeader(status)
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	n, err := c.ResponseWriter.Write(p)
	c.n += int64(n)
	return n, err
}

func (c *countingWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// Server returns an http.Server for the gateway with header, idle, and header
// size limits set. Request bodies and responses are bounded by the gateway's
// own body cap and request timeout.
func (gw *Gateway) Server() *http.Server {
	return &http.Server{
		Handler:           gw,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
}
