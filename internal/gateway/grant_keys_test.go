package gateway_test

import (
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
)

// newKeylessSetup is a gateway whose Anthropic upstream has no static key, so
// every grant must bring its own.
func newKeylessSetup(t *testing.T) *setup {
	t.Helper()
	s := &setup{anthropic: newUpstream(t, nil), openai: newUpstream(t, nil), logs: &syncBuffer{}}
	gw, err := gateway.New(gateway.Config{
		Upstreams: map[gateway.Provider]gateway.Upstream{
			gateway.Anthropic: {BaseURL: s.anthropic.URL},
			gateway.OpenAI:    {BaseURL: s.openai.URL, Key: openAIKey},
		},
		Logger: log.New(s.logs, "", 0),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.gw = gw
	s.server = httptest.NewServer(gw)
	t.Cleanup(s.server.Close)
	return s
}

func TestPerGrantKeysAreSentUpstreamAndDroppedOnRevoke(t *testing.T) {
	s := newKeylessSetup(t)
	if _, err := s.gw.Issue(grant(gateway.Anthropic)); err == nil {
		t.Fatal("Issue accepted a grant for a provider with no key")
	}
	first, second := grant(gateway.Anthropic), grant(gateway.Anthropic)
	first.Keys = map[gateway.Provider]string{gateway.Anthropic: "sk-ant-grant-one"}
	second.Keys = map[gateway.Provider]string{gateway.Anthropic: "sk-ant-grant-two"}
	a, b := s.issue(t, first), s.issue(t, second)
	// The caller's map is copied: changing it later changes nothing.
	first.Keys[gateway.Anthropic] = "sk-ant-changed"

	wantStatus(t, s.post(t, "/anthropic/v1/messages", a, `{}`), http.StatusOK)
	if got := s.anthropic.last(t).Header.Get("X-Api-Key"); got != "sk-ant-grant-one" {
		t.Fatalf("upstream key for the first grant = %q", got)
	}
	wantStatus(t, s.post(t, "/anthropic/v1/messages", b, `{}`), http.StatusOK)
	if got := s.anthropic.last(t).Header.Get("X-Api-Key"); got != "sk-ant-grant-two" {
		t.Fatalf("upstream key for the second grant = %q", got)
	}
	if held := gateway.HeldKeys(s.gw); held != 2 {
		t.Fatalf("held keys = %d, want 2", held)
	}
	s.gw.Revoke(a)
	if held := gateway.HeldKeys(s.gw); held != 1 {
		t.Fatalf("held keys after revoke = %d, want 1", held)
	}
	wantStatus(t, s.post(t, "/anthropic/v1/messages", a, `{}`), http.StatusUnauthorized)
	if strings.Contains(s.logs.String(), "sk-ant-grant") {
		t.Fatal("a per-grant key reached the log")
	}
}

func TestPerGrantKeysAreDroppedOnExpiryWithoutTraffic(t *testing.T) {
	s := newKeylessSetup(t)
	g := grant(gateway.Anthropic)
	g.Keys = map[gateway.Provider]string{gateway.Anthropic: "sk-ant-short-lived"}
	g.ExpiresAt = time.Now().Add(50 * time.Millisecond)
	s.issue(t, g)
	deadline := time.Now().Add(5 * time.Second)
	for gateway.HeldKeys(s.gw) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the expired grant still holds its key")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPerGrantKeyTakesPrecedenceOverTheStaticKey(t *testing.T) {
	s := newKeylessSetup(t)
	withKey := grant(gateway.OpenAI)
	withKey.Keys = map[gateway.Provider]string{gateway.OpenAI: "sk-openai-grant"}
	req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/openai/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+s.issue(t, withKey))
	wantStatus(t, do(t, req), http.StatusOK)
	if got := s.openai.last(t).Header.Get("Authorization"); got != "Bearer sk-openai-grant" {
		t.Fatalf("upstream authorization = %q, want the grant's key", got)
	}
	req, _ = http.NewRequest(http.MethodPost, s.server.URL+"/openai/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+s.issue(t, grant(gateway.OpenAI)))
	wantStatus(t, do(t, req), http.StatusOK)
	if got := s.openai.last(t).Header.Get("Authorization"); got != "Bearer "+openAIKey {
		t.Fatalf("upstream authorization = %q, want the static key", got)
	}
}

func TestIssueRefusesBadGrantKeys(t *testing.T) {
	s := newKeylessSetup(t)
	for name, keys := range map[string]map[gateway.Provider]string{
		"key for a provider the grant lacks": {gateway.Anthropic: "sk-a", gateway.OpenAI: "sk-o"},
		"key with a newline":                 {gateway.Anthropic: "sk-a\nX-Evil: 1"},
		"key with a space":                   {gateway.Anthropic: "sk a"},
	} {
		g := grant(gateway.Anthropic)
		g.Keys = keys
		_, err := s.gw.Issue(g)
		if err == nil {
			t.Errorf("%s: Issue accepted the grant", name)
			continue
		}
		if strings.Contains(err.Error(), "sk-") || strings.Contains(err.Error(), "sk a") {
			t.Errorf("%s: the error shows the key: %v", name, err)
		}
	}
	if held := gateway.HeldKeys(s.gw); held != 0 {
		t.Fatalf("refused grants left %d keys behind", held)
	}
}
