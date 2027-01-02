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

// TestDigestSkipsTheNotebooks reads the tickets of the week without the notebooks. The answer says that there is more to ask.
func TestDigestSkipsTheNotebooks(t *testing.T) {
	handler, notes := reminderNotebooks(t, "plan")
	finishedHandOff(t, handler, "plan")
	asked := askedNotes(notes, neverAnswer)
	digest := readDigest(t, operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&notebooks=skip", ""))
	if calls := asked(); len(calls) != 0 {
		t.Fatalf("the notebooks were asked %q, want nothing", calls)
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
	handler, _ := reminderNotebooks(t, "plan")
	empty, _ := reminderNotebooks(t)
	signedIn, token := httptest.NewRecorder(), httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(signedIn, httptest.NewRequest(http.MethodGet, path, nil), alice)
	handler.serveHTTP(token, httptest.NewRequest(http.MethodGet, path, nil), &alice)
	for name, tc := range map[string]struct {
		response *httptest.ResponseRecorder
		want     bool
	}{
		"operator":     {operatorRequest(handler, http.MethodGet, path, ""), true},
		"full answer":  {operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC", ""), false},
		"signed in":    {signedIn, true},
		"API token":    {token, false},
		"no notebooks": {operatorRequest(empty, http.MethodGet, path, ""), false},
	} {
		if got := readDigest(t, tc.response).NotebooksSkipped; got != tc.want {
			t.Errorf("%s: notebooks_skipped = %t, want %t", name, got, tc.want)
		}
	}
}

// TestDigestShowsWhatAnsweredInTime has a database that answers for one notebook and is too slow for the others.
func TestDigestShowsWhatAnsweredInTime(t *testing.T) {
	today := mondayIn(time.UTC).Format(digestDateLayout)
	handler, notes := reminderNotebooks(t, "a", "b", "c")
	job := finishedHandOff(t, handler, "b")
	finishedHandOff(t, handler, "c")
	for _, name := range []string{"a", "b", "c"} {
		notes.setDated(name, reminderLine("p.md", 1, "Pay", today))
	}
	notes.waitForReview("b", job)
	notes.before = func(ctx context.Context, call, notebook string) error {
		if notebook == "b" {
			return nil
		}
		return neverAnswer(ctx, call, notebook)
	}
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

// TestDigestsShareTheirQuestions opens This week for many people at once while the database is slow. They share their
// questions, and only so many are open at a time.
func TestDigestsShareTheirQuestions(t *testing.T) {
	var names []string
	for i := range digestMaxReminderNotebooks {
		names = append(names, fmt.Sprintf("n%02d", i))
	}
	handler, notes := reminderNotebooks(t, names...)
	operator := handler.viewerOf(restserver.Principal{ID: "admin", Role: "operator"})
	saved := digestNotebooksBudget
	digestNotebooksBudget = 400 * time.Millisecond
	defer func() { digestNotebooksBudget = saved }()

	var mu sync.Mutex
	open, most := map[string]int{}, 0
	notes.before = func(ctx context.Context, call, notebook string) error {
		key, total := call+" "+notebook, 0
		mu.Lock()
		open[key]++
		for question, calls := range open {
			if total += calls; calls > 1 {
				t.Errorf("%d calls ask for %s, want one that the readers share", calls, question)
			}
		}
		most = max(most, total)
		mu.Unlock()
		defer func() { mu.Lock(); open[key]--; mu.Unlock() }()
		return neverAnswer(ctx, call, notebook)
	}
	var readers sync.WaitGroup
	for range 12 {
		readers.Go(func() { operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC", "") })
	}
	for _, name := range names {
		readers.Go(func() { operator.AskNotebookForDigest(t.Context(), "working", name) })
	}
	readers.Wait()
	if most != digestMaxNotebookCalls {
		t.Errorf("at most %d calls were open, want %d", most, digestMaxNotebookCalls)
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
	notes := w.handler.notes.(*memoryNotes)
	for _, name := range []string{limitedNotebook, openNotebook} {
		notes.setDated(name, reminderLine("p.md", 1, name, leakDay(0)))
	}
	notes.before = func(_ context.Context, call, notebook string) error {
		if call == "scan" && notebook == limitedNotebook {
			once.Do(func() { close(asked) })
			<-release
		}
		return nil
	}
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
// reader waits for the same answer. The second still gets it, and the notebook is asked once.
func TestDigestReaderWhoLeavesDoesNotEndASharedCall(t *testing.T) {
	handler, notes := reminderNotebooks(t, "plan")
	asked, release := make(chan struct{}, 8), make(chan struct{})
	notes.setDated("plan", reminderLine("p.md", 1, "Pay", leakDay(0)))
	notes.before = func(context.Context, string, string) error {
		asked <- struct{}{}
		<-release
		return nil
	}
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
		t.Error("the reader who left still waits for the notebook")
	}
	close(release)
	if digest := readDigest(t, <-stayed); len(digest.Reminders) != 1 {
		t.Errorf("reminders = %+v, want the line for the reader who stayed", digest.Reminders)
	}
	if more := len(asked); more != 0 {
		t.Errorf("the notebook was asked %d more times, want one shared call", more)
	}
}
