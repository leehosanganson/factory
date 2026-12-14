package gateway_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
)

const (
	anthropicKey = "sk-ant-real-key-0123456789"
	openAIKey    = "sk-openai-real-key-9876543210"
)

// seen is what a fake upstream recorded about one request.
type seen struct {
	Method string
	Path   string
	Query  string
	Host   string
	Header http.Header
	Body   string
}

type fakeUpstream struct {
	*httptest.Server
	mu       sync.Mutex
	requests []seen
}

func (u *fakeUpstream) last(t *testing.T) seen {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.requests) == 0 {
		t.Fatal("upstream received no request")
	}
	return u.requests[len(u.requests)-1]
}

func (u *fakeUpstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.requests)
}

// newUpstream records each request, then hands it to reply, or answers 200
// with a small JSON body when reply is nil.
func newUpstream(t *testing.T, reply http.HandlerFunc) *fakeUpstream {
	t.Helper()
	u := &fakeUpstream{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		u.mu.Lock()
		u.requests = append(u.requests, seen{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Host: r.Host, Header: r.Header.Clone(), Body: string(body)})
		u.mu.Unlock()
		if reply != nil {
			reply(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	}))
	t.Cleanup(u.Close)
	return u
}

type setup struct {
	gw        *gateway.Gateway
	server    *httptest.Server
	anthropic *fakeUpstream
	openai    *fakeUpstream
	logs      *syncBuffer
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newSetup(t *testing.T, cfg gateway.Config, anthropicReply http.HandlerFunc) *setup {
	t.Helper()
	s := &setup{anthropic: newUpstream(t, anthropicReply), openai: newUpstream(t, nil), logs: &syncBuffer{}}
	cfg.Upstreams = map[gateway.Provider]gateway.Upstream{
		gateway.Anthropic: {BaseURL: s.anthropic.URL, Key: anthropicKey},
		gateway.OpenAI:    {BaseURL: s.openai.URL + "/compat/", Key: openAIKey},
	}
	cfg.Logger = log.New(s.logs, "", 0)
	gw, err := gateway.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.gw = gw
	s.server = httptest.NewServer(gw)
	t.Cleanup(s.server.Close)
	return s
}

func grant(providers ...gateway.Provider) gateway.Grant {
	return gateway.Grant{JobID: "job-7", Generation: 3, Providers: providers, ExpiresAt: time.Now().Add(time.Hour), MaxRequests: 100, MaxRequestBytes: 1 << 20}
}

func (s *setup) issue(t *testing.T, g gateway.Grant) string {
	t.Helper()
	token, err := s.gw.Issue(g)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	return token
}

func (s *setup) post(t *testing.T, path, token, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Api-Key", token)
	req.Header.Set("Content-Type", "application/json")
	return do(t, req)
}

func do(t *testing.T, req *http.Request) *http.Response {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func readAll(t *testing.T, resp *http.Response) string {
	t.Helper()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func wantStatus(t *testing.T, resp *http.Response, want int) string {
	t.Helper()
	body := readAll(t, resp)
	if resp.StatusCode != want {
		t.Fatalf("status = %d, want %d; body %q", resp.StatusCode, want, body)
	}
	return body
}

func TestForwardsWithRealKeyAndStripsClientCredentials(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	token := s.issue(t, grant(gateway.Anthropic))
	req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/anthropic/v1/messages?beta=true", strings.NewReader(`{"model":"m"}`))
	req.Host = "evil.example"
	req.Header.Set("X-Api-Key", token)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Proxy-Authorization", "Basic abc")
	req.Header.Set("Cookie", "session=1")
	req.Header.Set("Forwarded", "for=10.0.0.1")
	req.Header.Set("X-Real-Ip", "10.0.0.1")
	req.Header.Set("Connection", "X-Hop")
	req.Header.Set("X-Hop", "drop me")
	req.Header.Set("Anthropic-Version", "2023-06-01")
	if body := wantStatus(t, do(t, req), http.StatusOK); body != `{"ok":true}` {
		t.Fatalf("body = %q", body)
	}
	got := s.anthropic.last(t)
	if got.Method != http.MethodPost || got.Path != "/v1/messages" || got.Query != "beta=true" || got.Body != `{"model":"m"}` {
		t.Fatalf("upstream saw %+v", got)
	}
	if got.Host != strings.TrimPrefix(s.anthropic.URL, "http://") {
		t.Errorf("upstream Host = %q, want the upstream's own host", got.Host)
	}
	if v := got.Header.Values("X-Api-Key"); len(v) != 1 || v[0] != anthropicKey {
		t.Errorf("upstream X-Api-Key = %q, want only the real key", v)
	}
	for _, name := range []string{"Authorization", "Proxy-Authorization", "Cookie", "Forwarded", "X-Real-Ip", "X-Hop", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto"} {
		if v := got.Header.Values(name); len(v) != 0 {
			t.Errorf("upstream received %s: %q", name, v)
		}
	}
	if got.Header.Get("Anthropic-Version") != "2023-06-01" {
		t.Errorf("Anthropic-Version was not forwarded")
	}
}

func TestOpenAIUsesBearerKeyAndUpstreamBasePath(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	token := s.issue(t, grant(gateway.OpenAI))
	req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/openai/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+token)
	wantStatus(t, do(t, req), http.StatusOK)
	got := s.openai.last(t)
	if got.Path != "/compat/v1/responses" {
		t.Errorf("upstream path = %q, want the base path plus the API path", got.Path)
	}
	if v := got.Header.Values("Authorization"); len(v) != 1 || v[0] != "Bearer "+openAIKey {
		t.Errorf("upstream Authorization = %q", v)
	}
	if v := got.Header.Values("X-Api-Key"); len(v) != 0 {
		t.Errorf("upstream X-Api-Key = %q", v)
	}
}

func TestRefusesUnknownExpiredRevokedAndWrongProviderTokens(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	valid := s.issue(t, grant(gateway.Anthropic))
	short := grant(gateway.Anthropic)
	short.ExpiresAt = time.Now().Add(30 * time.Millisecond)
	expired := s.issue(t, short)
	revoked := s.issue(t, grant(gateway.Anthropic))
	s.gw.Revoke(revoked)
	time.Sleep(60 * time.Millisecond)

	tampered := valid[:len(valid)-1] + string("0123456789abcdef"[(strings.IndexByte("0123456789abcdef", valid[len(valid)-1])+1)%16])
	for name, token := range map[string]string{
		"missing":  "",
		"garbage":  "not-a-token",
		"tampered": tampered,
		"real key": anthropicKey,
		"expired":  expired,
		"revoked":  revoked,
	} {
		resp := s.post(t, "/anthropic/v1/messages", token, `{}`)
		body := wantStatus(t, resp, http.StatusUnauthorized)
		if !strings.Contains(body, "not valid") {
			t.Errorf("%s: body %q is not the generic refusal", name, body)
		}
	}
	// A token for one provider does not open another.
	req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/openai/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+valid)
	wantStatus(t, do(t, req), http.StatusUnauthorized)
	if n := s.anthropic.count() + s.openai.count(); n != 0 {
		t.Fatalf("upstreams received %d refused requests", n)
	}
	wantStatus(t, s.post(t, "/anthropic/v1/messages", valid, `{}`), http.StatusOK)
}

func TestRefusesPathsAndMethodsOutsideTheAllowlist(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	token := s.issue(t, grant(gateway.Anthropic, gateway.OpenAI))
	for _, path := range []string{
		"/",
		"/anthropic",
		"/anthropic/v1/complete",
		"/anthropic/v1/messages/batches",
		"/anthropic/v1/messages/",
		"/anthropic//v1/messages",
		"/anthropic/v1/../v1/messages",
		"/anthropic/v1/files",
		"/openai/v1/files",
		"/openai/v1/responses/../files",
		"/openai/v1/messages",
		"/gemini/v1beta/models",
		"/http://evil.example/v1/messages",
	} {
		resp := s.post(t, path, token, `{}`)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("POST %s = %d, want 404", path, resp.StatusCode)
		}
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodPatch, "CONNECT"} {
		req, _ := http.NewRequest(method, s.server.URL+"/anthropic/v1/messages", nil)
		req.Header.Set("X-Api-Key", token)
		if resp := do(t, req); resp.StatusCode != http.StatusMethodNotAllowed && resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s = %d, want 405", method, resp.StatusCode)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, s.server.URL+"/anthropic/v1/messages", nil)
	req.Header.Set("X-Api-Key", token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	if resp := do(t, req); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("upgrade request = %d, want 400", resp.StatusCode)
	}
	if n := s.anthropic.count() + s.openai.count(); n != 0 {
		t.Fatalf("upstreams received %d refused requests", n)
	}
	req, _ = http.NewRequest(http.MethodGet, s.server.URL+"/openai/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	wantStatus(t, do(t, req), http.StatusOK)
}

func TestRequestBudgetIsExhausted(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	g := grant(gateway.Anthropic)
	g.MaxRequests = 2
	token := s.issue(t, g)
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, `{}`), http.StatusOK)
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, `{}`), http.StatusOK)
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, `{}`), http.StatusTooManyRequests)
	if s.anthropic.count() != 2 {
		t.Fatalf("upstream received %d requests, want 2", s.anthropic.count())
	}
}

