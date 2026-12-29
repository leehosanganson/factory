package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	"log"
	"strings"
	"testing"
)

type measuredBlockers struct {
	*restjobs.LocalManager
	reads    int
	failList bool
}

func (m *measuredBlockers) GetThreadForPrincipal(id, person string) (restjobs.ThreadSnapshot, error) {
	m.reads++
	return m.LocalManager.GetThreadForPrincipal(id, person)
}
func (m *measuredBlockers) ReadyStarts(ctx context.Context) ([]restjobs.PendingStart, error) {
	if m.failList {
		return nil, errors.New("private storage failure")
	}
	return m.LocalManager.ReadyStarts(ctx)
}
func (m *measuredBlockers) ReleaseStart(restjobs.PendingStart, string) error {
	return errors.New("private release failure")
}

func TestTicketBlockerReads(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	create := func(key string) string {
		return createTicket(t, h, key, `{"task":"Check","repository":"widget","start":false}`).Thread.ID
	}
	a, b, c := create("first"), create("second"), create("third")
	for _, id := range []string{a, b} {
		if err := m.SetBlockerAs(id, c, "alice", false, true); err != nil {
			t.Fatal(err)
		}
	}
	store := &measuredBlockers{LocalManager: m}
	h.manager = store
	for _, user := range []string{"alice", "bob"} {
		store.reads = 0
		fields, err := h.viewerOf(restserver.Principal{ID: user, Role: "submitter"}).blockerFields(t.Context(), []string{a, b})
		if err != nil || store.reads != 1 || fields[a].BlockedByTitle != fields[b].BlockedByTitle || (fields[a].BlockedByTitle != "") != (user == "alice") {
			t.Errorf("%s: %v; %d reads; %v", user, fields, store.reads, err)
		}
	}
	assignAgent(t, h, a, "codex", namedPrincipalToken("alice"), "pending", 200)
	if _, err := m.CompleteThreadAs(c, "alice", false); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(old)
	for _, list := range []bool{true, false} {
		store.failList = list
		for range 4 {
			h.drainStarts(t.Context())
		}
	}
	if strings.Count(buf.String(), "\n") != 2 || strings.Contains(buf.String(), "private") || strings.Contains(buf.String(), a) || !strings.Contains(buf.String(), "read") || !strings.Contains(buf.String(), "release") {
		t.Fatalf("log %q", buf.String())
	}
}

type unreadBlockers struct{ *restjobs.LocalManager }

func (unreadBlockers) Blockers(context.Context, []string) (map[string]restjobs.BlockerLinks, error) {
	return nil, errors.New("unavailable")
}

func TestTicketBlockersFailClosed(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	a := createTicket(t, h, "test", `{"task":"Check","repository":"widget","start":false}`).Thread.ID
	h.manager = unreadBlockers{m}
	for _, path := range []string{"/v1/threads", "/v1/threads/" + a, "/v1/threads/" + a + "/blockers"} {
		r := keyedRequest(h, "GET", path, "", namedPrincipalToken("alice"), "")
		if r.Code < 500 || strings.Contains(r.Body.String(), "blocked_count") {
			t.Fatalf("%s: %d %s", path, r.Code, r.Body.String())
		}
	}
}

func TestTicketBlockersRecheck(t *testing.T) {
	for _, reason := range []string{restjobs.NeedsAssignment, restjobs.CannotStart} {
		t.Run(reason, func(t *testing.T) {
			h, m := ticketHandler(t)
			defer m.Close()
			a := createTicket(t, h, "a", `{"task":"Publish","repository":"widget","start":false}`).Thread.ID
			b := createTicket(t, h, "b", `{"task":"Check","repository":"widget","start":false}`).Thread.ID
			if err := m.SetBlockerAs(a, b, "alice", false, true); err != nil {
				t.Fatal(err)
			}
			assignAgent(t, h, a, "codex", namedPrincipalToken("alice"), "pending", 200)
			if reason == restjobs.NeedsAssignment {
				delete(h.harness.agents, "codex")
			} else {
				h.config.LivePeople = func() []Person { return nil }
			}
			if _, err := m.CompleteThreadAs(b, "alice", false); err != nil {
				t.Fatal(err)
			}
			h.drainStarts(t.Context())
			links, err := m.Blockers(t.Context(), []string{a})
			if err != nil || links[a].Reason != reason || links[a].Pending {
				t.Fatalf("%+v %v", links, err)
			}
			if n, _ := jobCount(m); n != 0 {
				t.Fatal("invalid start ran")
			}
		})
	}
}

