package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

var teammateSeq int

const teammateLink = "https://github.com/example/widget/pull/21"

// finishedTeammateThread admits a Thread for owner with the given task and finishes
// its first Job with a pull request, changes, a reply, a question and checks.
// finishedTeammateThread finishes a Thread whose only Job asks the owner a question.
func finishedTeammateThread(t *testing.T, manager *restjobs.LocalManager, owner, repository, task string, status restjobs.Status) string {
	t.Helper()
	return finishedTeammateThreadWithQuestion(t, manager, owner, repository, task, status, &restjobs.AwaitingAnswer{Question: "private question"})
}

// answeredTeammateThread finishes a Thread whose Job is done and asks nothing.
func answeredTeammateThread(t *testing.T, manager *restjobs.LocalManager, owner, repository, task string, status restjobs.Status) string {
	t.Helper()
	return finishedTeammateThreadWithQuestion(t, manager, owner, repository, task, status, nil)
}

func finishedTeammateThreadWithQuestion(t *testing.T, manager *restjobs.LocalManager, owner, repository, task string, status restjobs.Status, question *restjobs.AwaitingAnswer) string {
	t.Helper()
	teammateSeq++
	created, _, err := manager.AdmitThreadAs(fmt.Sprintf("teammate-%d", teammateSeq), owner, restjobs.Request{Repository: repository, Task: task})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttemptForWorker("worker", "boot")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordProviderOutcomeForAttempt(claim.Attempt, restjobs.ProviderOutcome{
		Provider: "github", Repository: "example/widget", Number: 21, URL: teammateLink, Branch: "factory/branch", Commit: "abc123", State: "open",
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.RecordVerificationEvidenceForAttempt(claim.Attempt, restjobs.VerificationEvidence{
		Run:            &restjobs.RunSummary{Service: "openai", Isolation: restjobs.IsolationProcess},
		Checks:         []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationPassed}},
		Reply:          "private reply",
		Changes:        []restjobs.ChangedFile{{Path: "hello.txt", Added: 3, Deleted: 1, Preview: "+greeting"}},
		AwaitingAnswer: question,
	}); err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(claim.Attempt, status); err != nil {
		t.Fatal(err)
	}
	return created.Thread.ID
}

func teammateGet(t *testing.T, handler *Handler, path string, principal restserver.Principal) *httptest.ResponseRecorder {
	t.Helper()
	res := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, path, nil), principal)
	return res
}

// A teammate who can read a Thread gets its pull request and What changed, and
// none of the owner-only fields: reply, question, agent IDs, controls, progress or
// specification. Only the public agent label is allowed on the Thread because
// opening a detail replaces its board card.
func TestTeammateSeesPullRequestAndChangesButNotOwnerFields(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := answeredTeammateThread(t, manager, "alice", "widget", "Public title\nprivate prompt", restjobs.StatusSucceeded)
	handler := newTestHandler(t, manager, nil)

	res := teammateGet(t, handler, "/v1/threads/"+threadID, restserver.Principal{ID: "bob", Role: "submitter"})
	if res.Code != http.StatusOK {
		t.Fatalf("teammate status=%d body=%s", res.Code, res.Body.String())
	}
	body := res.Body.String()
	for _, want := range []string{`"read_only":true`, `"pull_request":{"url":"` + teammateLink + `","number":21}`, `"changes":[{"path":"hello.txt"`, `"checks":[{"name":"tests","outcome":"passed"}]`, `"title":"Public title"`} {
		if !strings.Contains(body, want) {
			t.Errorf("teammate view lacks %s: %s", want, body)
		}
	}
	for _, hidden := range []string{"private reply", "private question", "awaiting_answer", "agent_name", "requested_agent", "failure_reason", "model", "service_label", `"task"`, "waiting", "submitted_by", "recorded_progress", "recovery_state", "download", "stopping", "cancellation", "specification", "private prompt", "worker", "provider", `"run"`, "openai", "OpenAI"} {
		if strings.Contains(body, hidden) {
			t.Errorf("teammate view exposes %q: %s", hidden, body)
		}
	}
}