func TestByteBudgetCountsRequestBodies(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	g := grant(gateway.Anthropic)
	g.MaxRequestBytes = 1000
	token := s.issue(t, g)
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, strings.Repeat("a", 600)), http.StatusOK)
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, strings.Repeat("b", 600)), http.StatusTooManyRequests)
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, strings.Repeat("c", 300)), http.StatusOK)
	// A body of unknown length is cut where the budget runs out.
	req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/anthropic/v1/messages", io.NopCloser(strings.NewReader(strings.Repeat("d", 200))))
	req.Header.Set("X-Api-Key", token)
	wantStatus(t, do(t, req), http.StatusTooManyRequests)
	if s.anthropic.count() > 3 {
		t.Fatalf("upstream received %d requests", s.anthropic.count())
	}
}

func TestSpentByteBudgetIsTooManyRequestsEvenAtTheBodyCap(t *testing.T) {
	s := newSetup(t, gateway.Config{MaxBodyBytes: 1024}, nil)
	g := grant(gateway.Anthropic)
	g.MaxRequestBytes = 1024
	token := s.issue(t, g)
	// The budget left equals the body cap, so a body of unknown length that
	// runs past it has spent the budget.
	req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/anthropic/v1/messages", io.NopCloser(strings.NewReader(strings.Repeat("a", 2048))))
	req.Header.Set("X-Api-Key", token)
	wantStatus(t, do(t, req), http.StatusTooManyRequests)
}

