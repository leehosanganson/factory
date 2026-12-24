package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// finishedHandOff admits and finishes one hand-off of the operator to a notebook, and returns its job ID.
func finishedHandOff(t *testing.T, handler *Handler, notebook string) string {
	t.Helper()
	manager := handler.manager.(*restjobs.LocalManager)
	if _, _, err := manager.AdmitThreadAs("hand-off-"+notebook, "admin", restjobs.Request{Repository: notebook, Task: "Plan the bathroom"}); err != nil {
		t.Fatal(err)
	}
	claim, err := manager.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	return claim.Job.ID
}

func readDigest(t *testing.T, response *httptest.ResponseRecorder) digestResponse {
	t.Helper()
	var digest digestResponse
	if err := json.Unmarshal(response.Body.Bytes(), &digest); err != nil || response.Code != http.StatusOK {
		t.Fatalf("digest status=%d err=%v body=%s", response.Code, err, response.Body.String())
	}
	return digest
}

// TestDigestSkipsTheNotebooks reads the tickets of the week while the Worker is silent. The answer asks the Worker
// nothing, so it does not wait, and it says that there is more to ask.
func TestDigestSkipsTheNotebooks(t *testing.T) {
	handler := reminderNotebooks(t, "plan")
	finishedHandOff(t, handler, "plan")
	notebookWorkerSync(handler)
	digest := readDigest(t, operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&notebooks=skip", ""))
	if calls := notebookWorkerSync(handler).Ops; len(calls) != 0 {
		t.Fatalf("the Worker was asked %+v, want nothing", calls)
	}
	if len(digest.Review) != 1 || digest.Review[0].Notebook != "plan" || digest.Review[0].ReviewJobID != "" {
		t.Fatalf("review = %+v, want the hand-off to plan without a review link", digest.Review)
	}
	if !digest.NotebooksSkipped || digest.Reminders != nil {
		t.Fatalf("skipped = %t reminders = %v, want skipped without dated lines", digest.NotebooksSkipped, digest.Reminders)
	}
	for _, value := range []string{"", "all", "skip&notebooks=skip"} {
		if bad := operatorRequest(handler, http.MethodGet, "/v1/digest?notebooks="+value, ""); bad.Code != http.StatusBadRequest {
			t.Errorf("notebooks=%s status=%d, want 400", value, bad.Code)
		}
	}
}

// TestDigestSaysSkippedOnlyWhenThereIsMoreToAsk keeps a second request away from people it would show nothing.
func TestDigestSaysSkippedOnlyWhenThereIsMoreToAsk(t *testing.T) {
	const path = "/v1/digest?tz=UTC&notebooks=skip"
	alice := restserver.Principal{ID: "alice", Role: "submitter"}
	handler := reminderNotebooks(t, "plan")
	signedIn, token := httptest.NewRecorder(), httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(signedIn, httptest.NewRequest(http.MethodGet, path, nil), alice)
	handler.serveHTTP(token, httptest.NewRequest(http.MethodGet, path, nil), &alice)
	for name, tc := range map[string]struct {
		response *httptest.ResponseRecorder
		want     bool
	}{
		"operator":        {operatorRequest(handler, http.MethodGet, path, ""), true},
		"full answer":     {operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC", ""), false},
		"signed in":       {signedIn, true},
		"API token":       {token, false},
		"empty folder":    {operatorRequest(reminderNotebooks(t), http.MethodGet, path, ""), false},
		"no folder known": {operatorRequest(notebookTestHandler(t, new(time.Time)), http.MethodGet, path, ""), false},
	} {
		if got := readDigest(t, tc.response).NotebooksSkipped; got != tc.want {
			t.Errorf("%s: notebooks_skipped = %t, want %t", name, got, tc.want)
		}
	}
}

// TestDigestShowsWhatAnsweredInTime asks a Worker that answers one notebook and is too slow for the others.
func TestDigestShowsWhatAnsweredInTime(t *testing.T) {
	today := mondayIn(time.UTC).Format(digestDateLayout)
	handler := reminderNotebooks(t, "a", "b", "c")
	job := finishedHandOff(t, handler, "b")
	finishedHandOff(t, handler, "c")
	t.Cleanup(serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind == "working" {
			return map[string]any{"short_ids": []string{job[:8]}}, op.Notebook == "b"
		}
		return map[string]any{"reminders": []any{reminderLine("p.md", 1, "Pay", today)}}, op.Notebook == "b"
	}))
	saved := digestNotebooksBudget
	digestNotebooksBudget = 300 * time.Millisecond
	defer func() { digestNotebooksBudget = saved }()

	digest := readDigest(t, operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC", ""))
	if len(digest.Reminders) != 1 || digest.Reminders[0].Notebook != "b" {
		t.Fatalf("reminders = %+v, want the line of b although a and c are silent", digest.Reminders)
	}
	links := map[string]string{}
	for _, item := range digest.Review {
		links[item.Notebook] = item.ReviewJobID
	}
	if len(links) != 2 || links["b"] != job || links["c"] != "" {
		t.Fatalf("review links = %v, want one for b only", links)
	}
}

// TestDigestsLeaveRoomInTheNotebookQueue opens This week for many people at once while the Worker says nothing. They
// share their calls, and other calls still get in, for one notebook and in total.
func TestDigestsLeaveRoomInTheNotebookQueue(t *testing.T) {
	var names []string
	for i := range digestMaxReminderNotebooks {
		names = append(names, fmt.Sprintf("n%02d", i))
	}
	handler := reminderNotebooks(t, names...)
	operator := handler.viewerOf(restserver.Principal{ID: "admin", Role: "operator"})
	notebookWorkerSync(handler)
	saved := digestNotebooksBudget
	digestNotebooksBudget = 400 * time.Millisecond
	defer func() { digestNotebooksBudget = saved }()

	var readers sync.WaitGroup
	for range 12 {
		readers.Go(func() { operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC", "") })
	}
	for _, name := range names {
		readers.Go(func() { operator.AskNotebookForDigest(t.Context(), "working", name) })
	}
	pending := func() (total int, perNotebook map[string]int) {
		handler.notebooks.mu.Lock()
		defer handler.notebooks.mu.Unlock()
		perNotebook = map[string]int{}
		for _, op := range handler.notebooks.ops {
			perNotebook[op.notebook]++
		}
		return len(handler.notebooks.ops), perNotebook
	}
	most := 0
	done := make(chan struct{})
	go func() { readers.Wait(); close(done) }()
	for open := true; open; {
		select {
		case <-done:
			open = false
		case <-time.After(time.Millisecond):
		}
		total, perNotebook := pending()
		most = max(most, total)
		for name, calls := range perNotebook {
			if calls > 2 {
				t.Fatalf("%d calls wait for %s, want readers to share one call per question", calls, name)
			}
		}
	}
	if most != digestMaxNotebookCalls {
		t.Fatalf("at most %d calls waited, want %d of the %d the queue holds", most, digestMaxNotebookCalls, maxNotebookOps)
	}
}

// TestDigestReadersWithoutAProjectDoNotJoinItsCall opens This week for a person who may not open a notebook while the
// same question about it is on its way for somebody else.
func TestDigestReadersWithoutAProjectDoNotJoinItsCall(t *testing.T) {
	w := newLeakWorld(t)
	_, err := w.store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{Alias: limitedNotebook, Limited: true, Members: []string{"alice"}, KnownAliases: []string{"widget", limitedNotebook, openNotebook}, ChangedBy: "admin"})
	w.check(err)
	asked := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(serveNotebookWorker(w.handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind == "reminders" && op.Notebook == limitedNotebook {
			once.Do(func() { close(asked) })
			<-release
		}
		return map[string]any{"reminders": []any{reminderLine("p.md", 1, op.Notebook, leakDay(0))}}, op.Kind == "reminders"
	}))
	member := make(chan string, 1)
	go func() { member <- w.ask(leakCaller{"alice", true}, "GET", "/v1/digest?tz=UTC", "").Body.String() }()
	<-asked
	outsider := make(chan string, 1)
	go func() { outsider <- w.ask(leakCaller{"bob", true}, "GET", "/v1/digest?tz=UTC", "").Body.String() }()
	close(release)
	if body := <-outsider; strings.Contains(body, limitedNotebook) || !strings.Contains(body, openNotebook) {
		t.Fatalf("outsider digest = %s, want the open notebook only", body)
	}
	if body := <-member; !strings.Contains(body, limitedNotebook) {
		t.Fatalf("member digest = %s, want the limited notebook", body)
	}
}

// TestDigestReaderWhoLeavesDoesNotEndASharedCall closes the page of the reader who sent the question while a second
// reader waits for the same answer. The second still gets it, and the Worker is asked once.
func TestDigestReaderWhoLeavesDoesNotEndASharedCall(t *testing.T) {
	handler := reminderNotebooks(t, "plan")
	asked, release := make(chan struct{}, 8), make(chan struct{})
	t.Cleanup(serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
		asked <- struct{}{}
		<-release
		return map[string]any{"reminders": []any{reminderLine("p.md", 1, "Pay", leakDay(0))}}, true
	}))
	read := func(ctx context.Context) <-chan *httptest.ResponseRecorder {
		answer := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			response := httptest.NewRecorder()
			handler.ServeAsDashboardOperator(response, httptest.NewRequest(http.MethodGet, "/v1/digest?tz=UTC", nil).WithContext(ctx))
			answer <- response
		}()
		return answer
	}
	first, leave := context.WithCancel(t.Context())
	defer leave()
	left := read(first)
	<-asked
	stayed := read(t.Context())
	time.Sleep(20 * time.Millisecond) // Lets the second reader join. One who comes later joins the open call too.
	leave()
	select {
	case <-left:
	case <-time.After(digestNotebooksBudget / 2):
		t.Error("the reader who left still waits for the Worker")
	}
	close(release)
	if digest := readDigest(t, <-stayed); len(digest.Reminders) != 1 {
		t.Errorf("reminders = %+v, want the line for the reader who stayed", digest.Reminders)
	}
	if more := len(asked); more != 0 {
		t.Errorf("the Worker was asked %d more times, want one shared call", more)
	}
}
