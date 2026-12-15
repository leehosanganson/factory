package webresearch

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// publicTestAddress stands in for a public web server. The test dialer sends
// connections to it to a local fake server, so no test reaches the network.
const publicTestAddress = "93.184.216.34"

// fakeWeb resolves names from a table and records every address dialed.
type fakeWeb struct {
	mu      sync.Mutex
	server  *httptest.Server
	answers map[string][][]netip.Addr // host -> answers, one per lookup; the last repeats
	lookups map[string]int
	dialed  []string
}

func newFakeWeb(t *testing.T, handler http.Handler) *fakeWeb {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return &fakeWeb{server: server, answers: map[string][][]netip.Addr{}, lookups: map[string]int{}}
}

func (w *fakeWeb) answer(host string, answers ...string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var addrs []netip.Addr
	for _, text := range answers {
		addrs = append(addrs, netip.MustParseAddr(text))
	}
	w.answers[host] = append(w.answers[host], addrs)
}

func (w *fakeWeb) resolve(_ context.Context, host string) ([]netip.Addr, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	answers, ok := w.answers[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	index := min(w.lookups[host], len(answers)-1)
	w.lookups[host]++
	return answers[index], nil
}

func (w *fakeWeb) dial(ctx context.Context, network, address string) (net.Conn, error) {
	w.mu.Lock()
	w.dialed = append(w.dialed, address)
	w.mu.Unlock()
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != publicTestAddress {
		return nil, fmt.Errorf("test dialer refuses %s", address)
	}
	return (&net.Dialer{}).DialContext(ctx, network, w.server.Listener.Addr().String())
}

func (w *fakeWeb) dialedAddresses() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.dialed...)
}

func (w *fakeWeb) fetcher(timeout time.Duration) *fetcher {
	return newFetcher(w.resolve, w.dial, timeout)
}

func TestFetchReadsAPublicPageWithFixedHeadersAndNoCookies(t *testing.T) {
	var seen http.Header
	web := newFakeWeb(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.SetCookie(w, &http.Cookie{Name: "session", Value: "abc"})
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/page":
			seen = r.Header.Clone()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, "<html><head><title>Fake page</title></head><body><p>Hello web.</p></body></html>")
		}
	}))
	web.answer("pages.example", publicTestAddress)
	page, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://pages.example/start")
	if err != nil {
		t.Fatalf("fetch error = %v", err)
	}
	if page.URL != "http://pages.example/page" || page.Title != "Fake page" || page.Text != "Fake page\nHello web." {
		t.Fatalf("page = %+v", page)
	}
	if seen.Get("User-Agent") != "Factory web research" || seen.Get("Cookie") != "" {
		t.Fatalf("headers = %v; want the fixed User-Agent and no cookie", seen)
	}
}

func TestFetchRefusesHostsThatResolveInsideTheNetwork(t *testing.T) {
	for _, address := range []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.9", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0",
		"224.0.0.1", "::1", "fe80::1", "fc00::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1", "64:ff9b::a00:1",
	} {
		t.Run(address, func(t *testing.T) {
			web := newFakeWeb(t, http.NotFoundHandler())
			web.answer("inside.example", address)
			_, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://inside.example/")
			if !errors.Is(err, errPageAddress) {
				t.Fatalf("fetch error = %v, want %v", err, errPageAddress)
			}
			if dialed := web.dialedAddresses(); len(dialed) != 0 {
				t.Fatalf("dialed %v; want no connection", dialed)
			}
		})
	}
}

func TestFetchRefusesAMixedAnswer(t *testing.T) {
	web := newFakeWeb(t, http.NotFoundHandler())
	web.answer("mixed.example", publicTestAddress, "10.0.0.1")
	if _, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://mixed.example/"); !errors.Is(err, errPageAddress) {
		t.Fatalf("fetch error = %v, want %v", err, errPageAddress)
	}
	if dialed := web.dialedAddresses(); len(dialed) != 0 {
		t.Fatalf("dialed %v; want no connection", dialed)
	}
}