func TestBodyCapRefusesLargeRequests(t *testing.T) {
	s := newSetup(t, gateway.Config{MaxBodyBytes: 1024}, nil)
	token := s.issue(t, grant(gateway.Anthropic))
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, strings.Repeat("a", 2048)), http.StatusRequestEntityTooLarge)
	if s.anthropic.count() != 0 {
		t.Fatalf("upstream received a request over the declared cap")
	}
	req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/anthropic/v1/messages", io.NopCloser(strings.NewReader(strings.Repeat("a", 2048))))
	req.Header.Set("X-Api-Key", token)
	wantStatus(t, do(t, req), http.StatusRequestEntityTooLarge)
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, strings.Repeat("a", 1024)), http.StatusOK)
}

func TestRequestTimeoutStopsAHungUpstream(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s := newSetup(t, gateway.Config{RequestTimeout: 200 * time.Millisecond}, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	token := s.issue(t, grant(gateway.Anthropic))
	start := time.Now()
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, `{}`), http.StatusGatewayTimeout)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestRequestTimeoutCutsALongStream(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	s := newSetup(t, gateway.Config{RequestTimeout: 300 * time.Millisecond}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	token := s.issue(t, grant(gateway.Anthropic))
	resp := s.post(t, "/anthropic/v1/messages", token, `{}`)
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(resp.Body)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("stream ended cleanly; want it cut by the timeout")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stream was not cut by the request timeout")
	}
}