func TestTicketBlockers(t *testing.T) {
	h, m := ticketHandler(t)
	defer m.Close()
	alice, bob := namedPrincipalToken("alice"), namedPrincipalToken("bob")
	call := func(method, path, body, token string, status int) string {
		t.Helper()
		r := keyedRequest(h, method, path, body, token, "")
		if r.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	a := createTicket(t, h, "publish", `{"task":"Publish","owner":"bob","repository":"widget","start":false}`).Thread.ID
	long := "SecretTitle" + strings.Repeat("word", 26)
	b := createTicket(t, h, "test", `{"task":"`+long+`","repository":"widget","start":false}`).Thread.ID
	c := createTicket(t, h, "review", `{"task":"Review","repository":"widget","start":false}`).Thread.ID
	path := "/v1/threads/" + a
	links := path + "/blockers"
	if body := call("GET", links, "", alice, 200); !strings.Contains(body, `"blockers":[]`) {
		t.Fatal(body)
	}
	call("PUT", links+"/bad", "", alice, 400)
	call("PUT", links+"/"+a, "", alice, 409)
	call("PUT", links+"/"+b, "", bob, 404)
	call("PUT", links+"/"+b, "", alice, 200)
	call("PUT", links+"/"+b, "", alice, 200)
	call("PUT", "/v1/threads/"+b+"/blockers/"+a, "", alice, 409)
	if body := call("GET", "/v1/threads/"+b+"/blockers", "", alice, 200); !strings.Contains(body, a) {
		t.Fatal(body)
	}
	for _, p := range []string{path, "/v1/threads"} {
		if body := call("GET", p, "", alice, 200); !strings.Contains(body, `"blocked_by_title":"SecretTitle`) {
			t.Fatal(body)
		}
	}
	for _, p := range []string{path, "/v1/threads", links, path + "/entries"} {
		if body := call("GET", p, "", bob, 200); strings.Contains(body, b) || strings.Contains(body, "SecretTitle") {
			t.Fatalf("leak through %s", p)
		}
	}
	var hidden blockerResponse
	if err := json.Unmarshal([]byte(call("GET", links, "", bob, 200)), &hidden); err != nil || len(hidden.Blockers) != 1 || hidden.Blockers[0].RelationID == "" {
		t.Fatalf("hidden: %+v %v", hidden, err)
	}
	call("PUT", links+"/"+c, "", alice, 200)
	goal := createGoalForTest(t, h, alice, `{"project":"widget","name":"Ship"}`)
	call("PUT", path+"/goal", `{"goal_id":"`+goal.ID+`"}`, alice, 200)
	call("PUT", "/v1/threads/"+b+"/goal", `{"goal_id":"`+goal.ID+`"}`, alice, 200)
	if list := call("GET", "/v1/goals?project=widget", "", alice, 200); !strings.Contains(list, goal.ID) || strings.Contains(list, "blocked_count") {
		t.Errorf("unexpected goal list %s", list)
	}
	body := call("GET", "/v1/goals/"+goal.ID, "", bob, 200)
	if strings.Contains(body, b) || strings.Contains(body, "SecretTitle") {
		t.Fatal("goal exposed a private blocker")
	}
	var detail goalDetailResponse
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Progress != (goalProgress{Total: 1, Todo: 1}) || detail.Goal.BlockedCount == nil || *detail.Goal.BlockedCount != 1 ||
		len(detail.Requests) != 1 || detail.Requests[0].ID != a || detail.Requests[0].BlockedCount != 2 {
		t.Fatalf("expected one visible ticket waiting on two private blockers: %s", body)
	}
	body = call("GET", "/v1/goals/"+goal.ID, "", alice, 200)
	if !strings.Contains(body, `"blocked_count":1`) || !strings.Contains(body, `"blocked_count":2`) {
		t.Fatal(body)
	}
	body = call("PUT", path+"/agent", `{"agent":"codex"}`, bob, 200)
	if !strings.Contains(body, `"job":null`) || !strings.Contains(body, `"start_pending":true`) {
		t.Fatal(body)
	}
	if body = call("POST", path+"/complete", "", alice, 409); !strings.Contains(body, "thread_blocked") {
		t.Fatal(body)
	}
	call("DELETE", links+"/"+hidden.Blockers[0].RelationID, "", bob, 200)
	call("DELETE", links+"/"+hidden.Blockers[0].RelationID, "", bob, 200)
	if n, _ := jobCount(m); n != 0 {
		t.Fatal("early start")
	}
	call("POST", "/v1/threads/"+c+"/complete", "", alice, 200)
	snap, err := m.GetThread(a)
	if err != nil || len(snap.Jobs) != 1 || snap.Jobs[0].Submitter != "bob" {
		t.Fatalf("release: %+v %v", snap, err)
	}
	body = call("GET", path+"/entries", "", bob, 200)
	var timeline struct{ Entries []restjobs.ThreadEntry }
	if err := json.Unmarshal([]byte(body), &timeline); err != nil {
		t.Fatal(err)
	}
	statuses := map[string]bool{}
	for _, entry := range timeline.Entries {
		if entry.Kind == "status" {
			statuses[entry.Body] = true
		}
	}
	for _, event := range []string{"Added a blocker.", "Removed a blocker.", "All blockers cleared."} {
		if !statuses[event] {
			t.Fatalf("missing %s: %s", event, body)
		}
	}
}