func TestFetchRefusesLinksThatAreNotPlainWebAddresses(t *testing.T) {
	web := newFakeWeb(t, http.NotFoundHandler())
	web.answer("pages.example", publicTestAddress)
	for _, link := range []string{
		"http://127.0.0.1/", "http://[::1]/", "http://[::ffff:127.0.0.1]/", "http://10.0.0.1/", "https://93.184.216.34/",
		"http://user:secret@pages.example/", "http://pages.example:8080/", "http://pages.example:22/",
		"ftp://pages.example/", "file:///etc/passwd", "gopher://pages.example/", "javascript:alert(1)", "//pages.example/", "http:///nohost",
	} {
		if _, err := web.fetcher(2*time.Second).fetch(context.Background(), link); !errors.Is(err, errPageURL) {
			t.Errorf("fetch(%q) error = %v, want %v", link, err, errPageURL)
		}
	}
	if dialed := web.dialedAddresses(); len(dialed) != 0 {
		t.Fatalf("dialed %v; want no connection", dialed)
	}
}

func TestFetchChecksTheAddressAgainWhenDNSChanges(t *testing.T) {
	nextHit := false
	web := newFakeWeb(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/next" {
			nextHit = true
		}
		http.Redirect(w, r, "/next", http.StatusFound)
	}))
	// The first lookup is public; every later lookup rebinds to loopback.
	web.answer("rebind.example", publicTestAddress)
	web.answer("rebind.example", "127.0.0.1")
	_, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://rebind.example/start")
	if !errors.Is(err, errPageAddress) {
		t.Fatalf("fetch error = %v, want %v", err, errPageAddress)
	}
	if nextHit {
		t.Fatal("the redirect reached the server after the host rebound to loopback")
	}
	if dialed := web.dialedAddresses(); len(dialed) != 1 || dialed[0] != publicTestAddress+":80" {
		t.Fatalf("dialed %v; want only the first public address", dialed)
	}
}

func TestFetchRefusesARedirectInsideTheNetwork(t *testing.T) {
	for name, target := range map[string]string{
		"private host":      "http://internal.example/admin",
		"loopback literal":  "http://127.0.0.1/admin",
		"metadata literal":  "http://169.254.169.254/latest/meta-data/",
		"non-default port":  "http://pages.example:2375/",
		"non-web scheme":    "file:///etc/passwd",
		"user in redirect":  "http://user:pw@pages.example/",
		"mapped v6 literal": "http://[::ffff:10.0.0.1]/",
	} {
		t.Run(name, func(t *testing.T) {
			web := newFakeWeb(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", target)
				w.WriteHeader(http.StatusFound)
			}))
			web.answer("pages.example", publicTestAddress)
			web.answer("internal.example", "10.0.0.7")
			_, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://pages.example/start")
			if err == nil {
				t.Fatal("fetch followed a redirect inside the network")
			}
			if !errors.Is(err, errPageAddress) && !errors.Is(err, errPageURL) && !errors.Is(err, errPageFetch) {
				t.Fatalf("fetch error = %v", err)
			}
			for _, address := range web.dialedAddresses() {
				if address != publicTestAddress+":80" {
					t.Fatalf("dialed %s", address)
				}
			}
		})
	}
}

func TestFetchFollowsAtMostThreeRedirects(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var step int
		fmt.Sscanf(r.URL.Path, "/hop/%d", &step)
		if step > 0 {
			http.Redirect(w, r, fmt.Sprintf("/hop/%d", step-1), http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "arrived")
	})
	web := newFakeWeb(t, handler)
	web.answer("pages.example", publicTestAddress)
	page, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://pages.example/hop/3")
	if err != nil || page.Text != "arrived" {
		t.Fatalf("three redirects: page=%+v err=%v", page, err)
	}
	if _, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://pages.example/hop/4"); !errors.Is(err, errPageRedirects) {
		t.Fatalf("four redirects: error = %v, want %v", err, errPageRedirects)
	}
}

