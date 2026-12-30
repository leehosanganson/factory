package restweb

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type pictureRoundTrip func(*http.Request) (*http.Response, error)

func (f pictureRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const attachment = "https://github.com/user-attachments/assets/example"

func TestPictureAccess(t *testing.T) {
	h := testWebHandler(t)
	cookie, _ := templateProxySession(t, h)
	for _, signed := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodGet, "/ui/api/picture?url=https://example.org/blocked.png", nil)
		r.Host = "factory.example"
		want := http.StatusUnauthorized
		if signed {
			r.AddCookie(cookie)
			want = http.StatusNotFound
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("signed in %v: got %d, want %d", signed, w.Code, want)
		}
	}
}

func TestPictureBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		original, slots := pictureTransport, pictureReads
		defer func() { pictureTransport, pictureReads = original, slots }()
		pictureReads = make(chan struct{}, cap(slots))
		pictureTransport = &http.Transport{}
		pictureTransport.RegisterProtocol("https", pictureRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("sent credentials to GitHub")
			}
			time.Sleep(time.Second)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(strings.NewReader("\x89PNG\r\n\x1a\n"))}, nil
		}))
		if _, _, err := fetchPicture(t.Context(), "https://raw.githubusercontent.com/example/site/main/private.png?token=example", pictureTransport); err == nil {
			t.Error("accepted a caller-supplied signed URL")
		}
		start := time.Now()
		responses := make(chan *httptest.ResponseRecorder, 20)
		for range 20 {
			go func() {
				r := httptest.NewRequest(http.MethodGet, "/ui/api/picture", nil)
				r.Header.Set("Cookie", "session=test")
				w := httptest.NewRecorder()
				serveRemotePicture(w, r, attachment)
				responses <- w
			}()
		}
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		w := httptest.NewRecorder()
		serveRemotePicture(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/ui/api/picture", nil), attachment)
		if w.Code != 404 || ctx.Err() != context.DeadlineExceeded {
			t.Errorf("queued read returned %d with context error %v", w.Code, ctx.Err())
		}
		for range 20 {
			w := <-responses
			if w.Code != 200 || w.Header().Get("Cache-Control") != "private, max-age=300" {
				t.Errorf("picture returned %d with cache policy %q", w.Code, w.Header().Get("Cache-Control"))
			}
		}
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Errorf("expected five batches of four pictures, took %s", elapsed)
		}
	})
}

func TestPictureAddresses(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "0.0.0.1", "10.1.2.3", "192.168.0.1", "172.16.0.1", "169.254.169.254", "100.64.0.1", "::1", "::ffff:192.168.0.1", "fd00::1", "fe80::1", "64:ff9b::a00:1", "2002:7f00:1::1", "2001:db8::1", "224.0.0.1"} {
		if publicPictureIP(netip.MustParseAddr(address)) {
			t.Errorf("accepted %s", address)
		}
	}
	for _, address := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !publicPictureIP(netip.MustParseAddr(address)) {
			t.Errorf("refused %s", address)
		}
	}
}

func TestPictureRedirects(t *testing.T) {
	for _, link := range []string{"http://raw.githubusercontent.com/a", "https://github.com/login", "https://github.com.example.org/a", "https://127.0.0.1/a", "https://raw.githubusercontent.com:8080/a", "https://user@raw.githubusercontent.com/a", "file:///a"} {
		for _, first := range []string{attachment, link} {
			transport := pictureRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != attachment {
					t.Fatalf("followed %s", link)
				}
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": {link}}, Body: http.NoBody}, nil
			})
			if _, _, err := fetchPicture(t.Context(), first, transport); err == nil {
				t.Errorf("accepted %s", link)
			}
		}
	}
}

func TestPictureResponse(t *testing.T) {
	const png = "\x89PNG\r\n\x1a\n"
	for _, tc := range []struct {
		kind, body string
		status     int
		ok         bool
	}{
		{"image/png", png, 200, true},
		{"image/png", png, 403, false},
		{"text/html", png, 200, false},
		{"image/svg+xml", "<svg/>", 200, false},
		{"image/png", "<svg/>", 200, false},
		{"image/png", png + strings.Repeat("x", pictureLimit), 200, false},
	} {
		transport := pictureRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() == attachment {
				return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://raw.githubusercontent.com/a.png"}}, Body: http.NoBody}, nil
			}
			if r.Referer() != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatal("forwarded private information")
			}
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Content-Type": {tc.kind}}, Body: io.NopCloser(strings.NewReader(tc.body)), ContentLength: -1}, nil
		})
		body, kind, err := fetchPicture(t.Context(), attachment, transport)
		if (err == nil) != tc.ok || tc.ok && (kind != tc.kind || string(body) != tc.body) {
			t.Errorf("%s, %d bytes, status %d: %v", tc.kind, len(tc.body), tc.status, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, _, err := fetchPicture(ctx, attachment, pictureRoundTrip(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	}))
	if err == nil {
		t.Error("accepted a timed out response")
	}
}
