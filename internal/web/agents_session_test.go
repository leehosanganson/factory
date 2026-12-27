package restweb

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestTeammateSessionSaysWhatRunsEachAgentButNoSecrets(t *testing.T) {
	const secret = "worker-shared-secret-for-this-test"
	manager, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 4, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	h := testWebHandlerWithProvider(t, manager, "", func(c *restapi.Config) {
		c.RemoteWorkerAPI = &restapi.RemoteWorkerAPIConfig{Secret: []byte(secret), Store: struct{ restapi.RemoteWorkerStore }{}}
	}).(*Handler)
	report := func(state string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/worker/harness", strings.NewReader(`{"worker_id":"private-worker","boot_id":"private-boot","agents":[{"name":"codex","adapter":"codex",`+state+`,"models":[{"provider":"openai","model":"unused-model"}],"api_key_providers":["anthropic"],"isolation":"sandbox"}]}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		h.api.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("report: %d %s", w.Code, w.Body)
		}
	}
	report(`"revision":0,"validation":0,"result":"idle"`)
	if labels := NewWithSetup(h.api, "admin", nil, nil).agentLabels(); len(labels) != 1 || labels[0] != "Codex" {
		t.Fatalf("agent names nobody may take: %q", labels)
	}
	cookie, csrf := templateProxySession(t, h)
	for _, body := range []string{
		`{"action":"save","agent":"codex","provider":"openai","model":"gpt-5.6-sol","revision":0}`,
		`{"action":"validate","agent":"codex","revision":1}`,
	} {
		r := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/api/v1/harness", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://factory.example")
		r.Header.Set("X-CSRF-Token", csrf)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("settings: %d %s", w.Code, w.Body)
		}
	}
	report(`"revision":1,"validation":1,"result":"failed","reason":"authentication_rejected"`)

	login := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/login", strings.NewReader(url.Values{"token": {"submitter-test-token"}}.Encode()))
	login.Header.Set("Origin", "https://factory.example")
	login.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	signedIn := httptest.NewRecorder()
	h.ServeHTTP(signedIn, login)
	read := httptest.NewRequest(http.MethodGet, "https://factory.example/ui/session", nil)
	for _, c := range signedIn.Result().Cookies() {
		read.AddCookie(c)
	}
	session := httptest.NewRecorder()
	h.ServeHTTP(session, read)
	for name, body := range map[string]string{"sign-in": signedIn.Body.String(), "session": session.Body.String()} {
		var reply struct {
			Role   string          `json:"role"`
			Agents json.RawMessage `json:"agents"`
		}
		if err := json.Unmarshal([]byte(body), &reply); err != nil || reply.Role != "submitter" {
			t.Fatalf("%s: %s err=%v", name, body, err)
		}
		if string(reply.Agents) != `[{"service_label":"OpenAI","name":"codex","label":"Codex","program":"Codex","default_label":"Codex","ready":false,"model":"gpt-5.6-sol","isolation":"sandbox"}]` {
			t.Fatalf("%s agents = %s", name, reply.Agents)
		}
		for _, private := range []string{"private-worker", "private-boot", "unused-model", "anthropic", "authentication_rejected"} {
			if strings.Contains(body, private) {
				t.Fatalf("%s leaks %q: %s", name, private, body)
			}
		}
	}
}