func TestSharedCardOnlyShowsAgentLabel(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	created, _, err := manager.AdmitThreadAs("shared", "alice", restjobs.Request{Repository: "widget", Task: "Public title\nprivate task", Agent: "internal-id"})
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHandler(t, manager, nil)
	testChoosableAgents(h, "internal-id")
	h.harness.agents["internal-id"].adapter = "claude"
	bob := restserver.Principal{ID: "bob", Role: "submitter"}
	for _, path := range []string{"/v1/threads?scope=project", "/v1/threads/" + created.Thread.ID} {
		body := teammateGet(t, h, path, bob).Body.String()
		if !strings.Contains(body, `"title":"Public title"`) {
			t.Errorf("%s: missing public title: %s", path, body)
		}
		if strings.Count(body, `"agent":"Claude Code"`) != 1 || strings.Count(body, `"run_agent":"Claude Code"`) != 1 {
			t.Errorf("%s: expected only the card label: %s", path, body)
		}
		for _, hidden := range []string{"internal-id", "agent_name", "requested_agent", "task", "failure_reason", `"run"`, "provider", "worker", "model", "service_label"} {
			if strings.Contains(body, hidden) {
				t.Errorf("%s exposes %s: %s", path, hidden, body)
			}
		}
	}
}

// The owner keeps the full owner projection, including the reply and the question.
func TestOwnerProjectionIsUnchangedByTeammateView(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := finishedTeammateThread(t, manager, "alice", "widget", "private prompt", restjobs.StatusSucceeded)
	handler := newTestHandler(t, manager, nil)

	res := teammateGet(t, handler, "/v1/threads/"+threadID, restserver.Principal{ID: "alice", Role: "submitter"})
	body := res.Body.String()
	for _, want := range []string{"private reply", "private question", `"run":{"service_label":"OpenAI","isolation":"process"}`, `"title":"private prompt"`, `"specification"`, `"read_only"`} {
		if want == `"read_only"` {
			if strings.Contains(body, want) {
				t.Errorf("owner view should not be read-only: %s", body)
			}
			continue
		}
		if !strings.Contains(body, want) {
			t.Errorf("owner view lacks %s: %s", want, body)
		}
	}
}