func TestStreamsServerSentEventsAsTheyArrive(t *testing.T) {
	release := make(chan struct{})
	s := newSetup(t, gateway.Config{}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: one\ndata: 1\n\n")
		w.(http.Flusher).Flush()
		// The second event is sent only after the client has read the first,
		// so a gateway that buffers the response would never deliver it.
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			return
		}
		fmt.Fprint(w, "event: two\ndata: 2\n\n")
	})
	token := s.issue(t, grant(gateway.Anthropic))
	resp := s.post(t, "/anthropic/v1/messages", token, `{"stream":true}`)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d, Content-Type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	reader := bufio.NewReader(resp.Body)
	first := make(chan string, 1)
	go func() {
		var event strings.Builder
		for {
			line, err := reader.ReadString('\n')
			event.WriteString(line)
			if err != nil || line == "\n" {
				first <- event.String()
				return
			}
		}
	}()
	select {
	case event := <-first:
		if event != "event: one\ndata: 1\n\n" {
			t.Fatalf("first event = %q", event)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first event was not flushed to the client before the stream ended")
	}
	close(release)
	rest, err := io.ReadAll(reader)
	if err != nil || string(rest) != "event: two\ndata: 2\n\n" {
		t.Fatalf("rest = %q, %v", rest, err)
	}
}

func TestRevokeStopsAnInFlightStream(t *testing.T) {
	s := newSetup(t, gateway.Config{}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	token := s.issue(t, grant(gateway.Anthropic))
	resp := s.post(t, "/anthropic/v1/messages", token, `{}`)
	reader := bufio.NewReader(resp.Body)
	if line, err := reader.ReadString('\n'); err != nil || line != "data: first\n" {
		t.Fatalf("first line = %q, %v", line, err)
	}
	s.gw.Revoke(token)
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(reader)
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("revoke did not stop the stream")
	}
	wantStatus(t, s.post(t, "/anthropic/v1/messages", token, `{}`), http.StatusUnauthorized)
}

