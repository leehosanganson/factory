package restapi

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/webpush"
)

// fakePushService records what Factory would send to browsers' push services.
type fakePushService struct {
	mu     sync.Mutex
	sent   []sentPush
	status map[string]int
}

type sentPush struct {
	endpoint string
	payload  pushPayload
	subject  string
}

func (s *fakePushService) send(_ context.Context, _ *http.Client, keys webpush.Keys, sub webpush.Subscription, payload []byte, subject string, _ time.Duration) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var decoded pushPayload
	_ = json.Unmarshal(payload, &decoded)
	s.sent = append(s.sent, sentPush{endpoint: sub.Endpoint, payload: decoded, subject: subject})
	switch status := s.status[sub.Endpoint]; status {
	case 0:
		return http.StatusCreated, nil
	case http.StatusGone:
		return status, webpush.ErrGone
	default:
		return status, http.ErrHandlerTimeout
	}
}

func (s *fakePushService) titles(endpoint string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var titles []string
	for _, sent := range s.sent {
		if sent.endpoint == endpoint {
			titles = append(titles, sent.payload.Title)
		}
	}
	return titles
}

func newPushHandler(t *testing.T, secret byte, path string) (*Handler, *alertInbox, *fakePushService) {
	t.Helper()
	inbox := &alertInbox{Manager: newTestManager(t, managerConfig(4, 8, 8)), threads: map[string]restjobs.ThreadSnapshot{}}
	h := newPrincipalTestHandler(t, inbox,
		restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true},
		restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true},
		restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true},
	)
	h.config.DashboardOperatorID = "admin"
	push, err := newBrowserPush(path, [32]byte{secret})
	if err != nil {
		t.Fatal(err)
	}
	service := &fakePushService{status: map[string]int{}}
	push.send = service.send
	h.push = push
	return h, inbox, service
}

func browserSubscription(t *testing.T, name string) string {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	encode := base64.RawURLEncoding.EncodeToString
	return `{"endpoint":"https://fcm.googleapis.com/fcm/send/` + name + `","keys":{"p256dh":"` + encode(key.PublicKey().Bytes()) + `","auth":"` + encode(auth) + `"}}`
}

func endpointOf(name string) string { return "https://fcm.googleapis.com/fcm/send/" + name }

// dashboardPush calls the route as the signed-in browser does.
func dashboardPush(h *Handler, who, method, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/v1/browser-push", bytes.NewBufferString(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	if who == "admin" {
		h.ServeAsDashboardOperator(w, r)
	} else {
		h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: who, Role: "submitter"})
	}
	return w
}