// A teammate sees the first line of a multi-line task as the title, never the rest.
// A one-line task is its own title, so the title is all there is to see.
func TestLiveLineVisibility(t *testing.T) {
	for _, repo := range []string{"widget", "retired"} {
		manager := newTestManager(t, managerConfig(4, 8, 8))
		thread, _, err := manager.AdmitThreadAs("line", "alice", restjobs.Request{Repository: repo, Task: "Run tests"})
		if err != nil {
			t.Fatal(err)
		}
		claim, err := manager.ClaimNextAttempt()
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.RecordStepForAttempt(claim.Attempt, restjobs.Step{Code: "testing", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		handler := newTestHandler(t, manager, nil)
		for _, finished := range []bool{false, true} {
			if finished {
				if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
					t.Fatal(err)
				}
			}
			for _, user := range []string{"alice", "bob"} {
				for _, path := range []string{"/v1/threads?scope=project", "/v1/threads/" + thread.Thread.ID} {
					res := teammateGet(t, handler, path, restserver.Principal{ID: user, Role: "submitter"})
					body := res.Body.String()
					visible := repo == "widget" || (user == "alice" && !strings.Contains(path, "?"))
					if strings.Contains(body, `"title":"Run tests"`) != visible || strings.Contains(body, `"step":{"code":"testing"`) != (visible && !finished) || strings.Contains(body, `"steps":[{"code":"testing"`) != (visible && !strings.Contains(path, "?")) {
						t.Errorf("%s %s %s finished=%v: %s", user, repo, path, finished, body)
					}
				}
			}
		}
	}
}

func TestTeammateSeesTheTitleButNotTheRestOfTheTask(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	multi := finishedTeammateThread(t, manager, "alice", "widget", "Fix the login page\nprivate details", restjobs.StatusSucceeded)
	single := finishedTeammateThread(t, manager, "alice", "widget", "private prompt", restjobs.StatusSucceeded)
	handler := newTestHandler(t, manager, nil)

	body := teammateGet(t, handler, "/v1/threads/"+multi, restserver.Principal{ID: "bob", Role: "submitter"}).Body.String()
	if !strings.Contains(body, `"title":"Fix the login page"`) || strings.Contains(body, "private details") {
		t.Errorf("multi-line teammate title: %s", body)
	}
	body = teammateGet(t, handler, "/v1/threads/"+single, restserver.Principal{ID: "bob", Role: "submitter"}).Body.String()
	if !strings.Contains(body, `"title":"private prompt"`) || strings.Contains(body, "specification") || strings.Contains(body, `"task"`) {
		t.Errorf("single-line teammate title: %s", body)
	}
}

// Teammates list the project's requests read-only, marked by owner, with pages
// that follow a cursor across every request in the project.
func TestTeammateProjectListingIsPagedAndMarked(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	finishedTeammateThread(t, manager, "alice", "widget", "alice one", restjobs.StatusSucceeded)
	finishedTeammateThread(t, manager, "alice", "widget", "alice two", restjobs.StatusSucceeded)
	finishedTeammateThread(t, manager, "carol", "widget", "carol task", restjobs.StatusSucceeded)
	handler := newTestHandler(t, manager, nil)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}

	first := teammateGet(t, handler, "/v1/threads?scope=project&limit=2", bob)
	if first.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", first.Code, first.Body.String())
	}
	var page struct {
		Threads []struct {
			Project string `json:"project"`
			Mine    bool   `json:"mine"`
			Title   string `json:"title"`
		} `json:"threads"`
		HasMore    bool   `json:"has_more"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Threads) != 2 || !page.HasMore || page.NextCursor == "" {
		t.Fatalf("first page = %+v", page)
	}
	for _, row := range page.Threads {
		if row.Project != "widget" || row.Mine || !strings.HasPrefix(row.Title, "alice ") && row.Title != "carol task" {
			t.Errorf("teammate row = %+v", row)
		}
	}
	second := teammateGet(t, handler, "/v1/threads?scope=project&limit=2&cursor="+page.NextCursor, bob)
	if second.Code != http.StatusOK || !strings.Contains(second.Body.String(), `"has_more":false`) || strings.Count(second.Body.String(), `"id"`) != 1 {
		t.Errorf("second page status=%d body=%s", second.Code, second.Body.String())
	}

	own := teammateGet(t, handler, "/v1/threads?scope=project", restserver.Principal{ID: "alice", Role: "submitter"})
	if !strings.Contains(own.Body.String(), `"mine":true`) || !strings.Contains(own.Body.String(), `"title":"alice one"`) {
		t.Errorf("owner row in project list: %s", own.Body.String())
	}
	if res := teammateGet(t, handler, "/v1/threads?scope=mine", bob); res.Code != http.StatusBadRequest {
		t.Errorf("unknown scope status=%d", res.Code)
	}
}

// A teammate's writes are refused as not found, the same as any other principal's
// Thread. None of them change the owner's Thread.
func TestTeammateWritesAreRefused(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := finishedTeammateThread(t, manager, "alice", "widget", "alice task", restjobs.StatusSucceeded)
	snapshot, err := manager.GetThread(threadID)
	if err != nil {
		t.Fatal(err)
	}
	jobID := snapshot.Jobs[0].ID
	handler := newTestHandler(t, manager, nil)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}

	for _, tc := range []struct {
		name, method, path, body string
	}{
		{"follow-up", http.MethodPost, "/v1/threads/" + threadID + "/jobs", `{"repository":"widget","task":"bob follow-up"}`},
		{"complete", http.MethodPost, "/v1/threads/" + threadID + "/complete", ""},
		{"cancel", http.MethodPost, "/v1/jobs/" + jobID + "/cancel", ""},
		{"job detail", http.MethodGet, "/v1/jobs/" + jobID, ""},
		{"download", http.MethodGet, "/v1/jobs/" + jobID + "/download", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", "bob-"+tc.name)
			handler.ServeAsDashboardSubmitter(res, req, bob)
			if res.Code != http.StatusNotFound {
				t.Errorf("%s status=%d body=%s, want 404", tc.name, res.Code, res.Body.String())
			}
		})
	}
	after, err := manager.GetThread(threadID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Thread.CompletedAt != nil || len(after.Jobs) != 1 {
		t.Errorf("teammate write changed the owner's Thread: %+v", after.Thread)
	}
}

// A Thread outside the teammate's readable projects stays invisible: the detail is
// not found and the project listing omits it.
func TestRequestOutsideReadableProjectsIsInvisible(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	retired := finishedTeammateThread(t, manager, "alice", "retired", "retired task", restjobs.StatusSucceeded)
	handler := newTestHandler(t, manager, nil)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}

	if res := teammateGet(t, handler, "/v1/threads/"+retired, bob); res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), teammateLink) {
		t.Errorf("detail status=%d body=%s", res.Code, res.Body.String())
	}
	if res := teammateGet(t, handler, "/v1/threads?scope=project", bob); strings.Contains(res.Body.String(), retired) {
		t.Errorf("project list leaked outside project: %s", res.Body.String())
	}
	if person := handler.viewerOf(bob); !person.ReadsProject("widget") || person.ReadsProject("retired") {
		t.Error("ReadsProject does not match the configured projects")
	}
	if handler.viewerOf(restserver.Principal{ID: "worker", Role: "worker"}).ReadsProject("widget") {
		t.Error("a role that is not a person was granted project reads")
	}
}

// The operator's view of a teammate's Thread keeps its redacted projection: no
// pull request, no What changed, no reply.
func TestOperatorViewOfTeammateThreadIsUnchanged(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := finishedTeammateThread(t, manager, "alice", "widget", "Alice title\nalice task", restjobs.StatusSucceeded)
	handler := newTestHandler(t, manager, nil)
	handler.config.DashboardOperatorID = "admin"

	res := httptest.NewRecorder()
	handler.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, "/v1/threads/"+threadID, nil))
	if res.Code != http.StatusOK {
		t.Fatalf("operator status=%d body=%s", res.Code, res.Body.String())
	}
	for _, hidden := range []string{teammateLink, "hello.txt", "private reply", "private question", "pull_request", "changes", "alice task"} {
		if strings.Contains(res.Body.String(), hidden) {
			t.Errorf("operator view exposes %q: %s", hidden, res.Body.String())
		}
	}
}

// A teammate never learns that the owner's agent is waiting on a question: the
// Thread reads as in progress, and the question text and the status value stay
// out of both the project listing and the detail.
func TestTeammateNeverLearnsOfAnOwnerQuestion(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := finishedTeammateThread(t, manager, "alice", "widget", "alice task", restjobs.StatusSucceeded)
	handler := newTestHandler(t, manager, nil)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}

	owner := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(owner, httptest.NewRequest(http.MethodGet, "/v1/threads", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if !strings.Contains(owner.Body.String(), `"status":"needs_answer"`) {
		t.Fatalf("owner list lost its needs_answer status: %s", owner.Body.String())
	}

	list := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(list, httptest.NewRequest(http.MethodGet, "/v1/threads?scope=project", nil), bob)
	detail := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(detail, httptest.NewRequest(http.MethodGet, "/v1/threads/"+threadID, nil), bob)
	for name, res := range map[string]*httptest.ResponseRecorder{"teammate list": list, "teammate detail": detail} {
		if res.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", name, res.Code, res.Body.String())
		}
		body := res.Body.String()
		if !strings.Contains(body, `"status":"in_progress"`) {
			t.Errorf("%s did not read as in progress: %s", name, body)
		}
		for _, leak := range []string{"needs_answer", "private question", "private reply"} {
			if strings.Contains(body, leak) {
				t.Errorf("%s leaked %q: %s", name, leak, body)
			}
		}
	}
	// The latest Job reads as running and carries nothing the owner's pending question would reveal.
	var view struct {
		Jobs []struct {
			Status       string `json:"status"`
			Verification any    `json:"verification"`
			Changes      any    `json:"changes"`
			PullRequest  any    `json:"pull_request"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	last := view.Jobs[len(view.Jobs)-1]
	if last.Status != "running" || last.Verification != nil || last.Changes != nil || last.PullRequest != nil {
		t.Errorf("latest teammate job = %+v, want running with no verification, changes or pull request", last)
	}
}