func TestNeverExposesTokenOrKeyInLogsOrErrors(t *testing.T) {
	s := newSetup(t, gateway.Config{MaxBodyBytes: 64}, func(w http.ResponseWriter, r *http.Request) {
		// Providers echo part of a rejected key; the gateway must not pass that on.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"error":{"message":"Incorrect API key provided: %s"}}`, r.Header.Get("X-Api-Key"))
	})
	g := grant(gateway.Anthropic)
	g.MaxRequests = 3
	token := s.issue(t, g)
	var bodies []string
	collect := func(resp *http.Response) {
		bodies = append(bodies, readAll(t, resp))
		for _, values := range resp.Header {
			bodies = append(bodies, strings.Join(values, " "))
		}
	}
	resp := s.post(t, "/anthropic/v1/messages", token, `{}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("upstream refusal status = %d, want 401 passed through", resp.StatusCode)
	}
	collect(resp)
	collect(s.post(t, "/anthropic/v1/messages", token, strings.Repeat("x", 100)))
	collect(s.post(t, "/anthropic/v1/messages", token+"0", `{}`))
	collect(s.post(t, "/anthropic/v1/nope", token, `{}`))
	collect(s.post(t, "/anthropic/v1/messages", anthropicKey, `{}`))
	collect(s.post(t, "/anthropic/v1/messages", token, `{}`))
	collect(s.post(t, "/anthropic/v1/messages", token, `{}`))
	s.gw.Revoke(token)
	collect(s.post(t, "/anthropic/v1/messages", token, `{}`))

	logs := s.logs.String()
	if !strings.Contains(logs, "job=job-7 generation=3") || !strings.Contains(logs, "status=401") {
		t.Errorf("logs lack the job, generation and status:\n%s", logs)
	}
	secrets := []string{token, token[len(token)-16:], anthropicKey, anthropicKey[len(anthropicKey)-10:], openAIKey}
	for _, secret := range secrets {
		if strings.Contains(logs, secret) {
			t.Errorf("logs contain a secret %q:\n%s", secret, logs)
		}
		for _, body := range bodies {
			if strings.Contains(body, secret) {
				t.Errorf("a response contains a secret %q: %q", secret, body)
			}
		}
	}
	if _, err := gateway.New(gateway.Config{Upstreams: map[gateway.Provider]gateway.Upstream{gateway.Anthropic: {BaseURL: "http://example.com", Key: anthropicKey}}}); err == nil || strings.Contains(err.Error(), anthropicKey) {
		t.Errorf("New with a plain-http remote upstream = %v; want an error without the key", err)
	}
}

func TestConcurrentRequestsShareOneBudget(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	g := grant(gateway.Anthropic)
	g.MaxRequests = 20
	token := s.issue(t, g)
	var ok, limited atomic.Int32
	var wg sync.WaitGroup
	for i := range 60 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Other attempts come and go while this one runs.
			other, err := s.gw.Issue(grant(gateway.OpenAI))
			if err != nil {
				t.Error(err)
				return
			}
			defer s.gw.Revoke(other)
			req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/anthropic/v1/messages", strings.NewReader(fmt.Sprintf(`{"n":%d}`, i)))
			req.Header.Set("X-Api-Key", token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			switch resp.StatusCode {
			case http.StatusOK:
				ok.Add(1)
			case http.StatusTooManyRequests:
				limited.Add(1)
			default:
				t.Errorf("status %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 20 || limited.Load() != 40 || s.anthropic.count() != 20 {
		t.Fatalf("ok=%d limited=%d upstream=%d; want 20, 40, 20", ok.Load(), limited.Load(), s.anthropic.count())
	}
}

func TestIssueRefusesUnboundedOrInvalidGrants(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	for name, mutate := range map[string]func(*gateway.Grant){
		"no providers":     func(g *gateway.Grant) { g.Providers = nil },
		"unknown provider": func(g *gateway.Grant) { g.Providers = []gateway.Provider{"gemini"} },
		"expired":          func(g *gateway.Grant) { g.ExpiresAt = time.Now().Add(-time.Second) },
		"no request limit": func(g *gateway.Grant) { g.MaxRequests = 0 },
		"no byte limit":    func(g *gateway.Grant) { g.MaxRequestBytes = 0 },
		"bad job ID":       func(g *gateway.Grant) { g.JobID = "job 7" },
		"empty job ID":     func(g *gateway.Grant) { g.JobID = "" },
		"bad generation":   func(g *gateway.Grant) { g.Generation = -1 },
	} {
		g := grant(gateway.Anthropic)
		mutate(&g)
		if _, err := s.gw.Issue(g); err == nil {
			t.Errorf("%s: Issue accepted %+v", name, g)
		}
	}
	a, b := s.issue(t, grant(gateway.Anthropic)), s.issue(t, grant(gateway.Anthropic))
	if a == b || len(a) < 40 {
		t.Fatalf("tokens %q and %q are not distinct random tokens", a, b)
	}
}

func TestNewRefusesUnsafeUpstreams(t *testing.T) {
	for name, up := range map[string]gateway.Upstream{
		"no key":           {Key: ""},
		"key with newline": {Key: "sk-1\nX-Evil: 1"},
		"plain http":       {BaseURL: "http://api.example.com", Key: "k"},
		"user info":        {BaseURL: "https://user:pass@api.example.com", Key: "k"},
		"query":            {BaseURL: "https://api.example.com/?x=1", Key: "k"},
		"not a URL":        {BaseURL: "api.example.com", Key: "k"},
	} {
		if _, err := gateway.New(gateway.Config{Upstreams: map[gateway.Provider]gateway.Upstream{gateway.Anthropic: up}}); err == nil {
			t.Errorf("%s: New accepted %+v", name, up)
		}
	}
	for _, cfg := range []gateway.Config{
		{},
		{Upstreams: map[gateway.Provider]gateway.Upstream{"gemini": {Key: "k"}}},
		{Upstreams: map[gateway.Provider]gateway.Upstream{gateway.Anthropic: {Key: "k"}}, MaxBodyBytes: -1},
	} {
		if _, err := gateway.New(cfg); err == nil {
			t.Errorf("New accepted %+v", cfg)
		}
	}
	if _, err := gateway.New(gateway.Config{Upstreams: map[gateway.Provider]gateway.Upstream{gateway.Anthropic: {Key: "k"}, gateway.OpenAI: {BaseURL: "http://127.0.0.1:9", Key: "k"}}}); err != nil {
		t.Errorf("New refused the default upstream or a loopback one: %v", err)
	}
}

func TestErrorsAreJSON(t *testing.T) {
	s := newSetup(t, gateway.Config{}, nil)
	resp := s.post(t, "/anthropic/v1/messages", "", `{}`)
	var body struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.Type != "error" || body.Error.Message == "" || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("error body = %+v, %v, Content-Type %q", body, err, resp.Header.Get("Content-Type"))
	}
}
