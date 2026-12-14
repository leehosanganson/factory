package gateway_test

import (
	"bufio"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
)

const googleKey = "AIzaSy-real-google-key-0123456789"

// newGoogleSetup is a gateway with only a Google upstream.
func newGoogleSetup(t *testing.T, reply http.HandlerFunc) (*gateway.Gateway, *httptest.Server, *fakeUpstream) {
	t.Helper()
	upstream := newUpstream(t, reply)
	gw, err := gateway.New(gateway.Config{
		Upstreams: map[gateway.Provider]gateway.Upstream{gateway.Google: {BaseURL: upstream.URL, Key: googleKey}},
		Logger:    log.New(&syncBuffer{}, "", 0),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	server := httptest.NewServer(gw)
	t.Cleanup(server.Close)
	return gw, server, upstream
}

func googlePost(t *testing.T, server *httptest.Server, path, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, server.URL+path, strings.NewReader(`{"contents":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Goog-Api-Key", token)
	req.Header.Set("Content-Type", "application/json")
	return do(t, req)
}

func TestGoogleForwardsGeminiCLIRequestsWithTheRealKey(t *testing.T) {
	gw, server, upstream := newGoogleSetup(t, nil)
	token, err := gw.Issue(grant(gateway.Google))
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"streamGenerateContent", "generateContent", "countTokens"} {
		path := "/v1beta/models/gemini-2.5-flash:" + method
		req, _ := http.NewRequest(http.MethodPost, server.URL+"/google"+path+"?alt=sse&key="+token+"&access_token=x", strings.NewReader(`{"contents":[]}`))
		req.Header.Set("X-Goog-Api-Key", token)
		req.Header.Set("Authorization", "Bearer "+token)
		wantStatus(t, do(t, req), http.StatusOK)
		got := upstream.last(t)
		if got.Path != path || got.Query != "alt=sse" || got.Body != `{"contents":[]}` {
			t.Fatalf("upstream saw %+v, want %s?alt=sse", got, path)
		}
		if v := got.Header.Values("X-Goog-Api-Key"); len(v) != 1 || v[0] != googleKey {
			t.Errorf("upstream X-Goog-Api-Key = %q, want only the real key", v)
		}
		for name, values := range got.Header {
			for _, value := range values {
				if strings.Contains(value, token) {
					t.Errorf("upstream header %s carries the token", name)
				}
			}
		}
		if got.Header.Get("Authorization") != "" {
			t.Errorf("upstream got an Authorization header")
		}
	}
}

func TestGoogleRefusesPathsOutsideTheGenerateMethods(t *testing.T) {
	gw, server, upstream := newGoogleSetup(t, nil)
	token, err := gw.Issue(grant(gateway.Google))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		"/google/v1beta/models",
		"/google/v1beta/models/gemini-2.5-flash",
		"/google/v1beta/models/gemini-2.5-flash:embedContent",
		"/google/v1beta/models/gemini-2.5-flash:batchGenerateContent",
		"/google/v1beta/models/gemini-2.5-flash:generateContentX",
		"/google/v1/models/gemini-2.5-flash:generateContent",
		"/google/v1beta/files",
		"/google/v1beta/cachedContents",
		"/google/v1beta/tunedModels/t:generateContent",
		"/google/v1beta/models/:generateContent",
		"/google/v1beta/models/Gemini-Pro:generateContent",
		"/google/v1beta/models/a/b:generateContent",
		"/google/v1beta/models/..:generateContent",
		"/google/v1beta/models/-x:generateContent",
		"/google/v1beta/models/" + strings.Repeat("a", 129) + ":generateContent",
		"/google/upload/v1beta/files",
	} {
		wantStatus(t, googlePost(t, server, path, token), http.StatusNotFound)
	}
	if upstream.count() != 0 {
		t.Fatalf("upstream received %d requests", upstream.count())
	}
}

func TestGoogleRefusesAWrongOrMissingToken(t *testing.T) {
	gw, server, upstream := newGoogleSetup(t, nil)
	if _, err := gw.Issue(grant(gateway.Google)); err != nil {
		t.Fatal(err)
	}
	other, err := gw.Issue(grant(gateway.Anthropic))
	if err == nil {
		t.Fatalf("issued a grant for an unconfigured provider: %s", other)
	}
	const path = "/google/v1beta/models/gemini-2.5-flash:generateContent"
	wantStatus(t, googlePost(t, server, path, "fxgw_000000000000000000000000_"+strings.Repeat("0", 64)), http.StatusUnauthorized)
	wantStatus(t, googlePost(t, server, path, ""), http.StatusUnauthorized)
	// The token in the key query parameter alone admits nothing.
	token, _ := gw.Issue(grant(gateway.Google))
	req, _ := http.NewRequest(http.MethodPost, server.URL+path+"?key="+token, strings.NewReader(`{}`))
	wantStatus(t, do(t, req), http.StatusUnauthorized)
	if upstream.count() != 0 {
		t.Fatalf("upstream received %d requests", upstream.count())
	}
}

func TestGoogleTokenForAnotherProviderIsRefused(t *testing.T) {
	upstream := newUpstream(t, nil)
	other := newUpstream(t, nil)
	gw, err := gateway.New(gateway.Config{
		Upstreams: map[gateway.Provider]gateway.Upstream{
			gateway.Google:    {BaseURL: upstream.URL, Key: googleKey},
			gateway.Anthropic: {BaseURL: other.URL, Key: anthropicKey},
		},
		Logger: log.New(&syncBuffer{}, "", 0),
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(gw)
	t.Cleanup(server.Close)
	token, err := gw.Issue(grant(gateway.Anthropic))
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, googlePost(t, server, "/google/v1beta/models/gemini-2.5-flash:generateContent", token), http.StatusUnauthorized)
	if upstream.count() != 0 {
		t.Fatal("a token without Google reached the Google upstream")
	}
}

func TestGoogleStreamsServerSentEventsAsTheyArrive(t *testing.T) {
	release := make(chan struct{})
	gw, server, _ := newGoogleSetup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"first\":true}\n\n")
		w.(http.Flusher).Flush()
		<-release
		fmt.Fprint(w, "data: {\"last\":true}\n\n")
	})
	defer close(release)
	token, err := gw.Issue(grant(gateway.Google))
	if err != nil {
		t.Fatal(err)
	}
	resp := googlePost(t, server, "/google/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse", token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	line := make(chan string, 1)
	go func() {
		got, _ := bufio.NewReader(resp.Body).ReadString('\n')
		line <- got
	}()
	select {
	case got := <-line:
		if got != "data: {\"first\":true}\n" {
			t.Fatalf("first line = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first event did not arrive before the stream ended")
	}
}
