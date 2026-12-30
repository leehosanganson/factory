package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestFailedReplyVisibleOnlyWithWholeJob(t *testing.T) {
	h, m := ticketHandler(t)
	id := finishedTeammateThread(t, m, "alice", "widget", "Check links", restjobs.StatusFailed)
	snapshot, err := m.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	job := snapshot.Jobs[0]
	full := projectSubmitterDashboardJob(job, nil)
	if full.Reply != "private reply" || full.AwaitingAnswer != nil {
		t.Fatalf("failed job: %+v", full)
	}
	for _, who := range []string{"alice", "bob"} {
		res := keyedRequest(h, "GET", "/v1/threads/"+id+"/entries", "", namedPrincipalToken(who), "")
		if res.Code != 200 || strings.Contains(res.Body.String(), "private reply") != (who == "alice") {
			t.Fatalf("%s: %d %s", who, res.Code, res.Body)
		}
	}
	data, err := json.Marshal(h.projectTeammateThreadDetail(snapshot, "bob"))
	if err != nil || strings.Contains(string(data), "private reply") || !strings.Contains(string(data), string(job.Failure().Reason())) {
		t.Fatalf("teammate detail: %s %v", data, err)
	}
}

func TestProjectDiscussionAfterReassignment(t *testing.T) {
	h, m := ticketHandler(t)
	id := finishedTeammateThread(t, m, "alice", "widget", "Title\nPrivate first task", restjobs.StatusSucceeded)
	if _, err := m.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := m.AdmitThreadJobAs(id, "again", "bob", restjobs.Request{Repository: "widget", Task: "Shared follow-up", Agent: "private-agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AssignThreadOwnerAs(id, "alice", false, ""); err != nil {
		t.Fatal(err)
	}
	for _, who := range []string{"bob", "dana"} {
		res := keyedRequest(h, "GET", "/v1/threads/"+id+"/entries", "", namedPrincipalToken(who), "")
		body := res.Body.String()
		if res.Code != 200 || !strings.Contains(body, "Shared follow-up") || !strings.Contains(body, "private reply") {
			t.Fatalf("discussion: %d %s", res.Code, body)
		}
		for _, hidden := range []string{"Private first task", "private-agent", `"author":"bob"`, "steerable_job_id"} {
			if strings.Contains(body, hidden) {
				t.Errorf("%s saw %s: %s", who, hidden, body)
			}
		}
	}
}

func TestStopComment(t *testing.T) {
	h, m := ticketHandler(t)
	th, _, err := m.AdmitThreadAs("initial", "alice", restjobs.Request{Repository: "widget", Task: "original", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	id := th.Jobs[0].ID
	path := "/v1/threads/" + th.Thread.ID + "/comments"
	post := func(who, key, body string, want int) string {
		t.Helper()
		r := keyedRequest(h, "POST", path, body, namedPrincipalToken(who), key)
		if r.Code != want {
			t.Fatalf("%s: got %d want %d: %s", body, r.Code, want, r.Body)
		}
		return r.Body.String()
	}
	for _, body := range []string{`{"body":"test","stop":true}`, `{"body":"test","stop":false}`, `{"body":"test","stop":"true","steer_job_id":"x"}`, `{"body":"test","stop":null,"steer_job_id":"x"}`} {
		post("alice", "bad", body, 400)
	}
	body := fmt.Sprintf(`{"body":"instead","stop":true,"steer_job_id":%q}`, id)
	post("bob", "stop", body, 403)
	if _, err := m.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	if got := post("alice", "stop", body, 200); !strings.Contains(got, `"delivery":"pending"`) || !strings.Contains(got, `"stop":true`) {
		t.Fatal(got)
	}
	post("alice", "stop", strings.Replace(body, "true", "false", 1), 409)
	if err := m.Finish(id, restjobs.StatusCanceled); err != nil {
		t.Fatal(err)
	}
	if got := post("alice", "stop", body, 200); !strings.Contains(got, "started_job_id") {
		t.Fatal(got)
	}
	next, err := m.ClaimNext()
	if err != nil || next.Request.Agent != "codex" {
		t.Fatalf("next %+v %v", next, err)
	}
	if err := m.Finish(next.ID, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	if got := post("alice", "late", body, 200); !strings.Contains(got, `"already_finished":true`) || !strings.Contains(got, "started_job_id") {
		t.Fatal(got)
	}
}

// Stop and send follows the Stop action: the ticket's submitter may stop any run on it, the assignee only their own.
func TestStopCommentFollowsTheStopAction(t *testing.T) {
	h, m := ticketHandler(t)
	id := finishedTeammateThread(t, m, "alice", "widget", "first", restjobs.StatusSucceeded)
	if _, err := m.AssignThreadOwnerAs(id, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	_, job, _, err := m.AdmitThreadJobAs(id, "again", "bob", restjobs.Request{Repository: "widget", Task: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	target := job.ID
	post := func(who, key string, stop bool, want int) {
		t.Helper()
		body := fmt.Sprintf(`{"body":"instead","stop":%t,"steer_job_id":%q}`, stop, target)
		if r := keyedRequest(h, "POST", "/v1/threads/"+id+"/comments", body, namedPrincipalToken(who), key); r.Code != want {
			t.Fatalf("%s stop=%t: got %d want %d: %s", who, stop, r.Code, want, r.Body)
		}
	}
	post("alice", "steer", false, 200)
	post("alice", "stop", true, 200)
	if stopping, err := m.Get(job.ID); err != nil || !stopping.CancellationRequested {
		t.Fatalf("the submitter's stop did not reach the run: %+v %v", stopping, err)
	}
	if err := m.Finish(job.ID, restjobs.StatusCanceled); err != nil {
		t.Fatal(err)
	}
	next, err := m.ClaimNext()
	if err != nil || next.Submitter != "alice" {
		t.Fatalf("next run %+v %v, want alice's", next, err)
	}
	target = next.ID
	post("bob", "not-bobs", true, 403)
	if kept, err := m.Get(next.ID); err != nil || kept.Status != restjobs.StatusRunning || kept.CancellationRequested {
		t.Fatalf("refused stop changed the run: %+v %v", kept, err)
	}
}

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
	steer := fmt.Sprintf(`{"body":"use blue","steer_job_id":%q}`, entry.JobID)
	post("alice", "steer", steer, 409)
	post("alice", "bad", `{"body":"not a task","steer_job_id":null}`, 400)
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatal(err)
	}
	post("bob", "steer", steer, 403)
	note := post("alice", "steer", steer, 200)
	if note.Kind != "steer_note" || note.JobID != "" || note.Delivery != "next_run" || note.SteerJobID != entry.JobID || post("alice", "steer", steer, 200).ID != note.ID {
		t.Fatalf("steer: %+v", note)
	}
	post("alice", "steer", `{"body":"use blue"}`, 409)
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
	if strings.Contains(shared, `"steerable_job_id"`) || !strings.Contains(get("alice", "", 200), `"steerable_job_id":"`+entry.JobID+`"`) {
		t.Fatal("incorrect steering permission")
	}
	if !strings.Contains(shared, `"delivered_job_id":"`+entry.JobID+`"`) || !strings.Contains(shared, `"delivery":"delivered"`) {
		t.Fatalf("missing delivery: %s", shared)
	}
	for _, forbidden := range []string{"secret request", "hello.txt", "greeting", teammateLink, "verification", "checks"} {
		if strings.Contains(shared, forbidden) {
			t.Errorf("leaked %s: %s", forbidden, shared)
		}
	}
	for _, want := range []string{"private reply", "private question", "please use blue", "looks good", "later", `"kind":"steer_note"`, `"body":"running"`} {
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
	post("dana", "outsider", `{"body":"@codex"}`, 404)
}
func TestCommentNoticeWithholdsTheRequestAndCommentText(t *testing.T) {
	h, manager := ticketHandler(t)
	id := finishedTeammateThread(t, manager, "alice", "widget", "Public title\nsecret request", restjobs.StatusSucceeded)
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
	if inbox.Code != 200 || !strings.Contains(body, id) || !strings.Contains(body, `"status":"comment"`) || strings.Contains(body, "secret request") || strings.Contains(body, "private comment") || !strings.Contains(body, `"title":"Public title"`) {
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

func TestUnavailableAgentStillRecognized(t *testing.T) {
	h, m := ticketHandler(t)
	id := finishedTeammateThread(t, m, "alice", "widget", "ideas", restjobs.StatusSucceeded)
	path := "/v1/threads/" + id
	page := keyedRequest(h, "GET", path+"/entries", "", namedPrincipalToken("alice"), "")
	var timeline struct {
		Choices     []restjobs.Mention `json:"mention_choices"`
		Unavailable []restjobs.Mention `json:"unavailable_agents"`
	}
	if json.Unmarshal(page.Body.Bytes(), &timeline) != nil || len(timeline.Unavailable) != 1 || timeline.Unavailable[0].ID != "claude" || slices.Contains(timeline.Choices, timeline.Unavailable[0]) {
		t.Fatalf("choices: %s", page.Body)
	}
	res := keyedRequest(h, "POST", path+"/comments", `{"body":"@claude make tickets","reply_only":true}`, namedPrincipalToken("alice"), "ask")
	var got struct{ Entry restjobs.ThreadEntry }
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil || got.Entry.JobID != "" || !slices.Equal(got.Entry.Mentions, timeline.Unavailable) || len(got.Entry.SkippedReplies) != 1 {
		t.Fatalf("comment: %s", res.Body)
	}
}

func TestReplyOnlyOnIdleTicket(t *testing.T) {
	h, m := ticketHandler(t)
	id := finishedTeammateThread(t, m, "alice", "widget", "ideas", restjobs.StatusSucceeded)
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{{Name: "helper", Adapter: "pi", Result: "idle"}}})
	post := func(key, body string, want int) {
		t.Helper()
		res := keyedRequest(h, "POST", "/v1/threads/"+id+"/comments", body, namedPrincipalToken("alice"), key)
		if res.Code != want || strings.Contains(res.Body.String(), "started_job_id") {
			t.Fatalf("%s: %d %s", key, res.Code, res.Body)
		}
	}
	post("start", `{"body":"@helper","start":true,"reply_only":true}`, 400)
	post("steer", `{"body":"@helper","steer_job_id":"job","reply_only":true}`, 400)
	post("unknown", `{"body":"@gone","reply_only":true}`, 200)
	post("note", `{"body":"@helper","start":false}`, 200)
	for range 2 {
		post("ask", `{"body":"@helper make tickets","reply_only":true}`, 200)
	}
	replies, err := m.ThreadReplies(t.Context(), id)
	if err != nil || len(replies) != 1 || replies[0].State != restjobs.ReplyPending {
		t.Fatalf("replies: %+v, %v", replies, err)
	}
}

func TestAgentReplyTimeline(t *testing.T) {
	h, m := ticketHandler(t)
	h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{
		{Name: "helper", Adapter: "pi", Result: "idle"},
		{Name: "claude", Adapter: "claude", Result: "idle"},
		{Name: "codex", Adapter: "codex", Result: "idle"},
	}})
	ticket, _, err := m.CreateTicketAs("ticket", "alice", restjobs.Ticket{Repository: "widget", Task: "task", Owner: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/threads/" + ticket.Thread.ID
	post := func(key, body string) restjobs.ThreadEntry {
		t.Helper()
		res := keyedRequest(h, "POST", path+"/comments", fmt.Sprintf(`{"body":%q}`, body), namedPrincipalToken("bob"), key)
		var got struct{ Entry restjobs.ThreadEntry }
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &got) != nil || got.Entry.JobID != "" {
			t.Fatalf("comment: %s", res.Body)
		}
		return got.Entry
	}
	type page struct {
		Entries []restjobs.ThreadEntry
		Cursor  string `json:"next_cursor"`
	}
	get := func(query string) page {
		t.Helper()
		res := keyedRequest(h, "GET", path+"/entries"+query, "", namedPrincipalToken("bob"), "")
		var p page
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &p) != nil {
			t.Fatalf("timeline: %s", res.Body)
		}
		return p
	}
	post("person", "@alice")
	if rows := get("").Entries; len(rows) != 1 || len(rows[0].Mentions) != 1 {
		t.Fatalf("person mention: %+v", rows)
	}
	trigger := post("ask", "@helper please review")
	skipped := post("skip", "@helper @claude @codex")
	want := []restjobs.SkippedReply{{Agent: "helper", Reason: "pending"}, {Agent: "claude", Reason: "not_ready"}, {Agent: "codex", Reason: "comment_limit"}}
	if !slices.Equal(skipped.SkippedReplies, want) {
		t.Fatalf("skipped: %+v", skipped)
	}
	pending := get("?limit=3")
	if len(pending.Entries) != 3 || pending.Entries[1].ID != trigger.ID {
		t.Fatalf("order: %+v", pending)
	}
	reply := pending.Entries[2]
	if reply.Kind != "agent_reply" || reply.AuthorKind != "agent" || reply.Author != "helper" || reply.AuthorName != "Pi" || reply.ReplyState != "pending" || reply.Body != "" || reply.ReplyTo != trigger.ID || reply.RequestedBy != "bob" || reply.RequestedByName != "Bob" || pending.Cursor != reply.ID {
		t.Fatalf("pending: %+v", pending)
	}
	finish := func(status restjobs.Status, body string) string {
		t.Helper()
		claim, err := m.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if task := claim.Job.Request.Task; !strings.Contains(task, `author="Bob" role="person"`) || strings.Contains(task, `author="bob"`) {
			t.Fatalf("asker by ID: %s", task)
		}
		if err := m.RecordVerificationEvidenceForAttempt(claim.Attempt, restjobs.VerificationEvidence{Reply: body}); err != nil {
			t.Fatal(err)
		}
		if err := m.FinishAttempt(claim.Attempt, status); err != nil {
			t.Fatal(err)
		}
		return "reply:" + claim.Job.ID
	}
	if id := finish(restjobs.StatusSucceeded, "Checked"); reply.ID != id {
		t.Fatalf("id %s want %s", reply.ID, id)
	}
	// The finished reply moves after comments written while it was pending.
	if rows := get("?after=" + trigger.ID).Entries; len(rows) != 2 || rows[0].ID != skipped.ID || !slices.Equal(rows[0].SkippedReplies, want) || rows[1].ID != reply.ID || !rows[1].CreatedAt.After(skipped.CreatedAt) {
		t.Fatalf("after completion: %+v", rows)
	}
	if inbox, err := m.ListNotificationsForPrincipal(context.Background(), "bob", restjobs.OpenProjects{All: true}, 0, 10); err != nil || len(inbox.Notifications) != 2 || inbox.Notifications[1].Status != restjobs.NotificationAssigned || inbox.Notifications[0].Status != restjobs.NotificationComment || inbox.Notifications[0].ThreadID != ticket.Thread.ID {
		t.Fatalf("asker inbox: %+v %v", inbox, err)
	}
	retry := post("retry", "@codex @helper again")
	if !slices.Equal(retry.SkippedReplies, []restjobs.SkippedReply{{Agent: "codex", Reason: "not_ready"}}) {
		t.Fatalf("unsupported: %+v", retry)
	}
	failedID := finish(restjobs.StatusFailed, "private failure detail")
	rows := get("").Entries
	if len(rows) != 6 || rows[3].ID != reply.ID || !rows[3].CreatedAt.After(reply.CreatedAt) || rows[3].ReplyState != "done" || rows[3].Body != "Checked" || rows[4].ID != retry.ID || rows[5].ID != failedID || rows[5].ReplyState != "failed" || rows[5].Body != "Couldn't reply." {
		t.Fatalf("terminal: %+v", rows)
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
func TestCommentClientIDMemory(t *testing.T) {
	testCommentClientID(t, newTestManager(t, managerConfig(4, 8, 8)))
}

func TestCommentClientIDSQLite(t *testing.T) { testCommentClientID(t, openRunNowStore(t)) }

func TestPostgresCommentClientID(t *testing.T) {
	store, _ := newPostgresRemoteWorkerHTTPFixture(t)
	testCommentClientID(t, store)
}

func testCommentClientID(t *testing.T, store restjobs.Manager) {
	h := ownerControlHandler(t, store)
	ticket := createTicket(t, h, "client-ticket", `{"repository":"widget","task":"Review","start":false}`)
	path := "/v1/threads/" + ticket.Thread.ID
	const id = "31a5a62f-d685-44ed-878f-f181ebcd4f38"
	post := keyedRequest(h, "POST", path+"/comments", `{"body":"Shared words"}`, namedPrincipalToken("alice"), "comment:"+id)
	if post.Code != 200 {
		t.Fatalf("post: %d %s", post.Code, post.Body)
	}
	for _, who := range []string{"alice", "bob"} {
		res := keyedRequest(h, "GET", path+"/entries", "", namedPrincipalToken(who), "")
		body := res.Body.String()
		if res.Code != 200 || !strings.Contains(body, "Shared words") || strings.Contains(body, id) != (who == "alice") || strings.Contains(body, "comment:"+id) {
			t.Errorf("%s: %d %s", who, res.Code, body)
		}
	}
}

func TestTimelineClientID(t *testing.T) {
	const id = "c5e711a8-cf02-4659-99b4-9dd515c98c93"
	comments := []restjobs.ThreadEntry{{Author: "alice", Key: "comment:" + id}, {Author: "alice", Key: "private"}, {Author: "bob", Key: "comment:" + id}}
	rows := timeline(restjobs.ThreadSnapshot{}, comments, nil, "alice")
	data, err := json.Marshal(rows)
	if err != nil || rows[0].ClientID != id || strings.Count(string(data), id) != 1 || strings.Contains(string(data), "private") {
		t.Fatal("Only the author's own browser comment should have a client ID")
	}
}

func TestTimelineStableTies(t *testing.T) {
	stamp := time.Now()
	snapshot := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{{ID: "j", CreatedAt: stamp, UpdatedAt: stamp, Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{Reply: "done"}}}}
	replies := []restjobs.ThreadReply{{JobID: "z", At: stamp}, {JobID: "c", At: stamp}}
	rows := timeline(snapshot, []restjobs.ThreadEntry{{ID: "b", CreatedAt: stamp}, {ID: "a", CreatedAt: stamp}}, replies, "alice")
	for i, want := range []string{"b", "a", "reply:c", "reply:z", "j:request", "j:status:queued", "j:result", "j:status:done"} {
		if rows[i].ID != want {
			t.Fatalf("tie order %+v", rows)
		}
	}
}

// Replies stored before Workers removed the ask marker still carry it. People
// see the question once, and never the marker.
func TestStoredReplyHidesAskMarker(t *testing.T) {
	marker := "FACTORY-ASK-" + strings.Repeat("ab", 16) + ": "
	job := restjobs.Snapshot{ID: "j", Status: restjobs.StatusSucceeded, Verification: &restjobs.VerificationEvidence{
		Reply: "Half done.\n" + marker + "Which date?", AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which date?"}}}
	bodies := func() []string {
		var out []string
		for _, row := range timeline(restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{job}}, nil, nil, "alice") {
			if row.Kind == "result" || row.Kind == "question" {
				out = append(out, row.Kind+" "+row.Body)
			}
		}
		return out
	}
	if got := bodies(); !slices.Equal(got, []string{"result Half done.", "question Which date?"}) {
		t.Fatalf("timeline = %q", got)
	}
	if got := projectSubmitterDashboardJob(job, nil); got.Reply != "Half done." || got.AwaitingAnswer.Question != "Which date?" {
		t.Fatalf("job = %q, %+v", got.Reply, got.AwaitingAnswer)
	}
	job.Verification.Reply = marker + "Which date?"
	if got := bodies(); !slices.Equal(got, []string{"question Which date?"}) {
		t.Fatalf("question-only timeline = %q", got)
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

// steerable_now says a note can reach the running agent now: only once its attempt has announced live notes.
func TestSteerableNowFollowsAnnouncement(t *testing.T) {
	h, m := ticketHandler(t)
	id := finishedTeammateThread(t, m, "alice", "widget", "first", restjobs.StatusSucceeded)
	_, job, _, err := m.AdmitThreadJobAs(id, "second", "alice", restjobs.Request{Repository: "widget", Task: "second"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := m.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	get := func(who string) string {
		t.Helper()
		res := keyedRequest(h, "GET", "/v1/threads/"+id+"/entries", "", namedPrincipalToken(who), "")
		if res.Code != 200 {
			t.Fatalf("GET %s: %d %s", who, res.Code, res.Body)
		}
		return res.Body.String()
	}
	if got := get("alice"); !strings.Contains(got, `"steerable_job_id":"`+job.ID+`"`) || strings.Contains(got, "steerable_now") {
		t.Fatalf("unannounced run: %s", got)
	}
	if err := m.AnnounceLiveNotes(claim.Attempt); err != nil {
		t.Fatal(err)
	}
	if got := get("alice"); !strings.Contains(got, `"steerable_now":true`) {
		t.Fatalf("announced run: %s", got)
	}
	if got := get("bob"); strings.Contains(got, "steerable_now") {
		t.Fatalf("teammate sees steering: %s", got)
	}
}
