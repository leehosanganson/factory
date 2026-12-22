package gateway_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
)

const adminSecret = "admin-secret-0123456789abcdef0123456789"

func newAdmin(t *testing.T, s *setup) (*httptest.Server, *gateway.AdminClient) {
	t.Helper()
	handler, err := s.gw.AdminHandler(gateway.AdminConfig{Secret: adminSecret, DefaultMaxRequests: 7, DefaultMaxRequestBytes: 1 << 20})
	if err != nil {
		t.Fatalf("AdminHandler: %v", err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := gateway.NewAdminClient(server.URL, adminSecret)
	if err != nil {
		t.Fatalf("NewAdminClient: %v", err)
	}
	return server, client
}

func adminRequest(t *testing.T, method, url, secret, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	return do(t, req)
}

func TestAdminRefusesMissingOrWrongSecret(t *testing.T) {
	s := newKeylessSetup(t)
	server, _ := newAdmin(t, s)
	for _, secret := range []string{"", "wrong", adminSecret + "x", strings.ToUpper(adminSecret)} {
		for _, call := range []struct{ method, path, body string }{
			{http.MethodGet, "/v1/health", ""},
			{http.MethodPost, "/v1/grants", `{"job_id":"job-1","generation":1,"providers":["openai"],"ttl_seconds":60}`},
			{http.MethodPost, "/v1/grants/revoke", `{"token":"x"}`},
		} {
			resp := adminRequest(t, call.method, server.URL+call.path, secret, call.body)
			wantStatus(t, resp, http.StatusUnauthorized)
		}
	}
	if held := gateway.HeldKeys(s.gw); held != 0 {
		t.Fatalf("an unauthenticated call issued a grant: %d keys held", held)
	}
}

func TestAdminHealthListsProviders(t *testing.T) {
	s := newKeylessSetup(t)
	_, client := newAdmin(t, s)
	health, err := client.Health(context.Background())
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if health.Status != "ok" || strings.Join(gatewayProviders(health.Providers), ",") != "anthropic,openai" {
		t.Fatalf("health = %+v", health)
	}
}

func gatewayProviders(providers []gateway.Provider) []string {
	var out []string
	for _, p := range providers {
		out = append(out, string(p))
	}
	return out
}

func TestAdminIssuesAndRevokesGrantsWithPerGrantKeys(t *testing.T) {
	s := newKeylessSetup(t)
	_, client := newAdmin(t, s)
	issued, err := client.Issue(context.Background(), gateway.GrantRequest{
		JobID: "job-9", Generation: 2, Providers: []gateway.Provider{gateway.Anthropic},
		TTLSeconds: 60, Keys: map[gateway.Provider]string{gateway.Anthropic: "sk-ant-from-claim"},
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !strings.HasPrefix(issued.Token, "fxgw_") || time.Until(issued.ExpiresAt) < 50*time.Second || time.Until(issued.ExpiresAt) > 61*time.Second {
		t.Fatalf("issued = %q, expires %s", issued.Token, issued.ExpiresAt)
	}
	wantStatus(t, s.post(t, "/anthropic/v1/messages", issued.Token, `{}`), http.StatusOK)
	if got := s.anthropic.last(t).Header.Get("X-Api-Key"); got != "sk-ant-from-claim" {
		t.Fatalf("upstream key = %q, want the grant's", got)
	}
	// The default request budget (7) applies when the call names none.
	for range 6 {
		wantStatus(t, s.post(t, "/anthropic/v1/messages", issued.Token, `{}`), http.StatusOK)
	}
	wantStatus(t, s.post(t, "/anthropic/v1/messages", issued.Token, `{}`), http.StatusTooManyRequests)

	if _, err := client.Revoke(context.Background(), issued.Token); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if held := gateway.HeldKeys(s.gw); held != 0 {
		t.Fatalf("revoke left %d keys", held)
	}
	wantStatus(t, s.post(t, "/anthropic/v1/messages", issued.Token, `{}`), http.StatusUnauthorized)
	// Revoking again, or an unknown token, is not an error.
	for _, token := range []string{issued.Token, "fxgw_unknown"} {
		if left, err := client.Revoke(context.Background(), token); err != nil || left != nil {
			t.Fatalf("Revoke(%q) again = %+v, %v", token, left, err)
		}
	}
	logs := s.logs.String()
	for _, secret := range []string{"sk-ant-from-claim", issued.Token, adminSecret} {
		if strings.Contains(logs, secret) {
			t.Fatalf("the log holds a secret: %q", logs)
		}
	}
	if !strings.Contains(logs, "issued grant job=job-9 generation=2") || !strings.Contains(logs, "revoked grant job=job-9 generation=2") {
		t.Fatalf("the log lacks the issue and revoke lines: %q", logs)
	}
}

func TestAdminUsesRequestedBudgets(t *testing.T) {
	s := newKeylessSetup(t)
	_, client := newAdmin(t, s)
	issued, err := client.Issue(context.Background(), gateway.GrantRequest{JobID: "job-9", Generation: 2, Providers: []gateway.Provider{gateway.OpenAI}, TTLSeconds: 60, MaxRequests: 1, MaxRequestBytes: 100})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, s.server.URL+"/openai/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+issued.Token)
	wantStatus(t, do(t, req), http.StatusOK)
	req, _ = http.NewRequest(http.MethodPost, s.server.URL+"/openai/v1/responses", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+issued.Token)
	wantStatus(t, do(t, req), http.StatusTooManyRequests)
}

func TestAdminRefusesInvalidRequests(t *testing.T) {
	s := newKeylessSetup(t)
	server, _ := newAdmin(t, s)
	for name, body := range map[string]string{
		"unknown field":     `{"job_id":"job-1","generation":1,"providers":["openai"],"ttl_seconds":60,"admin":true}`,
		"no TTL":            `{"job_id":"job-1","generation":1,"providers":["openai"]}`,
		"TTL too long":      `{"job_id":"job-1","generation":1,"providers":["openai"],"ttl_seconds":604800}`,
		"no key":            `{"job_id":"job-1","generation":1,"providers":["anthropic"],"ttl_seconds":60}`,
		"stray key":         `{"job_id":"job-1","generation":1,"providers":["openai"],"ttl_seconds":60,"keys":{"anthropic":"sk-ant-stray"}}`,
		"negative budget":   `{"job_id":"job-1","generation":1,"providers":["openai"],"ttl_seconds":60,"max_requests":-1}`,
		"bad job":           `{"job_id":"job 1","generation":1,"providers":["openai"],"ttl_seconds":60}`,
		"two values":        `{"job_id":"job-1","generation":1,"providers":["openai"],"ttl_seconds":60}{}`,
		"not JSON":          `job`,
		"oversized request": `{"job_id":"job-1","generation":1,"providers":["openai"],"ttl_seconds":60,"keys":{"openai":"` + strings.Repeat("k", 70<<10) + `"}}`,
	} {
		resp := adminRequest(t, http.MethodPost, server.URL+"/v1/grants", adminSecret, body)
		got := readAll(t, resp)
		if resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: status %d, body %q", name, resp.StatusCode, got)
		}
		if strings.Contains(got, "sk-ant-stray") {
			t.Errorf("%s: the reply shows the key", name)
		}
	}
	wantStatus(t, adminRequest(t, http.MethodGet, server.URL+"/v1/grants", adminSecret, ""), http.StatusMethodNotAllowed)
	wantStatus(t, adminRequest(t, http.MethodGet, server.URL+"/v1/other", adminSecret, ""), http.StatusNotFound)
	if held := gateway.HeldKeys(s.gw); held != 0 {
		t.Fatalf("refused calls issued grants: %d keys held", held)
	}
}

func TestAdminReplyIsNotCached(t *testing.T) {
	s := newKeylessSetup(t)
	server, _ := newAdmin(t, s)
	resp := adminRequest(t, http.MethodPost, server.URL+"/v1/grants", adminSecret, `{"job_id":"job-1","generation":1,"providers":["openai"],"ttl_seconds":60}`)
	var issued struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&issued); err != nil || resp.StatusCode != http.StatusOK || issued.Token == "" {
		t.Fatalf("issue = %d, %v", resp.StatusCode, err)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", resp.Header.Get("Cache-Control"))
	}
}

func TestAdminHandlerNeedsALongSecret(t *testing.T) {
	s := newKeylessSetup(t)
	for _, secret := range []string{"", "short", strings.Repeat("a", 31), "has space " + strings.Repeat("a", 32)} {
		if _, err := s.gw.AdminHandler(gateway.AdminConfig{Secret: secret}); err == nil {
			t.Errorf("AdminHandler accepted secret %q", secret)
		}
	}
}

func TestGrantRequestFormattingHidesKeys(t *testing.T) {
	r := gateway.GrantRequest{JobID: "job-1", Keys: map[gateway.Provider]string{gateway.OpenAI: "sk-openai-hidden"}}
	for _, text := range []string{r.String(), strings.TrimSpace(fmtAll(r))} {
		if strings.Contains(text, "sk-openai-hidden") {
			t.Fatalf("formatting shows the key: %q", text)
		}
	}
}

func fmtAll(r gateway.GrantRequest) string {
	return fmt.Sprintf("%v %+v %#v %s", r, r, r, r)
}

func TestAdminThrottlesRepeatedFailedAuthentication(t *testing.T) {
	s := newKeylessSetup(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	handler, err := s.gw.AdminHandlerAt(gateway.AdminConfig{Secret: adminSecret}, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	health := server.URL + "/v1/health"
	guess := func(i int) string { return fmt.Sprintf("guess-%02d-0123456789abcdef0123456789", i) }

	for i := range 20 {
		wantStatus(t, adminRequest(t, http.MethodGet, health, guess(i), ""), http.StatusUnauthorized)
	}
	resp := adminRequest(t, http.MethodGet, health, guess(20), "")
	if resp.Header.Get("Retry-After") == "" {
		t.Error("a throttled reply has no Retry-After")
	}
	wantStatus(t, resp, http.StatusTooManyRequests)
	// The right secret is refused too while throttled, so a guess that
	// happens to be right is not revealed.
	wantStatus(t, adminRequest(t, http.MethodGet, health, adminSecret, ""), http.StatusTooManyRequests)
	logs := s.logs.String()
	if !strings.Contains(logs, "refusing admin calls") {
		t.Errorf("the gateway did not log the throttle: %q", logs)
	}
	for i := range 21 {
		if strings.Contains(logs, guess(i)) || strings.Contains(logs, adminSecret) {
			t.Fatal("the gateway logged a presented or configured secret")
		}
	}

	now = now.Add(time.Minute + time.Second)
	wantStatus(t, adminRequest(t, http.MethodGet, health, adminSecret, ""), http.StatusOK)
}

func TestAdminForgetsFailuresOutsideTheWindow(t *testing.T) {
	s := newKeylessSetup(t)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	handler, err := s.gw.AdminHandlerAt(gateway.AdminConfig{Secret: adminSecret}, func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	for range 2 {
		for range 15 {
			wantStatus(t, adminRequest(t, http.MethodGet, server.URL+"/v1/health", "wrong", ""), http.StatusUnauthorized)
		}
		now = now.Add(time.Minute + time.Second)
	}
	wantStatus(t, adminRequest(t, http.MethodGet, server.URL+"/v1/health", adminSecret, ""), http.StatusOK)
}
