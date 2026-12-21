package restapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestCommentPermissionsAndTimeline(t *testing.T) {
	h, manager := ticketHandler(t)
	id := finishedTeammateThread(t, manager, "alice", "widget", "secret request", restjobs.StatusSucceeded)
	path := "/v1/threads/" + id
	post := func(who, key, body string, want int) restjobs.ThreadEntry {
		t.Helper()
		res := keyedRequest(h, "POST", path+"/comments", body, namedPrincipalToken(who), key)
		if res.Code != want {
			t.Fatalf("%s got %d want %d: %s", who, res.Code, want, res.Body)
		}
		var got struct {
			Entry restjobs.ThreadEntry `json:"entry"`
			JobID string               `json:"started_job_id"`
		}
		if want == 200 && (json.Unmarshal(res.Body.Bytes(), &got) != nil || got.Entry.ID == "" || got.Entry.JobID != got.JobID) {
			t.Fatalf("bad response %s", res.Body)
		}
		return got.Entry
	}
	const answer = `{"body":"please use blue"}`
	post("alice", "", answer, 400)
	post("alice", "bad", `{"body":"\u0000 "}`, 400)
	post("alice", "bad", `{"body":"test","mentions":["bob"]}`, 400)
	if entry := post("bob", "one", `{"body":"looks good"}`, 200); entry.JobID != "" {
		t.Fatal("teammate started a job")
	}
	entry := post("alice", "one", answer, 200)
	if entry.JobID == "" || post("alice", "one", answer, 200).ID != entry.ID {
		t.Fatal("answer not admitted exactly once")
	}
	post("alice", "one", `{"body":"different"}`, 409)
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if note := post("alice", "two", `{"body":"later"}`, 200); note.JobID != "" || note.Delivery != "next_run" {
		t.Fatalf("running: %+v", note)
	}
	get := func(who, query string, status int) string {
		t.Helper()
		res := keyedRequest(h, "GET", path+"/entries"+query, "", namedPrincipalToken(who), "")
		if res.Code != status {
			t.Fatalf("GET %s %s: %d %s", who, query, res.Code, res.Body)
		}
		return res.Body.String()
	}
	shared := get("bob", "", 200)
	if !strings.Contains(shared, `"delivered_job_id":"`+entry.JobID+`"`) || !strings.Contains(shared, `"delivery":"delivered"`) {
		t.Fatalf("missing delivery: %s", shared)
	}
	for _, forbidden := range []string{"secret request", "hello.txt", "greeting", teammateLink, "verification", "checks"} {
		if strings.Contains(shared, forbidden) {
			t.Errorf("leaked %s: %s", forbidden, shared)
		}
	}
	for _, want := range []string{"private reply", "private question", "please use blue", "looks good", "later", `"body":"running"`} {
		if strings.Count(shared, want) != 1 {
			t.Errorf("expected one %s: %s", want, shared)
		}
	}
	var page struct {
		Entries []restjobs.ThreadEntry `json:"entries"`
		More    bool                   `json:"has_more"`
		Cursor  string                 `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(get("alice", "?limit=1", 200)), &page); err != nil || !page.More || len(page.Entries) != 1 || page.Entries[0].Body != "secret request" || page.Cursor == "" {
		t.Fatalf("page %+v %v", page, err)
	}
	if strings.Contains(get("alice", "?after="+page.Cursor, 200), "secret request") {
		t.Fatal("cursor repeated first entry")
	}
	for _, q := range []string{"?limit=101", "?limit=0", "?after=unknown", "?limit=1&limit=2"} {
		get("alice", q, 400)
	}
	retired, _, err := manager.CreateTicketAs("old", "alice", restjobs.Ticket{Repository: "retired", Task: "secret", Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	path = "/v1/threads/" + retired.Thread.ID
	get("bob", "", 200)
	post("bob", "owner", answer, 200)
	get("dana", "", 404)
	post("dana", "outsider", answer, 404)
}
func TestCommentNoticeWithholdsTeammateTitleAndBody(t *testing.T) {
	h, manager := ticketHandler(t)
	id := finishedTeammateThread(t, manager, "alice", "widget", "secret request", restjobs.StatusSucceeded)
	if _, err := manager.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	path := "/v1/threads/" + id
	response := keyedRequest(h, "POST", path+"/comments", `{"body":"private comment"}`, namedPrincipalToken("alice"), "answer")
	if response.Code != 200 || !strings.Contains(response.Body.String(), "started_job_id") {
		t.Fatalf("comment: %s", response.Body)
	}
	inbox := keyedRequest(h, "GET", "/v1/notifications", "", namedPrincipalToken("bob"), "")
	body := inbox.Body.String()
	if inbox.Code != 200 || !strings.Contains(body, id) || !strings.Contains(body, `"status":"comment"`) || strings.Contains(body, "secret request") || strings.Contains(body, "private comment") || strings.Contains(body, "title") {
		t.Fatalf("unexpected notice: %s", body)
	}
	detail := teammateGet(t, h, path, restserver.Principal{ID: "bob", Role: "submitter"})
	if detail.Code != 200 || strings.Contains(detail.Body.String(), "secret request") {
		t.Fatalf("unexpected detail: %s", detail.Body)
	}
}

func TestCommentMentionsRespectVisibility(t *testing.T) {
	h, manager := ticketHandler(t)
	ticket, _, err := manager.CreateTicketAs("old", "alice", restjobs.Ticket{Repository: "retired", Task: "secret", Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/threads/" + ticket.Thread.ID
	response := keyedRequest(h, "POST", path+"/comments", `{"body":"@aLiCe @Bob @OPS Lead @Codex @claude @Carol Chen @gone @unknown"}`, namedPrincipalToken("bob"), "note")
	var got struct{ Entry restjobs.ThreadEntry }
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &got) != nil || got.Entry.JobID != "" || len(got.Entry.Mentions) != 4 {
		t.Fatalf("comment: %s", response.Body)
	}
	page := keyedRequest(h, "GET", path+"/entries", "", namedPrincipalToken("bob"), "")
	var timeline struct {
		Choices []restjobs.Mention `json:"mention_choices"`
	}
	if json.Unmarshal(page.Body.Bytes(), &timeline) != nil || len(timeline.Choices) != 4 {
		t.Fatalf("choices: %s", page.Body)
	}
	for i, id := range []string{"alice", "bob", "ops", "codex"} {
		m := got.Entry.Mentions[i]
		if m.ID != id || !slices.Contains(timeline.Choices, m) {
			t.Fatalf("mentions %+v, choices %+v", got.Entry.Mentions, timeline.Choices)
		}
	}
}

func TestCommentRateLimit(t *testing.T) {
	h, _ := ticketHandler(t)
	ticket := createTicket(t, h, "todo", `{"repository":"widget","task":"test","start":false}`)
	for i := 0; i < 22; i++ {
		want := 200
		who := "alice"
		if i == 20 {
			want = 429
		}
		if i == 21 {
			who = "bob"
		}
		res := keyedRequest(h, "POST", "/v1/threads/"+ticket.Thread.ID+"/comments", `{"body":"hello"}`, namedPrincipalToken(who), fmt.Sprint(i))
		if res.Code != want {
			t.Fatalf("comment %d %d %s", i, res.Code, res.Body)
		}
	}
}
func TestTimelineStableTies(t *testing.T) {
	stamp := time.Now()
	snapshot := restjobs.ThreadSnapshot{Jobs: []restjobs.Snapshot{{ID: "j", CreatedAt: stamp, UpdatedAt: stamp, Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{Reply: "done"}}}}
	rows := timeline(snapshot, []restjobs.ThreadEntry{{ID: "b", CreatedAt: stamp}, {ID: "a", CreatedAt: stamp}}, true)
	for i, want := range []string{"b", "a", "j:request", "j:status:queued", "j:result", "j:status:done"} {
		if rows[i].ID != want {
			t.Fatalf("tie order %+v", rows)
		}
	}
}

func TestOnlyTheEntriesRouteAcceptsAQuery(t *testing.T) {
	for path, want := range map[string]bool{
		"/v1/threads/thr_1/entries":   true,
		"/v1/threads/entries":         false,
		"/v1/threads/thr_1/comments":  false,
		"/v1/threads/thr_1/x/entries": false,
		"/v1/threads//entries":        false,
	} {
		if got := IsEntriesPath(path); got != want {
			t.Errorf("IsEntriesPath(%q) = %v, want %v", path, got, want)
		}
	}
}
