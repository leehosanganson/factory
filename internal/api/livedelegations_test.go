package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const delegationsPath = "/v1/folder/notebooks/plan/delegations"

// fakeResults is the agent's result as the Worker would read it, and the results it was asked to
// discard.
type fakeResults struct {
	mu        sync.Mutex
	page      projectsfolder.ResultPageText
	err       error
	read      []string
	discarded []string
}

func (f *fakeResults) ResultPage(_ context.Context, notebook, jobID, pagePath string) (projectsfolder.ResultPageText, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.read = append(f.read, notebook+"/"+jobID+"/"+pagePath)
	return f.page, f.err
}

func (f *fakeResults) Discard(_ context.Context, _, jobID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discarded = append(f.discarded, jobID)
	return nil
}

func (f *fakeResults) set(base, after string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.page = projectsfolder.ResultPageText{Base: base, After: after, Changed: base != after}
}

func (f *fakeResults) wasDiscarded(jobID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.discarded, jobID)
}

type delegationHarness struct {
	*liveHarness
	results *fakeResults
}

func newDelegationHarness(t *testing.T, text string) *delegationHarness {
	t.Helper()
	x := newLiveHarness(t, text)
	x.handler.manager = newTestManager(t, restjobs.Config{QueueCapacity: 16, MaxConcurrentJobs: 1, MaxRecords: 50, MaxEventsPerJob: 20, MaxTaskBytes: 32 << 10})
	x.handler.config.MaxTaskBytes = 32 << 10
	x.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "plan", State: "ready", Kind: "notebook"}}})
	x.handler.live.delegationPoll = time.Millisecond
	results := &fakeResults{}
	x.handler.results = results
	return &delegationHarness{liveHarness: x, results: results}
}

func selectionBody(from, to, rev int, quote, instruction string) string {
	return fmt.Sprintf(`{"page":"welcome.md","target":{"kind":"selection","from":%d,"to":%d,"rev":%d,"quote":%q},"agent":"automatic","instruction":%q,"result":"suggestions"}`, from, to, rev, quote, instruction)
}

// delegate creates a delegation and decodes it strictly.
func (x *delegationHarness) delegate(key, body string) livepage.Delegation {
	x.t.Helper()
	status, _, data := x.send("admin", http.MethodPost, delegationsPath, key, body)
	if status != http.StatusCreated {
		x.t.Fatalf("create: %d %s", status, data)
	}
	var delegation livepage.Delegation
	decodeStrict(x.t, data, &delegation)
	sameDelegationKeys(x.t, data, "response-delegation.json")
	return delegation
}

func (x *delegationHarness) get(user, id string) livepage.Delegation {
	x.t.Helper()
	status, _, data := x.send(user, http.MethodGet, delegationsPath+"/"+id, "", "")
	if status != http.StatusOK {
		x.t.Fatalf("get: %d %s", status, data)
	}
	var delegation livepage.Delegation
	decodeStrict(x.t, data, &delegation)
	return delegation
}

// await reads the delegation until it has status.
func (x *delegationHarness) await(id, status string) livepage.Delegation {
	x.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
		if delegation := x.get("admin", id); delegation.Status == status {
			return delegation
		}
	}
	x.t.Fatalf("delegation %s never became %s", id, status)
	return livepage.Delegation{}
}

func (x *delegationHarness) job(id string) restjobs.Snapshot {
	x.t.Helper()
	delegations := x.handler.live.delegations
	delegations.mu.Lock()
	jobID := delegations.byID[id].job
	delegations.mu.Unlock()
	job, err := x.handler.manager.Get(jobID)
	if err != nil {
		x.t.Fatal(err)
	}
	return job
}

func (x *delegationHarness) claim() restjobs.AttemptClaim {
	x.t.Helper()
	claim, err := x.handler.manager.ClaimNextAttempt()
	if err != nil {
		x.t.Fatal(err)
	}
	return claim
}

func (x *delegationHarness) finish(claim restjobs.AttemptClaim, status restjobs.Status) {
	x.t.Helper()
	if err := x.handler.manager.FinishAttempt(claim.Attempt, status); err != nil {
		x.t.Fatal(err)
	}
}