func TestCommentPushAndPhoneAlertsAreGenericAndGrouped(t *testing.T) {
	h, inbox, service := newPushHandler(t, 9, filepath.Join(t.TempDir(), "push"))
	response := dashboardPush(h, "admin", http.MethodPost, `{"action":"subscribe","origin":"https://factory.example","subscription":`+browserSubscription(t, "phone")+`}`)
	if response.Code != 200 {
		t.Fatal(response.Body)
	}
	phone := &fakeAlertService{}
	server := httptest.NewServer(phone)
	defer server.Close()
	alerts, _, _ := newAlertHandler(t, 7)
	alerts.manager = inbox
	if res := postAlerts(t, alerts, namedPrincipalToken("admin"), `{"action":"save","url":"`+server.URL+`/topic"}`); res.Code != 200 {
		t.Fatal(res.Body)
	}
	inbox.finish("admin", 1, "private comment", restjobs.StatusSucceeded)
	for i := 1; i <= 2; i++ {
		n := &inbox.entries[0]
		n.Status = restjobs.NotificationComment
		n.Count = i
		n.ID = int64(i)
		n.FirstID = 1
		if err := h.SendBrowserPush(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := alerts.SendPhoneAlerts(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	const title = "New comment on a request"
	const body = "Open Factory to read the discussion."
	if len(service.sent) != 1 || service.sent[0].payload.Title != title || service.sent[0].payload.Body != body {
		t.Fatalf("push: %+v", service.sent)
	}
	if got := phone.messages(); len(got) != 1 || got[0].title != title || got[0].body != body {
		t.Fatalf("phone: %+v", got)
	}
}

func TestBrowserPushSendsEachPersonTheirOwnFinishedRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "browser-push.json")
	h, inbox, service := newPushHandler(t, 9, path)

	status := dashboardPush(h, "alice", http.MethodGet, "")
	var got BrowserPushStatus
	if status.Code != 200 || json.Unmarshal(status.Body.Bytes(), &got) != nil || !got.Available || len(got.PublicKey) != 87 {
		t.Fatalf("status: %d %s", status.Code, status.Body.String())
	}

	inbox.finish("alice", 1, "Before subscribing", restjobs.StatusSucceeded)
	for who, name := range map[string]string{"alice": "alice-laptop", "admin": "admin-phone"} {
		response := dashboardPush(h, who, http.MethodPost, `{"action":"subscribe","origin":"https://factory.example","subscription":`+browserSubscription(t, name)+`}`)
		if response.Code != 200 {
			t.Fatalf("subscribe %s: %d %s", who, response.Code, response.Body.String())
		}
	}
	inbox.finish("alice", 2, "Fix the login page", restjobs.StatusSucceeded)
	inbox.finish("alice", 3, "Broken work", restjobs.StatusFailed)
	inbox.finish("admin", 4, "Admin work", restjobs.StatusCanceled)

	if err := h.SendBrowserPush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if titles := service.titles(endpointOf("alice-laptop")); len(titles) != 2 || titles[0] != `"Fix the login page" is finished` || titles[1] != `"Broken work" stopped with a problem` {
		t.Fatalf("alice got %q", titles)
	}
	if titles := service.titles(endpointOf("admin-phone")); len(titles) != 1 || titles[0] != `"Admin work" was canceled` {
		t.Fatalf("admin got %q", titles)
	}
	service.mu.Lock()
	first := service.sent[0]
	service.mu.Unlock()
	if first.payload.URL != "https://factory.example/ui/" || first.payload.Tag == "" || first.subject != pushSubject {
		t.Fatalf("message: %+v", first)
	}

	// Nothing is sent twice, also after a restart with the same secret.
	if err := h.SendBrowserPush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if count := len(service.titles(endpointOf("alice-laptop"))); count != 2 {
		t.Fatalf("sent again: %d", count)
	}
	data, _ := os.ReadFile(path)
	if bytes.Contains(data, []byte("alice-laptop")) || bytes.Contains(data, []byte("fcm.googleapis.com")) {
		t.Fatal("subscriptions are stored in clear text")
	}
	restarted, _, service2 := newPushHandler(t, 9, path)
	restarted.manager = h.manager
	if err := restarted.SendBrowserPush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(service2.sent) != 0 {
		t.Fatalf("sent again after a restart: %+v", service2.sent)
	}
	if restarted.push.keys.PublicKey() != got.PublicKey {
		t.Fatal("the signing key changed on restart, so every browser would need to subscribe again")
	}
	if _, err := newBrowserPush(path, [32]byte{8}); err == nil {
		t.Fatal("opened with another secret")
	}
}

func TestBrowserPushForgetsGoneBrowsersAndSkipsFailingMessages(t *testing.T) {
	h, inbox, service := newPushHandler(t, 9, filepath.Join(t.TempDir(), "browser-push.json"))
	for _, name := range []string{"gone", "flaky"} {
		if response := dashboardPush(h, "alice", http.MethodPost, `{"action":"subscribe","subscription":`+browserSubscription(t, name)+`}`); response.Code != 200 {
			t.Fatalf("subscribe: %d %s", response.Code, response.Body.String())
		}
	}
	service.status[endpointOf("gone")] = http.StatusGone
	service.status[endpointOf("flaky")] = http.StatusInternalServerError
	inbox.finish("alice", 1, "First", restjobs.StatusSucceeded)
	inbox.finish("alice", 2, "Second", restjobs.StatusSucceeded)

	for range alertAttemptsPerEntry {
		_ = h.SendBrowserPush(context.Background())
	}
	h.push.mu.Lock()
	if h.push.findLocked(endpointOf("gone")) >= 0 {
		t.Error("a browser the push service no longer knows was kept")
	}
	h.push.mu.Unlock()
	delete(service.status, endpointOf("flaky"))
	if err := h.SendBrowserPush(context.Background()); err != nil {
		t.Fatal(err)
	}
	titles := service.titles(endpointOf("flaky"))
	firstTries := 0
	for _, title := range titles {
		if title == `"First" is finished` {
			firstTries++
		}
	}
	if firstTries != alertAttemptsPerEntry || titles[len(titles)-1] != `"Second" is finished` {
		t.Fatalf("flaky browser got %q; want three tries of the first, then the second once the service works", titles)
	}
}

func TestBrowserPushRouteIsForDashboardBrowsersAndTheirOwnSubscriptions(t *testing.T) {
	h, _, service := newPushHandler(t, 9, filepath.Join(t.TempDir(), "browser-push.json"))
	if response := principalRequest(h, http.MethodGet, "/v1/browser-push", "", namedPrincipalToken("alice")); response.Code != http.StatusNotFound {
		t.Fatalf("API token reached browser push: %d", response.Code)
	}
	unsupported := `{"action":"subscribe","subscription":{"endpoint":"https://attacker.example/x","keys":{"p256dh":"AA","auth":"AA"}}}`
	if response := dashboardPush(h, "alice", http.MethodPost, unsupported); response.Code != http.StatusBadRequest || bytes.Contains(response.Body.Bytes(), []byte("attacker")) {
		t.Fatalf("unknown push service: %d %s", response.Code, response.Body.String())
	}
	if response := dashboardPush(h, "alice", http.MethodPost, `{"action":"subscribe","subscription":`+browserSubscription(t, "alice-phone")+`}`); response.Code != 200 {
		t.Fatalf("subscribe: %d", response.Code)
	}
	// Another person can neither test nor remove someone else's browser.
	if response := dashboardPush(h, "bob", http.MethodPost, `{"action":"test","endpoint":"`+endpointOf("alice-phone")+`"}`); response.Code != http.StatusConflict {
		t.Fatalf("bob tested alice's browser: %d", response.Code)
	}
	_ = dashboardPush(h, "bob", http.MethodPost, `{"action":"unsubscribe","endpoint":"`+endpointOf("alice-phone")+`"}`)
	if response := dashboardPush(h, "alice", http.MethodPost, `{"action":"test","endpoint":"`+endpointOf("alice-phone")+`"}`); response.Code != 200 {
		t.Fatalf("test: %d %s", response.Code, response.Body.String())
	}
	if titles := service.titles(endpointOf("alice-phone")); len(titles) != 1 || titles[0] != "Factory test notification" {
		t.Fatalf("test sent %q", titles)
	}
	service.status[endpointOf("alice-phone")] = http.StatusGone
	if response := dashboardPush(h, "alice", http.MethodPost, `{"action":"test","endpoint":"`+endpointOf("alice-phone")+`"}`); response.Code != http.StatusBadGateway || !bytes.Contains(response.Body.Bytes(), []byte("Turn notifications off, then on again.")) {
		t.Fatalf("gone test: %d %s", response.Code, response.Body.String())
	}
	if response := dashboardPush(h, "alice", http.MethodPost, `{"action":"unsubscribe","endpoint":"`+endpointOf("alice-phone")+`"}`); response.Code != 200 {
		t.Fatalf("unsubscribe: %d", response.Code)
	}
}

func TestBrowserPushKeepsTheNewestTenBrowsersPerPerson(t *testing.T) {
	h, _, _ := newPushHandler(t, 9, filepath.Join(t.TempDir(), "browser-push.json"))
	for i := range maxPushPerPerson + 2 {
		name := "browser-" + string(rune('a'+i))
		if response := dashboardPush(h, "alice", http.MethodPost, `{"action":"subscribe","subscription":`+browserSubscription(t, name)+`}`); response.Code != 200 {
			t.Fatalf("subscribe %d: %d", i, response.Code)
		}
	}
	h.push.mu.Lock()
	defer h.push.mu.Unlock()
	if len(h.push.subscriptions) != maxPushPerPerson || h.push.findLocked(endpointOf("browser-a")) >= 0 || h.push.findLocked(endpointOf("browser-l")) < 0 {
		t.Fatalf("kept %d browsers", len(h.push.subscriptions))
	}
}

func TestBrowserPushKeepsAtMostFiveHundredBrowsers(t *testing.T) {
	h, _, _ := newPushHandler(t, 9, filepath.Join(t.TempDir(), "browser-push.json"))
	h.push.mu.Lock()
	defer h.push.mu.Unlock()
	for i := range maxPushSubscriptions + 3 {
		h.push.subscribeLocked(pushSubscription{Subscription: webpush.Subscription{Endpoint: fmt.Sprintf("https://fcm.googleapis.com/fcm/send/b%d", i)}, Owner: fmt.Sprintf("person-%d", i)})
	}
	if len(h.push.subscriptions) != maxPushSubscriptions || h.push.findLocked("https://fcm.googleapis.com/fcm/send/b2") >= 0 || h.push.findLocked("https://fcm.googleapis.com/fcm/send/b3") < 0 {
		t.Fatalf("kept %d browsers", len(h.push.subscriptions))
	}
}

func TestBrowserPushIsUnavailableWithoutAStore(t *testing.T) {
	h, _, _ := newPushHandler(t, 9, filepath.Join(t.TempDir(), "browser-push.json"))
	h.push = nil
	if response := dashboardPush(h, "alice", http.MethodGet, ""); response.Code != 200 || !bytes.Contains(response.Body.Bytes(), []byte(`"available":false`)) {
		t.Fatalf("status: %d %s", response.Code, response.Body.String())
	}
	if response := dashboardPush(h, "alice", http.MethodPost, `{"action":"subscribe"}`); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("subscribe: %d", response.Code)
	}
}
