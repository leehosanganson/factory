package restweb

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// openEvents opens the board event stream through the dashboard proxy and returns what closes when it ends.
func openEvents(t *testing.T, server *httptest.Server, session webSession) <-chan struct{} {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/ui/api/v1/threads/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.AddCookie(session.cookie)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = response.Body.Close() })
	reader := bufio.NewReader(response.Body)
	if line, _ := reader.ReadString('\n'); response.StatusCode != http.StatusOK || line != "event: ready\n" {
		t.Fatalf("open stream = %d %q, want a ready event", response.StatusCode, line)
	}
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, reader)
		close(ended)
	}()
	return ended
}

// Signing out, or losing the account, ends that person's open streams and nobody else's.
func TestThreadEventsEndOnSignOutAndRemovedAccount(t *testing.T) {
	h, _ := teammateHandler(t)
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	signedOut, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	starting := addTeammate(t, h, owner, "dana")
	dana, _, _ := signInAs(t, h, "dana", starting)
	if w := dana.send(t, h, http.MethodGet, "/ui/api/v1/threads/events", ""); w.Code != http.StatusForbidden {
		t.Fatalf("stream before choosing a password = %d, want 403", w.Code)
	}
	if w := dana.send(t, h, http.MethodPost, "/ui/api/v1/account/password", `{"current_password":"`+starting+`","new_password":"`+teammateNewPassword+`"}`); w.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", w.Code, w.Body)
	}
	ownerStream, signedOutStream, danaStream := openEvents(t, server, owner), openEvents(t, server, signedOut), openEvents(t, server, dana)
	wantEnd := func(why string, stream <-chan struct{}) {
		t.Helper()
		select {
		case <-stream:
		case <-time.After(5 * time.Second):
			t.Fatalf("the stream stayed open after %s", why)
		}
	}
	if w := signedOut.send(t, h, http.MethodPost, "/ui/logout", ""); w.Code != http.StatusOK {
		t.Fatalf("sign out: %d", w.Code)
	}
	wantEnd("sign-out", signedOutStream)
	if w := owner.send(t, h, http.MethodPost, "/ui/api/v1/teammates/remove", `{"username":"dana"}`); w.Code != http.StatusOK {
		t.Fatalf("remove: %d", w.Code)
	}
	wantEnd("the account was removed", danaStream)
	select {
	case <-ownerStream:
		t.Fatal("another session's stream ended too")
	case <-time.After(1500 * time.Millisecond):
	}
}

func TestThreadEventsProxyShape(t *testing.T) {
	h, _ := teammateHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	for _, refused := range []struct {
		session      webSession
		method, path string
		want         int
	}{
		{webSession{}, http.MethodGet, "/ui/api/v1/threads/events", http.StatusUnauthorized},
		{owner, http.MethodGet, "/ui/api/v1/threads/events?after=1", http.StatusNotFound},
		{owner, http.MethodPost, "/ui/api/v1/threads/events", http.StatusNotFound},
		{owner, http.MethodGet, "/ui/api/v1/threads/events/more", http.StatusNotFound},
	} {
		if w := refused.session.send(t, h, refused.method, refused.path, ""); w.Code != refused.want || strings.Contains(w.Body.String(), "ready") {
			t.Errorf("%s %s = %d, want %d", refused.method, refused.path, w.Code, refused.want)
		}
	}
}

// A person says from the dashboard that a ticket is open, with the same protection as any other change.
func TestThreadPresenceThroughTheDashboard(t *testing.T) {
	h, _ := teammateHandler(t)
	owner, _, _ := signInAs(t, h, "owner", teammateOperatorPassword)
	request := httptest.NewRequest(http.MethodPost, "https://factory.example/ui/api/v1/threads", strings.NewReader(`{"repository":"widget","task":"Paint"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://factory.example")
	request.Header.Set("X-CSRF-Token", owner.csrf)
	request.Header.Set("Idempotency-Key", "presence-ticket")
	request.AddCookie(owner.cookie)
	created := httptest.NewRecorder()
	h.ServeHTTP(created, request)
	var ticket struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if json.Unmarshal(created.Body.Bytes(), &ticket) != nil || ticket.Thread.ID == "" {
		t.Fatalf("create = %d %s", created.Code, created.Body)
	}
	path := "/ui/api/v1/threads/" + ticket.Thread.ID + "/presence"
	body := `{"client_id":"tab-1","state":"open"}`
	if w := owner.send(t, h, http.MethodPost, path, body); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"people":[]}` {
		t.Fatalf("open = %d %s", w.Code, w.Body)
	}
	forged := owner
	forged.csrf = "wrong"
	if w := forged.send(t, h, http.MethodPost, path, body); w.Code != http.StatusForbidden {
		t.Errorf("without the page's token = %d, want 403", w.Code)
	}
	if w := owner.send(t, h, http.MethodGet, path, ""); w.Code != http.StatusNotFound {
		t.Errorf("GET = %d, want 404", w.Code)
	}
	if w := (webSession{}).send(t, h, http.MethodPost, path, body); w.Code == http.StatusOK {
		t.Error("someone signed out was let in")
	}
}
