package restapi

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// alertInbox stands in for the store: each finished request is one inbox entry.
type alertInbox struct {
	restjobs.Manager
	restjobs.ProjectAccessStore
	mu      sync.Mutex
	entries []restjobs.ThreadNotification
	threads map[string]restjobs.ThreadSnapshot
}

func (m *alertInbox) finish(owner string, id int64, task string, status restjobs.Status) {
	m.mu.Lock()
	defer m.mu.Unlock()
	threadID := owner + "-thread-" + string(rune('a'+id))
	m.entries = append(m.entries, restjobs.ThreadNotification{ID: id, ThreadID: threadID, Status: restjobs.ThreadStatusDone})
	m.threads[threadID] = restjobs.ThreadSnapshot{Thread: restjobs.Thread{ID: threadID, Submitter: owner}, Jobs: []restjobs.Snapshot{{Request: restjobs.Request{Task: task}, Status: status}}}
}

func (m *alertInbox) ProjectAccess(context.Context) (restjobs.ProjectAccessState, error) {
	return restjobs.ProjectAccessState{AllOpen: true}, nil
}

func (m *alertInbox) ListNotificationsForPrincipal(_ context.Context, owner string, _ restjobs.OpenProjects, before int64, limit int) (restjobs.NotificationPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	page := restjobs.NotificationPage{Notifications: []restjobs.ThreadNotification{}}
	for i := len(m.entries) - 1; i >= 0 && len(page.Notifications) < limit; i-- {
		entry := m.entries[i]
		if strings.HasPrefix(entry.ThreadID, owner+"-") && (before == 0 || entry.ID < before) {
			page.Notifications = append(page.Notifications, entry)
		}
	}
	return page, nil
}

func (m *alertInbox) GetThreadForPrincipal(id, owner string) (restjobs.ThreadSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	snapshot, ok := m.threads[id]
	if !ok || snapshot.Thread.Submitter != owner {
		return restjobs.ThreadSnapshot{}, restjobs.ErrNotFound
	}
	return snapshot, nil
}

type receivedAlert struct {
	path, contentType, title, click, body string
}

type fakeAlertService struct {
	mu       sync.Mutex
	received []receivedAlert
	status   int
}

func (s *fakeAlertService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.received = append(s.received, receivedAlert{path: r.URL.Path, contentType: r.Header.Get("Content-Type"), title: decodeAlertTitle(r.Header.Get("Title")), click: r.Header.Get("Click"), body: string(body)})
	if s.status != 0 {
		w.WriteHeader(s.status)
	}
}

func (s *fakeAlertService) messages() []receivedAlert {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]receivedAlert{}, s.received...)
}

func newAlertHandler(t *testing.T, secret byte) (*Handler, *alertInbox, string) {
	t.Helper()
	inbox := &alertInbox{Manager: newTestManager(t, managerConfig(4, 8, 8)), threads: map[string]restjobs.ThreadSnapshot{}}
	h := newPrincipalTestHandler(t, inbox,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
	)
	path := filepath.Join(t.TempDir(), "phone-alerts.json")
	alerts, err := newPhoneAlerts(path, [32]byte{secret})
	if err != nil {
		t.Fatal(err)
	}
	h.alerts = alerts
	return h, inbox, path
}

func postAlerts(t *testing.T, h *Handler, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	return principalRequest(h, http.MethodPost, "/v1/phone-alerts", body, token)
}