// The listing's question preview follows the Thread detail: whoever reads the question in the
// opened Thread gets it on the card, and nobody else does. The assigned owner has to be able to answer it.
func TestThreadListingQuestionFollowsDetailVisibility(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	aliceThread := finishedTeammateThread(t, manager, "alice", "widget", "alice task", restjobs.StatusSucceeded)
	adminThread := finishedTeammateThread(t, manager, "admin", "widget", "admin task", restjobs.StatusSucceeded)
	if _, err := manager.AssignThreadOwnerAs(aliceThread, "alice", false, "carol"); err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, manager, nil)
	handler.config.DashboardOperatorID = "admin"
	get := func(who, path string) string {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if who == "admin" {
			handler.ServeAsDashboardOperator(res, req)
		} else {
			handler.ServeAsDashboardSubmitter(res, req, restserver.Principal{ID: who, Role: "submitter"})
		}
		if res.Code != http.StatusOK {
			t.Fatalf("%s %s = %d %s", who, path, res.Code, res.Body.String())
		}
		return res.Body.String()
	}
	question := func(who, list, id string) (string, bool) {
		t.Helper()
		var page struct{ Threads []map[string]any }
		if err := json.Unmarshal([]byte(get(who, list)), &page); err != nil {
			t.Fatal(err)
		}
		for _, row := range page.Threads {
			if row["id"] == id {
				value, present := row["question"]
				text, _ := value.(string)
				return text, present
			}
		}
		t.Fatalf("%s does not list %s", who, id)
		return "", false
	}
	for _, tc := range []struct {
		name, who, list, thread string
		reads                   bool
	}{
		{"submitter's own list", "alice", "/v1/threads", aliceThread, true},
		{"submitter's project list", "alice", "/v1/threads?scope=project", aliceThread, true},
		{"another submitter", "bob", "/v1/threads?scope=project", aliceThread, false},
		{"assigned owner who did not submit", "carol", "/v1/threads?scope=project", aliceThread, true},
		{"assigned owner's own list", "carol", "/v1/threads", aliceThread, true},
		{"submitter on an operator's request", "alice", "/v1/threads?scope=project", adminThread, false},
		{"operator on a submitter's request", "admin", "/v1/threads", aliceThread, false},
		{"operator on their own request", "admin", "/v1/threads", adminThread, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail := get(tc.who, "/v1/threads/"+tc.thread)
			if shown := strings.Contains(detail, `"awaiting_answer":{"question":"private question"}`); shown != tc.reads {
				t.Fatalf("detail shows the question = %v, want %v", shown, tc.reads)
			}
			// The opened Thread repeats the card's preview, so opening a request never changes its card.
			var opened struct{ Thread map[string]any }
			if err := json.Unmarshal([]byte(detail), &opened); err != nil {
				t.Fatal(err)
			}
			if preview := opened.Thread["question"] == "private question"; preview != tc.reads || !tc.reads && strings.Contains(detail, "private question") {
				t.Fatalf("detail preview = %v, want %v: %s", preview, tc.reads, detail)
			}
			got, present := question(tc.who, tc.list, tc.thread)
			if present != tc.reads || tc.reads && got != "private question" {
				t.Fatalf("listing question = %q (present %v), want present %v", got, present, tc.reads)
			}
		})
	}
	if _, _, _, err := manager.AdmitThreadJobAs(aliceThread, "question-answered", "alice", restjobs.Request{Repository: "widget", Task: "use the new grammar"}); err != nil {
		t.Fatal(err)
	}
	if got, present := question("alice", "/v1/threads", aliceThread); present {
		t.Fatalf("answered Thread still lists question %q", got)
	}
	// The shared API key's plain listing is the raw page; it never carried owner text.
	if res := request(handler, http.MethodGet, "/v1/threads", "", true); strings.Contains(res.Body.String(), "private question") {
		t.Fatalf("API key listing exposes the question: %s", res.Body.String())
	}
}