// sameDelegationKeys checks that a delegation has the fields of the one in a fixture: the fixture
// itself for a response, its data.delegation for an event. activity, parent_id and outcome are
// optional on both.
func sameDelegationKeys(t *testing.T, data []byte, fixture string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../docs/roadmap/live-editing-fixtures", fixture))
	if err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Data struct {
			Delegation json.RawMessage `json:"delegation"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &frame) == nil && frame.Data.Delegation != nil {
		raw = frame.Data.Delegation
	}
	keys := func(data []byte) []string {
		var object map[string]json.RawMessage
		if err := json.Unmarshal(data, &object); err != nil {
			t.Fatalf("not an object: %s", data)
		}
		var out []string
		for key := range object {
			if key != "activity" && key != "parent_id" && key != "outcome" {
				out = append(out, key)
			}
		}
		slices.Sort(out)
		return out
	}
	if got, want := keys(data), keys(raw); !slices.Equal(got, want) {
		t.Fatalf("fields %v, fixture %s has %v", got, fixture, want)
	}
}

// delegationEvent reads a delegation event of type eventType from the stream, strictly.
func delegationEvent(t *testing.T, frame sseFrame, eventType string) livepage.Delegation {
	t.Helper()
	if frame.event != eventType {
		t.Fatalf("event %s %s, want %s", frame.event, frame.data, eventType)
	}
	var event livepage.DelegationEvent
	decodeStrict(t, frame.data, &event)
	var object struct {
		Delegation json.RawMessage `json:"delegation"`
	}
	_ = json.Unmarshal(frame.data, &object)
	fixture := "event-delegation-status.json"
	if eventType == livepage.EventDelegationDone {
		fixture = "event-delegation-done.json"
	}
	sameDelegationKeys(t, object.Delegation, fixture)
	return event.Delegation
}

// nextDone skips status events, which a job that ends between two reads never sends, to the next
// other frame.
func nextDone(stream *liveStream) sseFrame {
	for {
		if frame := stream.next(); frame.event != livepage.EventDelegationStatus {
			return frame
		}
	}
}

const syncPage = "# Plan\n\nWeekly sync is on Monday.\n"

type namedClaimManager struct{ *restjobs.LocalManager }

func (m namedClaimManager) Get(id string) (restjobs.Snapshot, error) {
	job, err := m.LocalManager.Get(id)
	if job.Status != restjobs.StatusQueued {
		job.ClaimedAgent = "codex"
	}
	return job, err
}

func TestAutomaticDelegationNamesClaimOnWorkAndSuggestion(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	x.handler.manager = namedClaimManager{x.handler.manager.(*restjobs.LocalManager)}
	x.handler.harness.agents = map[string]*agentHarness{"codex": {adapter: "codex"}}
	x.open("admin")
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Change to Tuesday."))
	if created.Agent.Name != "Any agent" {
		t.Fatal(created.Agent)
	}
	claim := x.claim()
	if got := x.await(created.ID, livepage.DelegationWorking); got.Agent.Name != "Codex" {
		t.Fatal(got.Agent)
	}
	x.results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	x.finish(claim, restjobs.StatusSucceeded)
	x.await(created.ID, livepage.DelegationDone)
	got := x.open("alice")
	if len(got.Suggestions) != 1 || got.Suggestions[0].Author.Name != "Codex" {
		t.Fatal(got.Suggestions)
	}
}

func TestDelegationWithoutAnAgentIsForAnyAgent(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	x.open("admin")
	body := strings.Replace(selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Change to Tuesday."), `"agent":"automatic",`, "", 1)
	if got := x.delegate("d1", body); got.Agent.ID != automaticAgentID || got.Agent.Name != "Any agent" {
		t.Fatalf("agent %+v", got.Agent)
	}
}

func TestDelegationCreateWorkDoneOverTheStream(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)

	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Move the weekly sync to Tuesday."))
	if created.Status != livepage.DelegationQueued || created.Activity != activityQueued || created.Notebook != "plan" || created.Page != "welcome.md" ||
		created.Agent.Kind != livepage.KindAgent || created.RequestedBy.ID != "admin" || created.RequestedBy.Kind != livepage.KindPerson || !strings.HasPrefix(created.ID, "d-") {
		t.Fatalf("created %+v", created)
	}
	if got := delegationEvent(t, stream.next(), livepage.EventDelegationStatus); got.Status != livepage.DelegationQueued || got.ID != created.ID {
		t.Fatalf("queued event %+v", got)
	}
	job := x.job(created.ID)
	if job.Request.Repository != "plan" || job.Request.Agent != "" || !strings.Contains(job.Request.Task, "Move the weekly sync to Tuesday.") ||
		!strings.Contains(job.Request.Task, "> Weekly sync is on Monday.") || !strings.Contains(job.Request.Task, "Path: pages/welcome.md") {
		t.Fatalf("job request %+v", job.Request)
	}
	// A new client's snapshot lists the active delegation.
	if snapshot := x.open("alice"); len(snapshot.Delegations) != 1 || snapshot.Delegations[0].ID != created.ID {
		t.Fatalf("snapshot delegations %+v", snapshot.Delegations)
	}

	claim := x.claim()
	if got := delegationEvent(t, stream.next(), livepage.EventDelegationStatus); got.Status != livepage.DelegationWorking || got.Activity != activityRunning {
		t.Fatalf("working event %+v", got)
	}
	x.results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	x.finish(claim, restjobs.StatusSucceeded)

	frame := stream.next()
	if frame.event != livepage.EventSuggestionCreate {
		t.Fatalf("event %s %s", frame.event, frame.data)
	}
	var create livepage.SuggestionEvent
	decodeStrict(t, frame.data, &create)
	suggestion := create.Suggestion
	if suggestion.Author.ID != created.Agent.ID || suggestion.DelegationID != created.ID || suggestion.Deleted != "Monday" || suggestion.Insert != "Tuesday" || suggestion.From != 26 {
		t.Fatalf("suggestion %+v", suggestion)
	}
	done := delegationEvent(t, stream.next(), livepage.EventDelegationDone)
	if done.Status != livepage.DelegationDone || done.Outcome == nil || !slices.Equal(done.Outcome.SuggestionIDs, []string{suggestion.ID}) || done.Outcome.Message != "One change to review." {
		t.Fatalf("done %+v", done)
	}
	if got := x.get("alice", created.ID); got.Status != livepage.DelegationDone {
		t.Fatalf("get %+v", got)
	}
	// Suggestions never change the text, and the result is discarded once it became suggestions.
	if state := x.session().State(); state.Text != syncPage {
		t.Fatalf("text %q", state.Text)
	}
	for deadline := time.Now().Add(5 * time.Second); !x.results.wasDiscarded(job.ID); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the result was not discarded")
		}
	}
	if snapshot := x.open("admin"); len(snapshot.Delegations) != 0 || len(snapshot.Suggestions) != 1 {
		t.Fatalf("snapshot after done %+v %+v", snapshot.Delegations, snapshot.Suggestions)
	}
}

func TestFolderDelegationIsAppliedOnce(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	x.open("admin")
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Change to Tuesday."))
	claim := x.claim()
	x.results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	x.finish(claim, restjobs.StatusSucceeded)
	first := x.await(created.ID, livepage.DelegationDone)
	// A restart finds the work as it was before the suggestions were saved.
	delegations := x.handler.live.delegations
	delegations.mu.Lock()
	delegations.byID[created.ID].delegation.Status, delegations.byID[created.ID].delegation.Outcome = livepage.DelegationWorking, nil
	delegations.mu.Unlock()
	go x.handler.watchDelegation(created.ID)
	again := x.await(created.ID, livepage.DelegationDone)
	if got := x.open("admin").Suggestions; len(got) != 1 || again.Outcome == nil || !slices.Equal(again.Outcome.SuggestionIDs, first.Outcome.SuggestionIDs) {
		t.Fatalf("suggestions %+v, outcome %+v", got, again.Outcome)
	}
}

func TestDelegationSelectionIsMappedOrRefused(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	admin := x.open("admin")
	x.mustStep("admin", admin, 0, "s1", `[[0,"Note\n"],34]`)

	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	if created.Status != livepage.DelegationQueued {
		t.Fatalf("created %+v", created)
	}
	// The page was saved before the agent was asked, so it reads the text people see.
	if disk := x.pages.disk(); disk != "Note\n"+syncPage {
		t.Fatalf("disk %q", disk)
	}
	status, _, data := x.send("admin", http.MethodPost, delegationsPath, "d2", selectionBody(8, 33, 0, "Weekly sync is on Friday.", "Tuesday please."))
	body := wantLiveError(t, status, data, http.StatusConflict, livepage.CodeTargetChanged)
	if body.Error.Message != "The selected text changed; select it again." {
		t.Fatalf("message %q", body.Error.Message)
	}
	x.mustStep("admin", admin, 1, "s2", `[31,[1,"m"],7]`) // "Monday" -> "monday"
	status, _, data = x.send("admin", http.MethodPost, delegationsPath, "d3", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeTargetChanged)
	status, _, data = x.send("admin", http.MethodPost, delegationsPath, "d4", selectionBody(8, 33, 9, "Weekly sync is on Monday.", "Tuesday please."))
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeTargetChanged)
}

// A result that differs only in ways nobody can see ends as one without changes does.
func TestDelegationUnseenChangesAreNoChanges(t *testing.T) {
	for _, after := range []string{syncPage, "# Plan \n\nWeekly sync is on Monday.\n\n"} {
		x := newDelegationHarness(t, syncPage)
		admin := x.open("admin")
		stream := x.streamFor("admin", admin)
		x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Check the day."))
		delegationEvent(t, stream.next(), livepage.EventDelegationStatus)
		claim := x.claim()
		delegationEvent(t, stream.next(), livepage.EventDelegationStatus)
		x.results.set(syncPage, after)
		x.finish(claim, restjobs.StatusSucceeded)
		done := delegationEvent(t, stream.next(), livepage.EventDelegationDone)
		if done.Status != livepage.DelegationDone || done.Outcome == nil || len(done.Outcome.SuggestionIDs) != 0 || done.Outcome.Message != "No changes: the agent left the page as it was." {
			t.Fatalf("%q: done %+v", after, done)
		}
		if state := x.session().State(); state.Text != syncPage {
			t.Fatalf("text %q", state.Text)
		}
	}
}

func TestDelegationResultIsMappedOverStepsTypedMeanwhile(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	delegationEvent(t, stream.next(), livepage.EventDelegationStatus)
	claim := x.claim()
	delegationEvent(t, stream.next(), livepage.EventDelegationStatus)

	// While the agent works, a person adds a line above and edits the heading.
	x.mustStep("admin", admin, 0, "s1", `[[0,"Intro\n"],34]`)
	stepsOf(t, stream.next())
	x.mustStep("admin", admin, 1, "s2", `[8,[4,"Plans"],28]`)
	stepsOf(t, stream.next())
	saves := x.pages.saveCount()
	x.results.set(syncPage, "# The plan\n\nWeekly sync is on Tuesday.\n")
	x.finish(claim, restjobs.StatusSucceeded)

	// The page is saved before the result is added.
	if frame := stream.next(); frame.event != livepage.EventSaved {
		t.Fatalf("event %s, want a checkpoint first", frame.event)
	}
	if x.pages.saveCount() != saves+1 || x.pages.disk() != "Intro\n# Plans\n\nWeekly sync is on Monday.\n" {
		t.Fatalf("saves %d disk %q", x.pages.saveCount(), x.pages.disk())
	}
	var added []livepage.Suggestion
	for range 2 {
		frame := stream.next()
		var create livepage.SuggestionEvent
		decodeStrict(t, frame.data, &create)
		added = append(added, create.Suggestion)
	}
	if added[0].Status != livepage.SuggestionOutdated {
		t.Fatalf("the heading suggestion must be outdated by the person's edit: %+v", added[0])
	}
	if added[1].Status != livepage.SuggestionOpen || added[1].From != 33 || added[1].Deleted != "Monday" || added[1].Insert != "Tuesday" {
		t.Fatalf("the sync suggestion must be mapped past the new line: %+v", added[1])
	}
	done := delegationEvent(t, stream.next(), livepage.EventDelegationDone)
	if done.Outcome == nil || len(done.Outcome.SuggestionIDs) != 2 || created.ID != done.ID {
		t.Fatalf("done %+v", done)
	}
	// Keeping the suggestion is a person's step.
	path := livePath + "/suggestions/" + added[1].ID + "/keep"
	if status, _, data := x.send("admin", http.MethodPost, path, "k1", fmt.Sprintf(`{"epoch":%q}`, admin.Epoch)); status != http.StatusOK {
		t.Fatalf("keep %d %s", status, data)
	}
	if event := stepsOf(t, stream.next()); event.Steps[0].Author.ID != "admin" || x.session().State().Text != "Intro\n# Plans\n\nWeekly sync is on Tuesday.\n" {
		t.Fatalf("keep step %+v text %q", event, x.session().State().Text)
	}
}

func TestDelegationCancel(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	delegationEvent(t, stream.next(), livepage.EventDelegationStatus)
	claim := x.claim()
	delegationEvent(t, stream.next(), livepage.EventDelegationStatus)

	status, _, data := x.send("admin", http.MethodPost, delegationsPath+"/"+created.ID+"/cancel", "", "")
	if status != http.StatusOK {
		t.Fatalf("cancel %d %s", status, data)
	}
	var cancelled livepage.Delegation
	decodeStrict(t, data, &cancelled)
	if cancelled.Status != livepage.DelegationCancelled {
		t.Fatalf("cancelled %+v", cancelled)
	}
	if got := delegationEvent(t, stream.next(), livepage.EventDelegationDone); got.Status != livepage.DelegationCancelled {
		t.Fatalf("done event %+v", got)
	}
	job := x.job(created.ID)
	if !job.CancellationRequested {
		t.Fatalf("the job was not asked to stop: %+v", job)
	}
	status, _, data = x.send("admin", http.MethodPost, delegationsPath+"/"+created.ID+"/cancel", "", "")
	body := wantLiveError(t, status, data, http.StatusConflict, livepage.CodeDelegationFinished)
	if body.Error.Message != "This work already finished." {
		t.Fatalf("message %q", body.Error.Message)
	}
	// A job that still finishes adds nothing, and its result is discarded.
	x.results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	x.finish(claim, restjobs.StatusSucceeded)
	for deadline := time.Now().Add(5 * time.Second); !x.results.wasDiscarded(job.ID); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the result of a cancelled delegation was not discarded")
		}
	}
	if snapshot := x.open("admin"); len(snapshot.Suggestions) != 0 {
		t.Fatalf("suggestions %+v", snapshot.Suggestions)
	}

	// A queued delegation's job is cancelled at once.
	queued := x.delegate("d2", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	if status, _, data := x.send("admin", http.MethodPost, delegationsPath+"/"+queued.ID+"/cancel", "", ""); status != http.StatusOK {
		t.Fatalf("cancel queued %d %s", status, data)
	}
	if job := x.job(queued.ID); job.Status != restjobs.StatusCanceled {
		t.Fatalf("queued job %s", job.Status)
	}
	// A delegation is cancelled only in its own notebook.
	status, _, data = x.send("admin", http.MethodPost, "/v1/folder/notebooks/other/delegations/"+queued.ID+"/cancel", "", "")
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
}

func TestDelegationFailures(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	admin := x.open("admin")
	stream := x.streamFor("admin", admin)
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	delegationEvent(t, stream.next(), livepage.EventDelegationStatus)
	x.finish(x.claim(), restjobs.StatusFailed)
	failed := delegationEvent(t, nextDone(stream), livepage.EventDelegationDone)
	if failed.Status != livepage.DelegationFailed || failed.Activity != activityFailed || failed.Outcome != nil || created.ID != failed.ID {
		t.Fatalf("failed %+v", failed)
	}
	if snapshot := x.open("admin"); len(snapshot.Suggestions) != 0 {
		t.Fatalf("suggestions %+v", snapshot.Suggestions)
	}

	// A result that would pass the open suggestion limit is not added.
	agent := livepage.User{ID: "agent-research", Name: "Research agent", Kind: livepage.KindAgent}
	if _, err := x.session().AddSuggestions(agent, "d-0", 0, make([]livepage.SuggestionInput, livepage.MaxOpenSuggestions)); err != nil {
		t.Fatal(err)
	}
	for range livepage.MaxOpenSuggestions {
		stream.next()
	}
	created = x.delegate("d2", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	delegationEvent(t, stream.next(), livepage.EventDelegationStatus)
	x.results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	x.finish(x.claim(), restjobs.StatusSucceeded)
	full := delegationEvent(t, nextDone(stream), livepage.EventDelegationDone)
	if full.Status != livepage.DelegationFailed || full.Activity != livepage.TooManySuggestionsActivity {
		t.Fatalf("over the limit %+v", full)
	}

	// A result the Worker cannot read fails honestly.
	x.results.mu.Lock()
	x.results.err = errors.New("no result")
	x.results.mu.Unlock()
	created = x.delegate("d3", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	x.finish(x.claim(), restjobs.StatusSucceeded)
	if got := x.await(created.ID, livepage.DelegationFailed); got.Activity != activityUnread {
		t.Fatalf("unread %+v", got)
	}
}

func TestDelegationReadOnlyCaller(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	x.handler.live.canEdit = func(principal string) bool { return principal != "alice" }
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	status, _, data := x.send("alice", http.MethodPost, delegationsPath, "d2", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	wantLiveError(t, status, data, http.StatusForbidden, livepage.CodeReadOnly)
	status, _, data = x.send("alice", http.MethodPost, delegationsPath+"/"+created.ID+"/cancel", "", "")
	wantLiveError(t, status, data, http.StatusForbidden, livepage.CodeReadOnly)
	if got := x.get("alice", created.ID); got.ID != created.ID {
		t.Fatalf("a reader may read the delegation: %+v", got)
	}
}

func TestDelegationRequestChecks(t *testing.T) {
	x := newDelegationHarness(t, "# Planning\n\nIntro.\n\n## Next steps\n\n- Ship it.\n\n```\n## Not a heading\n```\n\n## Later\n\nMore.\n")
	section := `{"page":"welcome.md","target":{"kind":"section","heading_path":["Planning","Next steps"]},"agent":"","instruction":"Tighten this section.","result":"suggestions"}`
	created := x.delegate("s1", section)
	task := x.job(created.ID).Request.Task
	if !strings.Contains(task, "> ## Next steps\n>\n> - Ship it.\n>\n> ```\n> ## Not a heading\n> ```") || strings.Contains(task, "## Later") || !strings.Contains(task, "Section: Planning > Next steps") {
		t.Fatalf("section task %q", task)
	}
	// The same key and body answer the first answer; another body is refused.
	status, _, data := x.send("admin", http.MethodPost, delegationsPath, "s1", section)
	var again livepage.Delegation
	decodeStrict(t, data, &again)
	if status != http.StatusCreated || again.ID != created.ID {
		t.Fatalf("retry %d %s", status, data)
	}
	status, _, data = x.send("admin", http.MethodPost, delegationsPath, "s1", strings.Replace(section, "Tighten", "Shorten", 1))
	wantLiveError(t, status, data, http.StatusConflict, livepage.CodeIdempotencyConflict)

	sendBack := fmt.Sprintf(`{"page":"welcome.md","target":{"kind":"section","heading_path":["Planning","Next steps"]},"agent":"","instruction":"Keep it short.","result":"suggestions","parent_id":%q}`, created.ID)
	status, _, data = x.send("admin", http.MethodPost, delegationsPath, "s2", sendBack)
	wantLiveError(t, status, data, http.StatusBadRequest, livepage.CodeInvalidRequest) // the parent is still queued
	if status, _, data := x.send("admin", http.MethodPost, delegationsPath+"/"+created.ID+"/cancel", "", ""); status != http.StatusOK {
		t.Fatalf("cancel %d %s", status, data)
	}
	child := x.delegate("s3", sendBack)
	if child.ParentID != created.ID || !strings.Contains(x.job(child.ID).Request.Task, "> Tighten this section.") {
		t.Fatalf("send-back %+v %q", child, x.job(child.ID).Request.Task)
	}

	for _, test := range []struct {
		name, key, body string
		status          int
		code            string
	}{
		{"missing heading", "c1", strings.Replace(section, "Next steps", "Gone", 1), http.StatusConflict, livepage.CodeTargetChanged},
		{"pr result", "c2", strings.Replace(section, `"result":"suggestions"`, `"result":"pr"`, 1), http.StatusNotImplemented, livepage.CodeNotSupported},
		{"card", "c3", `{"target":{"kind":"card","card_id":"card-58"},"agent":"","instruction":"Fix it.","result":"pr"}`, http.StatusNotImplemented, livepage.CodeNotSupported},
		{"empty instruction", "c4", strings.Replace(section, "Tighten this section.", " ", 1), http.StatusBadRequest, livepage.CodeInvalidRequest},
		{"long instruction", "c5", strings.Replace(section, "Tighten this section.", strings.Repeat("a", 4097), 1), http.StatusBadRequest, livepage.CodeInvalidRequest},
		{"unknown agent", "c6", strings.Replace(section, `"agent":""`, `"agent":"agent-nobody"`, 1), http.StatusBadRequest, livepage.CodeInvalidRequest},
		{"unknown result", "c7", strings.Replace(section, `"result":"suggestions"`, `"result":"text"`, 1), http.StatusBadRequest, livepage.CodeInvalidRequest},
		{"unknown field", "c8", strings.Replace(section, `"result"`, `"extra":1,"result"`, 1), http.StatusBadRequest, livepage.CodeInvalidRequest},
		{"bad page", "c9", strings.Replace(section, "welcome.md", "../secret.md", 1), http.StatusBadRequest, livepage.CodeInvalidRequest},
		{"unknown parent", "c10", strings.Replace(sendBack, created.ID, "d-none", 1), http.StatusBadRequest, livepage.CodeInvalidRequest},
		{"selection without rev", "c11", `{"page":"welcome.md","target":{"kind":"selection","from":0,"to":3,"quote":"# P"},"agent":"","instruction":"x","result":"suggestions"}`, http.StatusBadRequest, livepage.CodeInvalidRequest},
		{"no key", "", section, http.StatusBadRequest, livepage.CodeInvalidRequest},
	} {
		status, _, data := x.send("admin", http.MethodPost, delegationsPath, test.key, test.body)
		if status != test.status || !strings.Contains(string(data), `"code":"`+test.code+`"`) {
			t.Errorf("%s: %d %s, want %d %s", test.name, status, data, test.status, test.code)
		}
	}
	status, _, data = x.send("admin", http.MethodGet, delegationsPath+"/d-none", "", "")
	wantLiveError(t, status, data, http.StatusNotFound, livepage.CodeNotFound)
}

func TestDelegationRoutesAreNotebookRoutes(t *testing.T) {
	for _, test := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, delegationsPath, true},
		{http.MethodGet, delegationsPath, false},
		{http.MethodGet, delegationsPath + "/d-1", true},
		{http.MethodPost, delegationsPath + "/d-1", false},
		{http.MethodPost, delegationsPath + "/d-1/cancel", true},
		{http.MethodGet, delegationsPath + "/d-1/cancel", false},
		{http.MethodPost, delegationsPath + "/d-1/other", false},
		{http.MethodPost, delegationsPath + "//cancel", false},
	} {
		if got := NotebookRouteAllowed(test.path, test.method); got != test.want {
			t.Errorf("%s %s allowed = %t, want %t", test.method, test.path, got, test.want)
		}
	}
}

func TestFindSection(t *testing.T) {
	text := "# A\n\nx\n\n## B ##\n\ny\n\n### C\n\nz\n\n## D\n\nw\n"
	for _, test := range []struct {
		path []string
		want string
		ok   bool
	}{
		{[]string{"A"}, text, true},
		{[]string{"A", "B"}, "## B ##\n\ny\n\n### C\n\nz\n\n", true},
		{[]string{"A", "B", "C"}, "### C\n\nz\n\n", true},
		{[]string{"A", "D"}, "## D\n\nw\n", true},
		{[]string{"B"}, "", false},
		{[]string{"A", "C"}, "", false},
	} {
		got, ok := findSection(text, test.path)
		if ok != test.ok || got != test.want {
			t.Errorf("%v: %q %t, want %q %t", test.path, got, ok, test.want, test.ok)
		}
	}
}