func TestFetchRefusesBodiesOverTheLimit(t *testing.T) {
	big := strings.Repeat("a", maxBodyBytes+1)
	var bomb bytes.Buffer
	zipper := gzip.NewWriter(&bomb)
	zeros := make([]byte, 1<<20)
	for range 16 {
		zipper.Write(zeros)
	}
	zipper.Close()
	var smallZip bytes.Buffer
	zipper = gzip.NewWriter(&smallZip)
	fmt.Fprint(zipper, "<p>Packed page.</p>")
	zipper.Close()
	web := newFakeWeb(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/declared":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", fmt.Sprint(len(big)))
			fmt.Fprint(w, big)
		case "/streamed":
			w.Header().Set("Content-Type", "text/plain")
			w.(http.Flusher).Flush()
			fmt.Fprint(w, big)
		case "/bomb":
			if r.Header.Get("Accept-Encoding") != "gzip" {
				t.Errorf("Accept-Encoding = %q", r.Header.Get("Accept-Encoding"))
			}
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(bomb.Bytes())
		case "/packed":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "gzip")
			w.Write(smallZip.Bytes())
		}
	}))
	web.answer("pages.example", publicTestAddress)
	if bomb.Len() > maxBodyBytes {
		t.Fatalf("the gzip bomb is %d bytes; it must be small on the wire", bomb.Len())
	}
	for _, path := range []string{"/declared", "/streamed", "/bomb"} {
		if _, err := web.fetcher(5*time.Second).fetch(context.Background(), "http://pages.example"+path); !errors.Is(err, errPageTooLarge) {
			t.Errorf("fetch(%s) error = %v, want %v", path, err, errPageTooLarge)
		}
	}
	page, err := web.fetcher(5*time.Second).fetch(context.Background(), "http://pages.example/packed")
	if err != nil || page.Text != "Packed page." {
		t.Fatalf("gzip page = %+v, err = %v", page, err)
	}
}

func TestFetchStopsASlowBody(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	web := newFakeWeb(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "first part")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	web.answer("pages.example", publicTestAddress)
	started := time.Now()
	_, err := web.fetcher(300*time.Millisecond).fetch(context.Background(), "http://pages.example/slow")
	if !errors.Is(err, errPageFetch) {
		t.Fatalf("fetch error = %v, want %v", err, errPageFetch)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("the slow page took %s to give up", elapsed)
	}
}

func TestFetchRefusesWrongTypesAndStatuses(t *testing.T) {
	web := newFakeWeb(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json":
			w.Header().Set("Content-Type", "application/json")
		case "/image":
			w.Header().Set("Content-Type", "image/png")
		case "/none":
			w.Header()["Content-Type"] = nil
		case "/brotli":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Encoding", "br")
		case "/missing":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
		case "/xhtml":
			w.Header().Set("Content-Type", "application/xhtml+xml; charset=utf-8")
			fmt.Fprint(w, `<html xmlns="http://www.w3.org/1999/xhtml"><body><p>XHTML text</p></body></html>`)
			return
		}
		fmt.Fprint(w, "body")
	}))
	web.answer("pages.example", publicTestAddress)
	for path, want := range map[string]error{"/json": errPageType, "/image": errPageType, "/none": errPageType, "/brotli": errPageType, "/missing": errPageStatus} {
		if _, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://pages.example"+path); !errors.Is(err, want) {
			t.Errorf("fetch(%s) error = %v, want %v", path, err, want)
		}
	}
	page, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://pages.example/xhtml")
	if err != nil || page.Text != "XHTML text" {
		t.Fatalf("xhtml page = %+v, err = %v", page, err)
	}
}

func TestFetchErrorsNameNoLinkOrHost(t *testing.T) {
	web := newFakeWeb(t, http.NotFoundHandler())
	web.answer("secret-host.example", "10.0.0.1")
	_, err := web.fetcher(2*time.Second).fetch(context.Background(), "http://secret-host.example/private/path")
	if err == nil || strings.Contains(err.Error(), "secret-host") || strings.Contains(err.Error(), "private/path") {
		t.Fatalf("fetch error = %v; want a fixed message", err)
	}
}

func TestPublicDialControlChecksTheConnectedAddress(t *testing.T) {
	for address, allowed := range map[string]bool{
		"93.184.216.34:443": true, "93.184.216.34:80": true, "93.184.216.34:8080": false,
		"127.0.0.1:80": false, "10.0.0.1:443": false, "[::ffff:127.0.0.1]:80": false, "[fe80::1]:443": false, "100.64.1.1:80": false, "not-an-address": false,
	} {
		if err := publicDialControl("tcp", address, nil); (err == nil) != allowed {
			t.Errorf("publicDialControl(%s) = %v, want allowed=%t", address, err, allowed)
		}
	}
}