// Routes that exist only for the owner, and job listings, answer 404 to a teammate
// on the dashboard bridge and on the plain submitter API.
func TestTeammateCannotReachOwnerOnlyRoutes(t *testing.T) {
	manager := newTestManager(t, managerConfig(4, 8, 8))
	threadID := finishedTeammateThread(t, manager, "alice", "widget", "alice task", restjobs.StatusSucceeded)
	snapshot, err := manager.GetThread(threadID)
	if err != nil {
		t.Fatal(err)
	}
	jobID := snapshot.Jobs[0].ID
	handler := newTestHandler(t, manager, nil)
	bob := restserver.Principal{ID: "bob", Role: "submitter"}

	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/jobs"},
		{http.MethodGet, "/v1/jobs/" + jobID + "/events"},
		{http.MethodGet, "/v1/jobs/" + jobID + "/history"},
		{http.MethodGet, "/v1/jobs/" + jobID + "/logs"},
		{http.MethodGet, "/v1/threads/" + threadID + "/events"},
		{http.MethodGet, "/v1/threads/" + threadID + "/jobs"},
		{http.MethodPost, "/v1/threads/" + threadID + "/complete"},
	} {
		t.Run("dashboard "+tc.method+" "+tc.path, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.ServeAsDashboardSubmitter(res, httptest.NewRequest(tc.method, tc.path, nil), bob)
			if res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), "alice task") {
				t.Errorf("status=%d body=%s, want 404", res.Code, res.Body.String())
			}
		})
	}

	for _, path := range []string{"/v1/threads/" + threadID, "/v1/jobs/" + jobID} {
		t.Run("plain API "+path, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.serveHTTP(res, httptest.NewRequest(http.MethodGet, path, nil), &bob)
			if res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), "alice task") {
				t.Errorf("status=%d body=%s, want 404", res.Code, res.Body.String())
			}
		})
	}
}