func TestPhoneAlertSendsEachRequestThatFinishesAfterSaving(t *testing.T) {
	service := &fakeAlertService{}
	server := httptest.NewServer(service)
	defer server.Close()
	h, inbox, path := newAlertHandler(t, 7)
	admin := namedPrincipalToken("admin")
	link := server.URL + "/factory-topic-secret"

	inbox.finish("admin", 1, "Earlier work", restjobs.StatusSucceeded)
	if response := postAlerts(t, h, admin, `{"action":"save","url":"`+link+`","origin":"https://factory.example:8443"}`); response.Code != 200 {
		t.Fatalf("save: %d %s", response.Code, response.Body.String())
	}
	inbox.finish("admin", 2, "Fix the menu colours\nmore detail", restjobs.StatusSucceeded)
	inbox.finish("admin", 3, "Add a contact page", restjobs.StatusFailed)
	inbox.finish("alice", 4, "Someone else's request", restjobs.StatusSucceeded)

	for range 2 {
		if err := h.SendPhoneAlerts(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	got := service.messages()
	if len(got) != 2 {
		t.Fatalf("want one message per request finished after saving, got %+v", got)
	}
	if got[0].title != `"Fix the menu colours" is finished` || got[0].body != "Check the result before you use it." || got[0].click != "https://factory.example:8443/ui/" || !strings.HasPrefix(got[0].contentType, "text/plain") {
		t.Fatalf("first message %+v", got[0])
	}
	if got[1].title != `"Add a contact page" stopped with a problem` {
		t.Fatalf("failed request message %+v", got[1])
	}

	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "factory-topic-secret") {
		t.Fatalf("link file is missing or holds the link in clear: %v %s", err, data)
	}
	status := principalRequest(h, http.MethodGet, "/v1/phone-alerts", "", admin)
	if status.Code != 200 || strings.Contains(status.Body.String(), "factory-topic-secret") || !strings.Contains(status.Body.String(), `"configured":true`) || !strings.Contains(status.Body.String(), `"service":"ntfy"`) {
		t.Fatalf("status shows the link or is wrong: %d %s", status.Code, status.Body.String())
	}

	// A restart with the same secret keeps the link and what was already sent.
	reloaded, err := newPhoneAlerts(path, [32]byte{7})
	if err != nil || reloaded.target == nil || reloaded.target.After != 3 {
		t.Fatalf("reload: %v %+v", err, reloaded)
	}
	if _, err := newPhoneAlerts(path, [32]byte{8}); err == nil {
		t.Fatal("another secret opened the link file")
	}
}

// redirectTransport sends every request to one test server, as if the
// service's real host answered.
type redirectTransport struct{ target string }

func (t redirectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	clone := r.Clone(r.Context())
	clone.URL.Scheme, clone.URL.Host = "http", t.target
	return http.DefaultTransport.RoundTrip(clone)
}

func TestPhoneAlertUsesSlackAndDiscordMessageFormats(t *testing.T) {
	for _, tc := range []struct{ link, field string }{
		{"https://hooks.slack.com/services/T0/B0/x", "text"},
		{"https://discord.com/api/webhooks/1/x", "content"},
	} {
		service := &fakeAlertService{}
		server := httptest.NewServer(service)
		h, inbox, _ := newAlertHandler(t, 7)
		h.alerts.client.Transport = redirectTransport{target: strings.TrimPrefix(server.URL, "http://")}
		if response := postAlerts(t, h, namedPrincipalToken("admin"), `{"action":"save","url":"`+tc.link+`"}`); response.Code != 200 {
			t.Fatalf("save %s: %d %s", tc.link, response.Code, response.Body.String())
		}
		inbox.finish("admin", 1, "Update the prices", restjobs.StatusSucceeded)
		if err := h.SendPhoneAlerts(context.Background()); err != nil {
			t.Fatal(err)
		}
		got := service.messages()
		var body map[string]string
		if len(got) != 1 || got[0].contentType != "application/json" || json.Unmarshal([]byte(got[0].body), &body) != nil || body[tc.field] != "\"Update the prices\" is finished\nCheck the result before you use it." {
			t.Fatalf("%s message %+v", tc.link, got)
		}
		server.Close()
	}
}

func TestPhoneAlertSkipsAMessageThatKeepsFailingAndSaysSo(t *testing.T) {
	service := &fakeAlertService{status: http.StatusNotFound}
	server := httptest.NewServer(service)
	defer server.Close()
	h, inbox, _ := newAlertHandler(t, 7)
	admin := namedPrincipalToken("admin")
	if response := postAlerts(t, h, admin, `{"action":"save","url":"`+server.URL+`/topic"}`); response.Code != 200 {
		t.Fatalf("save: %d", response.Code)
	}
	inbox.finish("admin", 1, "First", restjobs.StatusSucceeded)
	for range alertAttemptsPerEntry {
		_ = h.SendPhoneAlerts(context.Background())
	}
	status := principalRequest(h, http.MethodGet, "/v1/phone-alerts", "", admin).Body.String()
	if !strings.Contains(status, "The alert service did not accept the message (HTTP 404).") {
		t.Fatalf("status does not explain the failure: %s", status)
	}
	service.mu.Lock()
	service.status = 0
	service.mu.Unlock()
	inbox.finish("admin", 2, "Second", restjobs.StatusSucceeded)
	if err := h.SendPhoneAlerts(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := service.messages()
	if len(got) != alertAttemptsPerEntry+1 || got[len(got)-1].title != `"Second" is finished` {
		t.Fatalf("a failing message blocked later alerts: %+v", got)
	}
	if status := principalRequest(h, http.MethodGet, "/v1/phone-alerts", "", admin).Body.String(); strings.Contains(status, "last_failure") {
		t.Fatalf("a later success did not clear the failure: %s", status)
	}
}

func TestPhoneAlertSettingsAreForOperatorsAndCheckTheLink(t *testing.T) {
	service := &fakeAlertService{}
	server := httptest.NewServer(service)
	defer server.Close()
	h, _, path := newAlertHandler(t, 7)
	admin := namedPrincipalToken("admin")

	if response := principalRequest(h, http.MethodGet, "/v1/phone-alerts", "", namedPrincipalToken("alice")); response.Code != 404 {
		t.Fatalf("submitter reached alert settings: %d", response.Code)
	}
	for _, body := range []string{
		`{"action":"save","url":"ftp://example.com/x"}`,
		`{"action":"save","url":"ntfy.sh/topic"}`,
		`{"action":"save","url":" https://ntfy.sh/topic"}`,
	} {
		if response := postAlerts(t, h, admin, body); response.Code != 400 || !strings.Contains(response.Body.String(), "starts with https://") {
			t.Fatalf("%s: %d %s", body, response.Code, response.Body.String())
		}
	}
	if response := postAlerts(t, h, admin, `{"action":"save","url":"https://ntfy.sh/t","origin":"https://x.example/ui"}`); response.Code != 400 {
		t.Fatalf("origin with a path accepted: %d", response.Code)
	}
	if response := postAlerts(t, h, admin, `{"action":"test"}`); response.Code != 409 {
		t.Fatalf("test before saving: %d", response.Code)
	}
	if response := postAlerts(t, h, admin, `{"action":"save","url":"`+server.URL+`/topic"}`); response.Code != 200 {
		t.Fatalf("save: %d", response.Code)
	}
	if response := postAlerts(t, h, admin, `{"action":"test"}`); response.Code != 200 {
		t.Fatalf("test: %d %s", response.Code, response.Body.String())
	}
	if got := service.messages(); len(got) != 1 || got[0].title != "Factory test alert" {
		t.Fatalf("test message %+v", got)
	}
	if response := postAlerts(t, h, admin, `{"action":"remove"}`); response.Code != 200 || !strings.Contains(response.Body.String(), `"configured":false`) {
		t.Fatalf("remove: %d %s", response.Code, response.Body.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("link file kept after remove: %v", err)
	}
}

func TestPhoneAlertsAreUnavailableWithoutAStore(t *testing.T) {
	h, _, _ := newAlertHandler(t, 7)
	h.alerts = nil
	admin := namedPrincipalToken("admin")
	if response := principalRequest(h, http.MethodGet, "/v1/phone-alerts", "", admin); response.Code != 200 || !strings.Contains(response.Body.String(), `"available":false`) {
		t.Fatalf("get: %d %s", response.Code, response.Body.String())
	}
	if response := postAlerts(t, h, admin, `{"action":"save","url":"https://ntfy.sh/t"}`); response.Code != 503 {
		t.Fatalf("save: %d", response.Code)
	}
}

func TestPhoneAlertCatchesUpWhenTheInboxStartsAgain(t *testing.T) {
	service := &fakeAlertService{}
	server := httptest.NewServer(service)
	defer server.Close()
	h, inbox, _ := newAlertHandler(t, 7)
	for id := int64(1); id <= 5; id++ {
		inbox.finish("admin", id, "Old work", restjobs.StatusSucceeded)
	}
	if response := postAlerts(t, h, namedPrincipalToken("admin"), `{"action":"save","url":"`+server.URL+`/topic"}`); response.Code != 200 {
		t.Fatalf("save: %d", response.Code)
	}
	// An in-memory store forgets its inbox on restart and numbers new entries from 1.
	inbox.mu.Lock()
	inbox.entries = nil
	inbox.mu.Unlock()
	inbox.finish("admin", 1, "After the restart", restjobs.StatusSucceeded)
	if err := h.SendPhoneAlerts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := service.messages(); len(got) != 1 || got[0].title != `"After the restart" is finished` {
		t.Fatalf("new work after an inbox restart was not sent: %+v", got)
	}
}

func decodeAlertTitle(header string) string {
	decoded, err := new(mime.WordDecoder).DecodeHeader(header)
	if err != nil {
		return "undecodable: " + header
	}
	return decoded
}

func TestPhoneAlertKeepsTitlesWithControlCharactersAndOtherLanguages(t *testing.T) {
	service := &fakeAlertService{}
	server := httptest.NewServer(service)
	defer server.Close()
	h, inbox, _ := newAlertHandler(t, 7)
	if response := postAlerts(t, h, namedPrincipalToken("admin"), `{"action":"save","url":"`+server.URL+`/topic"}`); response.Code != 200 {
		t.Fatalf("save: %d", response.Code)
	}
	inbox.finish("admin", 1, "Résumé\x1b[31m update\x00", restjobs.StatusSucceeded)
	if err := h.SendPhoneAlerts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := service.messages(); len(got) != 1 || got[0].title != `"Résumé [31m update" is finished` {
		t.Fatalf("title with control characters was not sent cleanly: %+v", got)
	}
}
