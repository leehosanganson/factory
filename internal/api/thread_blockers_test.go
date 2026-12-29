package restapi

import (
	"context"
	"encoding/json"
	"errors"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"strings"
	"testing"
)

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
	body := call("GET", "/v1/goals/"+goal.ID, "", bob, 200)
	if strings.Contains(body, b) || strings.Contains(body, "SecretTitle") {
		t.Fatal("goal exposed a private blocker")
	}
	var detail goalDetailResponse
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Progress != (goalProgress{Total: 1, Todo: 1}) || detail.Goal.BlockedCount != 1 ||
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
	for _, event := range []string{"blocker_added", "blocker_removed", "unblocked"} {
		if !strings.Contains(body, event) {
			t.Fatalf("missing %s: %s", event, body)
		}
	}
}