// A request in a project of the projects folder is open to the team, as one in a connected repository is, also while the
// Worker is away. Who cannot open the project, or a folder that is gone, still finds nothing.
func TestTeammatesReadRequestsOfTheProjectsFolder(t *testing.T) {
	w := newLeakWorld(t)
	report := func(aliases ...string) {
		projects := make([]FolderProject, 0, len(aliases))
		for _, alias := range aliases {
			projects = append(projects, FolderProject{Name: alias, State: "ready", Versioned: true})
		}
		w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: projects})
	}
	report("kitchen", limitedNotebook)
	kitchen, _ := w.run("alice", "kitchen", "Order the tiles")
	w.finish(restjobs.StatusSucceeded, "open")
	limited, _ := w.run("alice", limitedNotebook, leakMarker)
	w.finish(restjobs.StatusSucceeded, "open")
	w.limit("alice")
	reads := func(when string, caller leakCaller, thread string, want bool) {
		t.Helper()
		if code := w.ask(caller, "GET", "/v1/threads/"+thread, "").Code; (code == http.StatusOK) != want || !want && code != http.StatusNotFound {
			t.Errorf("%s, the request answers %s with %d", when, caller, code)
		}
		if listed := strings.Contains(w.must(caller, "GET", "/v1/threads?scope=project", "").Body.String(), thread); listed != want {
			t.Errorf("%s, %s finds the request in the list = %v", when, caller, listed)
		}
	}
	reads("at first", danaHere, kitchen, true)
	reads("at first", danaHere, limited, false)
	if response := w.ask(danaHere, "POST", "/v1/threads/"+kitchen+"/complete", ""); response.Code != http.StatusNotFound {
		t.Errorf("a teammate completes the request: %d", response.Code)
	}

	now := time.Now()
	w.handler.folders.now = func() time.Time { return now.Add(2 * folderReportTTL) }
	reads("with the Worker away", danaHere, kitchen, true)
	reads("with the Worker away", danaHere, limited, false)
	if response := w.ask(danaHere, "GET", "/v1/threads/"+kitchen+"/entries", ""); response.Code != http.StatusOK {
		t.Errorf("with the Worker away, the discussion answers %d", response.Code)
	}
	starts := func(when string, want int) {
		t.Helper()
		if response := w.ask(danaHere, "POST", "/v1/threads", `{"repository":"kitchen","task":"New work","start":false}`); response.Code != want {
			t.Errorf("%s, new work answers %d %s, want %d", when, response.Code, response.Body, want)
		}
	}
	starts("with the Worker away", http.StatusBadRequest)
	report("kitchen", limitedNotebook)
	starts("with the Worker back", http.StatusAccepted)

	report(limitedNotebook)
	reads("without the folder", danaHere, kitchen, false)
}
