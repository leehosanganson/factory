package restapi

import (
	"bufio"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// leakMarker is in every text of the limited projects, so it may never reach a person who cannot open them.
const leakMarker = "xsecretx"

const (
	limitedProject  = leakMarker + "-app"
	limitedNotebook = leakMarker + "-notes"
	openNotebook    = "open-notes"
	unknownProject  = "ghost"
	unknownID       = "00000000-0000-4000-8000-000000000000"
)

// leakDatabase is what the API uses of a store, so the same tests read SQLite and PostgreSQL.
type leakDatabase interface {
	restjobs.ProofStore
	restjobs.ReturnedFileReader
	restjobs.Manager
	restjobs.ThreadStore
	restjobs.BlockerStore
	restjobs.ThreadChangeStore
	restjobs.EntryStore
	restjobs.GoalStore
	restjobs.EventStore
	restjobs.RequestTemplateStore
	restjobs.ScheduleStore
	restjobs.ScheduleBatchDispatcher
	restjobs.NotificationStore
	restjobs.LivePageStore
	restjobs.ProjectAccessStore
	restjobs.ProjectGroupStore
	restjobs.ProjectCheckPresetStore
	restjobs.AssetIDStore
	restjobs.RecoveryClassifier
	restjobs.RecoveryReader
	restjobs.WorkerSessionListingStore
	SetProjectPeople(restjobs.ProjectPeople)
	SetStopRepositoryAllowed(func(string) bool)
	SetScheduleDirectory(restjobs.ScheduleDirectory)
	CloseStore() error
}

// leakStore counts the reads of the project access and can make them fail.
type leakStore struct {
	leakDatabase
	reads atomic.Int32
	fail  atomic.Bool
	// beforeRunRead runs just before a stream reads its run.
	beforeRunRead func()
	// late runs once, after a request passed the check of the access and before it reads or changes the projects.
	late func()
	// failGroups makes only the projects unreadable.
	failGroups atomic.Bool
	// failGroupReads leaves writes available so a stream can have changes waiting.
	failGroupReads atomic.Bool
	// failAssets makes only the asset IDs unreadable.
	failAssets atomic.Bool
	// beforeClose runs after a request looked at a ticket and before it closes it.
	beforeClose func()
}

func (s *leakStore) CompleteLatestThreadAs(id, principalID string, operator bool, jobID string, issueVersion ...string) (restjobs.ThreadSnapshot, error) {
	if s.beforeClose != nil {
		s.beforeClose()
	}
	return s.leakDatabase.CompleteLatestThreadAs(id, principalID, operator, jobID, issueVersion...)
}

func (s *leakStore) EventStreamState(ctx context.Context, id string) (restjobs.Snapshot, restjobs.History, error) {
	if s.beforeRunRead != nil {
		s.beforeRunRead()
	}
	return s.leakDatabase.EventStreamState(ctx, id)
}

func (s *leakStore) StoredProjectGroups(ctx context.Context) (restjobs.ProjectAccessState, []restjobs.ProjectGroup, error) {
	s.runLate()
	if s.failGroups.Load() || s.failGroupReads.Load() {
		return restjobs.ProjectAccessState{AllOpen: true}, nil, errors.New("the database is away")
	}
	return s.leakDatabase.StoredProjectGroups(ctx)
}

func (s *leakStore) StoredCanvas(ctx context.Context, home restjobs.CanvasHome) (restjobs.ProjectAccessState, []restjobs.ProjectGroup, restjobs.Canvas, error) {
	s.runLate()
	if s.failGroups.Load() {
		return restjobs.ProjectAccessState{AllOpen: true}, nil, restjobs.Canvas{}, errors.New("the database is away")
	}
	return s.leakDatabase.StoredCanvas(ctx, home)
}

func (s *leakStore) ChangeProjectGroups(ctx context.Context, actor string, change func(context.Context, *restjobs.ProjectGroupTx) error) error {
	s.runLate()
	if s.failGroups.Load() {
		return errors.New("the database is away")
	}
	return s.leakDatabase.ChangeProjectGroups(ctx, actor, change)
}

func (s *leakStore) AssetNumbers(ctx context.Context, refs []restjobs.AssetRef) (map[restjobs.AssetRef]int64, error) {
	if s.failAssets.Load() {
		return nil, errors.New("the database is away")
	}
	return s.leakDatabase.AssetNumbers(ctx, refs)
}

func (s *leakStore) runLate() {
	if late := s.late; late != nil {
		s.late = nil
		late()
	}
}

func (s *leakStore) ProjectAccess(ctx context.Context) (restjobs.ProjectAccessState, error) {
	s.reads.Add(1)
	if s.fail.Load() {
		return restjobs.ProjectAccessState{AllOpen: true}, errors.New("the database is away")
	}
	return s.leakDatabase.ProjectAccess(ctx)
}

// leakWorld is a server where alice, bob and dana work, and one project that later opens only to alice.
type leakWorld struct {
	t       *testing.T
	store   *leakStore
	handler *Handler
	keys    int
	// open holds a ticket, a saved request and a schedule in the open project for each person.
	open map[string]leakTarget
	// targets are tickets and runs of the limited project, and holdings its goals, saved requests, schedules and events.
	targets, holdings []leakTarget
	// attempt is the one run at work, in the limited project.
	attempt restjobs.AttemptHandle
	// notes is what the limited notebook holds. See addLimitedNotebook.
	notes []leakTarget
	// worker has the calls that reached the Worker, for a world with inFolders.
	worker *leakWorker
	// agent, when set, makes every request that of the caller's connected agent.
	agent *ActingAgent
}

// leakTarget is what one call names, by ID. filled puts an ID that does not exist where a target has none.
// The second line is of a notebook: work on a passage, and a page open for live editing.
type leakTarget struct {
	proof                                                  string
	criterion, neighbor, removable, task                   string
	name, thread, job, goal, template, schedule, group     string
	event                                                  string
	asset, codeAsset, pageAsset                            string
	work, client, epoch, suggestion, comment, commentReply string
}

func (target leakTarget) filled() leakTarget {
	for _, id := range []*string{&target.criterion, &target.neighbor, &target.removable, &target.task, &target.thread, &target.job, &target.goal, &target.template, &target.schedule, &target.group, &target.event} {
		*id = cmp.Or(*id, unknownID)
	}
	for id, unknown := range map[*string]string{
		&target.proof: "missing", &target.asset: "A-999999", &target.codeAsset: "A-999999", &target.pageAsset: "A-999999",
		&target.work: "d-unknown", &target.client: "c-unknown", &target.epoch: "e-unknown",
		&target.suggestion: "s-unknown", &target.comment: "pc-unknown", &target.commentReply: "m-unknown",
	} {
		*id = cmp.Or(*id, unknown)
	}
	return target
}

// targetsOf is what the calls of a route can name.
func (w *leakWorld) targetsOf(route route) []leakTarget {
	switch route.access {
	case accessProject:
		return w.holdings
	case accessNotebook:
		return w.notes
	case accessTicket, accessJob:
		return slices.Concat(w.targets, w.notes) // Work in a notebook is a ticket too, of a project of the projects folder.
	default:
		return []leakTarget{{name: "its name"}}
	}
}

type leakCaller struct {
	id        string
	dashboard bool
}

func (c leakCaller) String() string {
	if c.id == "" {
		return "nobody signed in"
	}
	if c.dashboard {
		return c.id + " by dashboard"
	}
	return c.id + " by token"
}

// outsiders cannot open the limited project. dana never held anything there; bob created one of its tickets, is
// assigned another, and started runs in both. He also created a goal, a saved request and schedules there, and owns a
// goal of alice's.
var outsiders = []leakCaller{{"dana", true}, {"dana", false}, {"bob", true}, {"bob", false}}

// signedOut sends no token. Without a session the dashboard sends nothing here; internal/web reads that.
var signedOut = leakCaller{}

// openLeakDatabase opens PostgreSQL inside a test with Postgres in its name, which is how make test-postgres picks its
// tests, and SQLite inside any other.
func openLeakDatabase(t *testing.T) leakDatabase {
	store, _ := openLeakDatabaseWithSQL(t)
	return store
}

func openLeakDatabaseWithSQL(t *testing.T) (leakDatabase, *sql.DB) {
	t.Helper()
	config := restjobs.Config{QueueCapacity: 64, MaxConcurrentJobs: 8, MaxRecords: 128, MaxEventsPerJob: 32, MaxTaskBytes: 32 << 10}
	if strings.Contains(t.Name(), "Postgres") {
		return newPostgresAPIDatabase(t, 4, config)
	}
	path := filepath.Join(webhookPrivateDir(t), "leak.db")
	store, err := restjobs.OpenSQLiteStore(path, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return store, db
}

func newLeakWorld(t *testing.T) *leakWorld {
	return newLeakWorldWithStore(t, openLeakDatabase(t))
}

func newLeakWorldWithStore(t *testing.T, store leakDatabase) *leakWorld {
	t.Helper()
	w := &leakWorld{t: t, store: &leakStore{leakDatabase: store}, open: map[string]leakTarget{}}
	w.handler = ownerControlHandler(t, w.store)
	testChoosableAgents(w.handler, "codex", "claude")
	w.handler.config.DashboardOperatorID = "admin"
	w.handler.config.People = []Person{
		{ID: "admin", Name: "Admin", Role: "operator", Enabled: true}, {ID: "alice", Name: "Alice", Role: "submitter", Enabled: true},
		{ID: "bob", Name: "Bob", Role: "submitter", Enabled: true}, {ID: "dana", Name: "Dana", Role: "submitter", Enabled: true},
	}
	w.handler.config.MaxRequestBodyBytes, w.handler.config.MaxTaskBytes = 4096, 32<<10
	w.handler.config.RepositoryAliases[limitedProject] = struct{}{}
	w.handler.threadEvents.gap = 50 * time.Millisecond
	// A signed delivery about an issue of the limited project would start a run there.
	w.handler.config.GitHubWebhook = GitHubWebhookConfig{Secret: []byte(webhookTestSecret), TriggerLabel: "ready",
		Sources: map[string]string{"example/" + limitedProject: limitedProject}, Owners: map[string]string{"example/" + limitedProject: "alice"}}
	w.handler.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: &liveNotesFake{}}
	var err error
	w.handler.downloads, err = newJobDownloads(filepath.Join(t.TempDir(), "downloads"))
	w.check(err)
	notes, ok := store.(restjobs.NoteStore)
	if !ok {
		memory := newMemoryNotes(nil)
		delete(memory.titles, "plan")
		memory.limit = func(ctx context.Context, change restjobs.ProjectAccessChange) (restjobs.ProjectAccess, error) {
			return w.handler.manager.(restjobs.ProjectAccessStore).SetProjectAccess(ctx, change)
		}
		notes = memory
	}
	w.check(notes.CreateNotebook(t.Context(), limitedNotebook, leakMarker))
	w.check(notes.CreateNotebook(t.Context(), openNotebook, "Open notes"))
	w.handler.keepNotebooksIn(notes)
	return w
}

func (w *leakWorld) check(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *leakWorld) key() string {
	w.keys++
	return fmt.Sprintf("leak-%d", w.keys)
}

// ask sends one request, which ends at the first byte of a stream.
func (w *leakWorld) ask(caller leakCaller, method, path, body string) *httptest.ResponseRecorder {
	w.t.Helper()
	return w.askWith(caller, method, path, body, w.key(), 1)
}

// askWith is ask with the key of a create, and the revision a change to a schedule starts from.
func (w *leakWorld) askWith(caller leakCaller, method, path, body, key string, revision int) *httptest.ResponseRecorder {
	w.t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	if method != http.MethodGet {
		r.Header.Set("Idempotency-Key", key)
		r.Header.Set("If-Match", fmt.Sprintf("%q", fmt.Sprint(revision)))
	}
	recorder := httptest.NewRecorder()
	response := firstWrite{recorder, stop}
	if path == githubIssueWebhookPath {
		r.Header.Set("X-GitHub-Delivery", key)
		r.Header.Set("X-GitHub-Event", "issues")
		r.Header.Set("X-Hub-Signature-256", "sha256="+strings.Repeat("0", 64)) // Only GitHub can sign it.
	}
	switch {
	case w.agent != nil:
		w.handler.ServeAgent(response, r, map[bool]restserver.Principal{true: {ID: caller.id, Role: "operator"}, false: {ID: caller.id, Role: "submitter"}}[caller.id == "admin"], *w.agent)
	case caller == signedOut:
		w.handler.ServeHTTP(response, r)
	case !caller.dashboard:
		r.Header.Set("Authorization", "Bearer "+namedPrincipalToken(caller.id))
		w.handler.ServeHTTP(response, r)
	case caller.id == "admin":
		w.handler.ServeAsDashboardOperator(response, r)
	default:
		w.handler.ServeAsDashboardSubmitter(response, r, restserver.Principal{ID: caller.id, Role: "submitter"})
	}
	return recorder
}

// must is ask for a request that has to succeed.
func (w *leakWorld) must(caller leakCaller, method, path, body string) *httptest.ResponseRecorder {
	w.t.Helper()
	response := w.ask(caller, method, path, body)
	if response.Code >= 300 {
		w.t.Fatalf("%s %s %s %s = %d %s", caller, method, path, body, response.Code, response.Body)
	}
	return response
}

func (w *leakWorld) run(person, project, text string) (thread, job string) {
	w.t.Helper()
	created, _, err := w.store.AdmitThreadAs(w.key(), person, restjobs.Request{Repository: project, Task: text})
	w.check(err)
	return created.Thread.ID, created.Jobs[0].ID
}

// finish ends the oldest queued run with text in every field a run can hold.
func (w *leakWorld) finish(status restjobs.Status, text string) restjobs.AttemptHandle {
	claim, err := w.store.ClaimNextAttempt()
	w.check(err)
	return w.end(claim, status, text)
}

func (w *leakWorld) end(claim restjobs.AttemptClaim, status restjobs.Status, text string) restjobs.AttemptHandle {
	w.check(w.store.RecordProviderOutcomeForAttempt(claim.Attempt, restjobs.ProviderOutcome{
		Provider: "github", Repository: "example/" + text, Number: 21, URL: "https://github.com/example/" + text + "/pull/21", Branch: "factory/" + text, Commit: "abc123", State: "open",
	}))
	evidence := restjobs.VerificationEvidence{
		Checks:  []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationPassed, Detail: text, Output: text, DurationMS: 1200}},
		Reply:   text,
		Changes: []restjobs.ChangedFile{{Path: text + ".txt", Added: 3, Preview: "+" + text}},
		Notes:   []restjobs.RunNote{{Folder: openNotebook, File: text + ".md", Title: text}},
	}
	if status == restjobs.StatusFailed {
		evidence.Checks[0].Outcome = restjobs.VerificationFailed // Its detail is the failure text.
	}
	w.check(w.store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence))
	w.check(w.store.FinishAttempt(claim.Attempt, status))
	w.check(w.handler.downloads.save(w.t.Context(), claim.Job.ID, testChangeFilesZip(w.t, map[string][]byte{text + ".txt": []byte(text)})))
	return claim.Attempt
}

// created is the ID in the answer to a create, such as {"goal": {"id": ...}}.
func (w *leakWorld) created(caller leakCaller, path, body string) string {
	w.t.Helper()
	var answer map[string]json.RawMessage
	w.check(json.Unmarshal(w.must(caller, "POST", path, body).Body.Bytes(), &answer))
	for _, raw := range answer {
		var item struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &item) == nil && item.ID != "" {
			return item.ID
		}
	}
	w.t.Fatalf("POST %s returned no ID", path)
	return ""
}

func (w *leakWorld) addOpenWork() {
	for _, person := range []string{"dana", "bob"} {
		open, token := leakTarget{}, leakCaller{person, false}
		for i := range 3 {
			thread, _ := w.run(person, "widget", fmt.Sprintf("Open work %d", i))
			w.finish(restjobs.StatusSucceeded, "open")
			open.thread = thread
		}
		open.goal = w.created(token, "/v1/goals", `{"project":"widget","name":"Open goal","owner":"`+person+`","due_date":"`+leakDay(0)+`"}`)
		open.template = w.created(token, "/v1/templates", `{"project":"widget","name":"Open request","task":"Paint"}`)
		open.schedule = w.created(token, "/v1/schedules", `{"repository":"widget","task":"Open schedule","cron":"`+leakCron(-1)+`","assignee":{"kind":"person","owner":"dana"}}`)
		w.must(token, "PUT", "/v1/threads/"+open.thread+"/goal", `{"goal_id":"`+open.goal+`"}`)
		open.group = w.group(leakCaller{person, true}, person+"'s project")
		open.event = w.event(token, "widget", "Open event")
		w.open[person] = open
	}
}

// event adds an event that takes place today and every week, and returns its ID.
func (w *leakWorld) event(caller leakCaller, project, title string) string {
	w.t.Helper()
	var event eventResponse
	w.check(json.Unmarshal(w.must(caller, "POST", "/v1/events", leakEvent(project, title, 0)).Body.Bytes(), &event))
	return event.ID
}

// leakEvent is the body of a weekly event. A change to it has the revision it is based on.
func leakEvent(project, title string, revision int) string {
	body := `{"title":"` + title + `","all_day":true,"start":"` + leakDay(0) + `","end":"` + leakDay(0) + `","repeat":"week","repository":"` + project + `","place":"` + title + `","notes":"` + title + `"`
	if revision > 0 {
		body += fmt.Sprintf(`,"revision":%d`, revision)
	}
	return body + "}"
}

// leakOneDay is leakEvent for one day of an event.
func leakOneDay(project string) string {
	return strings.Replace(leakEvent(project, "Lunch", 1), `"repeat":"week",`, "", 1)
}

// leakDay is a date, for a goal that is due or a dated line, some days from today.
func leakDay(offset int) string {
	return time.Now().UTC().AddDate(0, 0, offset).Format(digestDateLayout)
}

// leakCron is midnight on the day some days from today, every year.
func leakCron(offset int) string {
	day := time.Now().UTC().AddDate(0, 0, offset)
	return fmt.Sprintf("0 0 %d %d *", day.Day(), day.Month())
}

// addLimitedWork adds the tickets while everyone may still open the project.
func (w *leakWorld) addLimitedWork() {
	bob, alice, admin := leakCaller{"bob", true}, leakCaller{"alice", true}, leakCaller{"admin", false}
	created, job := w.run("bob", limitedProject, leakMarker+" created")
	attempt := w.finish(restjobs.StatusSucceeded, leakMarker)
	w.check(w.store.SaveProof(w.t.Context(), attempt, []restjobs.ProofFile{{Proof: restjobs.Proof{Name: leakMarker, MediaType: "image/gif"}, Data: []byte("GIF89a" + leakMarker)}}))
	proofs, err := w.store.Proofs(w.t.Context(), job)
	w.check(err)
	w.targets = append(w.targets, leakTarget{proof: proofs[job][0].Key, name: "a ticket bob created", thread: created, job: job, asset: w.assetID(restjobs.AssetTicket, created)})

	assigned, _ := w.run("alice", limitedProject, leakMarker+" assigned")
	w.finish(restjobs.StatusFailed, leakMarker)
	w.must(alice, "PUT", "/v1/threads/"+assigned+"/owner", `{"owner":"bob"}`)
	var added struct {
		Job struct {
			ID string `json:"id"`
		} `json:"job"`
	}
	response := w.must(bob, "POST", "/v1/threads/"+assigned+"/jobs", `{"repository":"`+limitedProject+`","task":"`+leakMarker+`"}`)
	w.check(json.Unmarshal(response.Body.Bytes(), &added))
	w.finish(restjobs.StatusSucceeded, leakMarker)
	w.targets = append(w.targets, leakTarget{name: "a ticket assigned to bob", thread: assigned, job: added.Job.ID})

	running, runningJob := w.run("bob", limitedProject, leakMarker+" running")
	claim, err := w.store.ClaimNextAttempt()
	w.check(err)
	w.check(w.store.RecordProgressForAttempt(claim.Attempt, restjobs.ProgressSummary{Stage: "implement", State: "started"}))
	w.attempt = claim.Attempt
	w.targets = append(w.targets, leakTarget{name: "a running ticket", thread: running, job: runningJob})

	todo, _, err := w.store.CreateTicketAs(w.key(), "bob", restjobs.Ticket{Repository: limitedProject, Task: leakMarker + " todo", Criteria: []string{leakMarker, "second", "third"}})
	w.check(err)
	planned := todo.Thread.ID
	lines, err := w.store.ThreadCriteria(w.t.Context(), planned)
	w.check(err)
	text, doer := leakMarker+" task", "bob"
	tasks, err := w.store.ChangeTicketTaskAs(planned, "bob", false, restjobs.TaskChange{Do: restjobs.TaskAdd, Text: &text, Person: &doer, Key: w.key()})
	w.check(err)
	reply, err := w.store.AddComment(context.Background(), restjobs.Comment{
		ThreadID: planned, Key: w.key(), Author: "bob", Body: "@pi " + leakMarker,
		Directory: restjobs.MentionDirectory{{Mention: restjobs.Mention{Kind: "agent", ID: "pi", Name: "pi"}}},
		Reply:     &restjobs.ReplyPolicy{Repository: limitedProject, ReadyAgents: []string{"pi"}},
	})
	w.check(err)
	w.targets = append(w.targets, leakTarget{name: "a planned ticket with an agent's reply to bob", criterion: lines[0].ID, neighbor: lines[1].ID, removable: lines[2].ID, task: tasks.TaskID, thread: planned, job: w.replyJob(planned, reply.ID)})

	single, _, err := w.store.AdmitAs(w.key(), "bob", restjobs.Request{Repository: limitedProject, Task: leakMarker, IssueProvenance: &restjobs.IssueProvenance{
		Tracker: "github", SourceRepository: "example/" + leakMarker, IssueNumber: 4, Version: strings.Repeat("a", 64),
		URL: "https://github.com/example/" + leakMarker + "/issues/4", Title: leakMarker,
	}})
	w.check(err)
	w.targets = append(w.targets, leakTarget{name: "bob's run without a ticket", thread: unknownID, job: single.ID})

	token := leakCaller{"bob", false}
	mine := leakTarget{name: "what bob created"}
	mine.goal = w.created(token, "/v1/goals", `{"project":"`+limitedProject+`","name":"`+leakMarker+`","description":"`+leakMarker+`","owner":"bob","due_date":"`+leakDay(0)+`"}`)
	mine.template = w.created(token, "/v1/templates", `{"project":"`+limitedProject+`","name":"`+leakMarker+`","task":"`+leakMarker+`","agent":"codex"}`)
	mine.schedule = w.created(token, "/v1/schedules", `{"repository":"`+limitedProject+`","task":"`+leakMarker+`","cron":"`+leakCron(2)+`","assignee":{"kind":"agent","agent":"codex"}}`)
	w.must(token, "POST", "/v1/schedules/"+mine.schedule+"/run", "")
	owned := leakTarget{name: "what bob owns, uses or gave to a teammate"}
	owned.goal = w.created(alice, "/v1/goals", `{"project":"`+limitedProject+`","name":"`+leakMarker+`","owner":"bob","due_date":"`+leakDay(-1)+`"}`)
	owned.template = w.created(alice, "/v1/templates", `{"project":"`+limitedProject+`","name":"`+leakMarker+`","task":"`+leakMarker+`"}`)
	owned.schedule = w.created(token, "/v1/schedules", `{"repository":"`+limitedProject+`","task":"`+leakMarker+`","cron":"`+leakCron(2)+`","assignee":{"kind":"person","owner":"alice"}}`)
	w.must(token, "POST", "/v1/schedules/"+owned.schedule+"/run", "")
	mine.event, owned.event = w.event(token, limitedProject, leakMarker), w.event(alice, limitedProject, leakMarker)
	// A project is as hidden as its main folder, also what is open in it. Without one only its maker and the admin see it.
	mine.group = w.group(bob, leakMarker, limitedProject, "widget")
	owned.group = w.group(alice, leakMarker)
	w.must(bob, "PUT", projectCanvas(mine.group), movedBody(card(limitedProject, "page:"+leakMarker+".md", 1, 1), card("widget", "", 2, 2)))
	mine.asset, owned.asset = w.assetID(restjobs.AssetTicket, created), w.assetID(restjobs.AssetSchedule, mine.schedule)
	mine.codeAsset, owned.codeAsset = w.assetID(restjobs.AssetCode, limitedProject), w.assetID(restjobs.AssetTicket, assigned)
	mine.pageAsset, owned.pageAsset = w.assetID(restjobs.AssetPage, limitedNotebook+"/"+leakMarker+".md"), w.assetID(restjobs.AssetPicture, limitedNotebook+"/"+leakMarker+".png")
	w.holdings = append(w.holdings, mine, owned)
	for i := range w.targets {
		w.targets[i].goal = mine.goal
	}
	if len(w.notes) > 0 {
		group := w.group(bob, leakMarker, limitedNotebook)
		for i := range w.notes {
			w.notes[i].group = group // A new notebook names the project it is for.
		}
	}
	for _, id := range []string{created, assigned, running, planned} {
		path := "/v1/threads/" + id
		w.must(admin, "PUT", path+"/labels", `{"labels":["`+leakMarker+`"]}`)
		w.must(admin, "PUT", path+"/priority", `{"priority":"urgent"}`)
		w.must(admin, "PUT", path+"/due-date", `{"due_date":"2027-01-02","start_date":"2027-01-01"}`)
		w.must(admin, "PUT", path+"/goal", `{"goal_id":"`+mine.goal+`"}`)
		w.must(alice, "POST", path+"/comments", `{"body":"`+leakMarker+`"}`)
	}
}

func (w *leakWorld) assetID(kind, name string) string {
	w.t.Helper()
	ref := restjobs.AssetRef{Kind: kind, Ref: name}
	numbers, err := w.store.leakDatabase.AssetNumbers(context.Background(), []restjobs.AssetRef{ref})
	w.check(err)
	return assetID(numbers[ref])
}

func (w *leakWorld) replyJob(thread, entry string) string {
	w.t.Helper()
	replies, err := w.store.ThreadReplies(context.Background(), thread)
	w.check(err)
	for _, reply := range replies {
		if reply.TriggerEntryID == entry {
			return reply.JobID
		}
	}
	w.t.Fatal("the comment started no reply")
	return ""
}

func (w *leakWorld) limit(members ...string) {
	w.t.Helper()
	for _, alias := range []string{limitedProject, limitedNotebook} {
		state, err := w.store.leakDatabase.ProjectAccess(context.Background())
		w.check(err)
		_, err = w.store.SetProjectAccess(context.Background(), restjobs.ProjectAccessChange{
			Alias: alias, Limited: true, Members: members, Revision: state.Projects[alias].Revision,
			KnownAliases: []string{"widget", limitedProject, limitedNotebook, openNotebook}, ChangedBy: "admin",
		})
		w.check(err)
	}
}

// background lets the server meet what bob left in the limited project once he cannot open it: a queued run that fails
// with its reason, and schedules that are paused with theirs.
func (w *leakWorld) background() {
	w.t.Helper()
	for {
		if _, err := w.store.ClaimNextAttempt(); errors.Is(err, restjobs.ErrNoQueuedJobs) {
			break
		} else {
			w.check(err)
		}
	}
	refused, err := w.store.Get(w.targets[len(w.targets)-1].job)
	w.check(err)
	if refused.Failure() != restjobs.FailureAccess {
		w.t.Fatalf("bob's queued run = %+v, want it refused", refused)
	}
	due, err := w.store.GetSchedule(w.holdings[0].schedule)
	w.check(err)
	w.check(w.store.DispatchDueScheduleOccurrences(w.t.Context(), due.NextOccurrence(), 10))
	for _, holding := range w.holdings {
		if schedule, err := w.store.GetSchedule(holding.schedule); err != nil || schedule.PauseReason == "" {
			w.t.Fatalf("schedule = %+v, %v, want it paused with a reason", schedule, err)
		}
	}
}

// leakCall is one request of a route. The path and body name what the limited project holds: {thread}, {job}, {goal},
// {template}, {schedule}, {event}, {group}, {project} and {notebook}, and for a notebook {work}, {client}, {epoch}, {suggestion},
// {comment} and {reply}. Each is also sent with a name that does not exist. {open},
// {openTemplate}, {openSchedule}, {openEvent} and {openGroup} are the caller's own in the open project.
type leakCall struct{ path, body string }

// leakAnswers are the routes in leakExamples that answer an outsider, with what they answered before the limited project
// held anything. The first body of a call counts. Every other call of an outsider is refused, and so is every call of
// someone signed out, unless the route is public.
var leakAnswers = []string{
	"GET /healthz", "GET /readyz", "GET /v1/people", "GET /v1/browser-push", "POST /v1/browser-push",
	"GET /v1/goals", "GET /v1/templates", // For one project. That of a missing project is empty.
}

// leakReaders are the tests that read a route whose answer is a list, a stream or a name, by method and path.
// TestLeakReadersReadTheirRoutes checks that they do.
var leakReaders = map[string]func(*testing.T){
	"GET /v1/threads":                       TestListsOfLimitedProjects,
	"GET /v1/threads/events":                TestStreamsStopWhenAccessIsLost,
	"GET /v1/jobs":                          TestListsOfLimitedProjects,
	"GET /v1/digest":                        TestDigestOfLimitedProjects,
	"GET /v1/usage":                         TestUsageOfLimitedProjects,
	"GET /v1/notifications":                 TestInboxOfLimitedProjects,
	"GET /v1/project-groups":                TestProjectGroupsOfLimitedFolders,
	"GET /v1/assets":                        TestAssetsOfLimitedProjects,
	"GET /v1/assets/{id}/content/{version}": TestReturnedFileAccess,
	// A folder of a project has its cards there, so also a member finds none of the limited ones at these.
	"GET /v1/project-folders/{alias}/canvas":    TestCanvasOfLimitedFolders,
	"PUT /v1/project-folders/{alias}/canvas":    TestCanvasOfLimitedFolders,
	"DELETE /v1/project-folders/{alias}/canvas": TestCanvasOfLimitedFolders,
	"GET /v1/schedules":                         TestHoldingsOfLimitedProjects,
	"GET /v1/calendar":                          TestCalendarOfLimitedProjects,
	"GET /v1/users/{kind}/{id}/work":            TestUserWorkOfLimitedProjects,
	"GET /v1/folder/notebooks":                  TestListsOfLimitedNotebooks,
	"POST /v1/folder/notebooks":                 TestANewDatabaseNotebookIsItsMakers,
	"GET /v1/folder/notebooks/search":           TestSearchOfLimitedNotebooks,
	"GET /v1/folder/notebooks/working":          TestListsOfLimitedNotebooks,
}

// leakExamples has the calls of every other route, by method and path. A change to a route adds its calls here, and a
// new route that is in neither list fails TestLimitedProjectsAnswerLikeMissingOnes.
var leakExamples = map[string][]leakCall{
	"GET /v1/projects/{alias}/github-issues":  {{path: "/v1/projects/{project}/github-issues"}},
	"POST /v1/projects/{alias}/github-issues": {{path: "/v1/projects/{project}/github-issues", body: `{"repository":"octo/gadgets","id":101,"number":1}`}},

	// Anyone.
	"GET /healthz":           {{}},
	"GET /readyz":            {{}},
	"POST " + workerJoinPath: {{body: `{"code":"{project}","key":"{project}","name":"{project}"}`}},
	// Only that an unsigned delivery is refused. background_access_test.go reads the signed ones.
	"POST " + githubIssueWebhookPath: {
		{body: `{"action":"labeled","label":{"name":"ready"},"issue":{"number":4,"title":"Paint","state":"open","labels":[{"name":"ready"}]},"repository":{"full_name":"example/{project}"}}`},
	},

	// Every signed-in person.
	"GET /v1/people": {{}},
	// An agent belongs to the whole server. Its name says nothing about a project.
	"GET /v1/agents/{agent}": {{path: "/v1/agents/{project}"}},
	"GET /v1/browser-push":   {{}},
	"POST /v1/browser-push":  {{body: `{"action":"unsubscribe","endpoint":"https://push.example/{project}"}`}},

	// Only an admin.
	"GET /v1/operations":                    {{}, {path: "/v1/operations?project={project}"}},
	"GET /v1/worker-sessions":               {{}, {path: "/v1/worker-sessions?limit=5"}},
	"GET /v1/harness":                       {{}},
	"POST /v1/harness":                      {{body: `{"agent":"codex","enabled":true}`}},
	"GET /v1/compute":                       {{}},
	"POST /v1/worker-codes":                 {{}},
	"GET /v1/worker-codes/{id}":             {{path: "/v1/worker-codes/{project}"}},
	"GET /v1/joined-compute":                {{}},
	"DELETE /v1/joined-compute/{id}":        {{path: "/v1/joined-compute/{project}"}},
	"PATCH /v1/compute/{id}":                {{path: "/v1/compute/{project}", body: `{"paused":true}`}},
	"DELETE /v1/compute/{id}":               {{path: "/v1/compute/{project}"}},
	"GET /v1/phone-alerts":                  {{}},
	"POST /v1/phone-alerts":                 {{body: `{"action":"test"}`}},
	"GET /v1/projects/access":               {{}},
	"PUT /v1/projects/{alias}/access":       {{path: "/v1/projects/{project}/access", body: `{"limited":false,"members":[],"revision":1}`}, {path: "/v1/projects/{notebook}/access", body: `{"limited":true,"members":["dana"],"revision":1}`}},
	"GET /v1/projects/{alias}/checks":       {{path: "/v1/projects/{project}/checks"}, {path: "/v1/projects/{notebook}/checks"}},
	"PUT /v1/projects/{alias}/checks":       {{path: "/v1/projects/{project}/checks", body: `{"checks":[]}`}},
	"GET /v1/github":                        {{}},
	"DELETE /v1/github":                     {{}},
	"POST /v1/github/token":                 {{body: `{"token":"none"}`}},
	"POST /v1/github/projects":              {{body: `{"repository":"example/{project}"}`}},
	"DELETE /v1/github/projects/{alias...}": {{path: "/v1/github/projects/{project}"}},
	"GET /v1/git/projects":                  {{}},
	"POST /v1/git/projects":                 {{body: `{"url":"https://git.example/{project}.git"}`}},
	"DELETE /v1/git/projects/{alias...}":    {{path: "/v1/git/projects/{project}"}},
	"GET /v1/intake":                        {{}},
	"PUT /v1/intake/{alias?}":               {{path: "/v1/intake/{project}", body: `{"enabled":true,"owner":"alice"}`}},
	"PUT /v1/intake/{alias...}":             {{path: "/v1/intake/{project}/more", body: `{"enabled":true}`}},
	"GET " + anyNotebook + "/move":          {{path: secretNotes + "/move"}},
	"GET " + anyNotebook + "/move-check":    {{path: secretNotes + "/move-check"}},
	"GET /v1/folder/projects":               {{}},
	"POST /v1/folder/projects/{action...}":  {{path: "/v1/folder/projects/create", body: `{"name":"{project}"}`}, {path: "/v1/folder/projects/{project}/remove"}},
	"GET /v1/folder/actions/{id...}":        {{path: "/v1/folder/actions/{job}"}},
	"GET /v1/goals/{path...}":               {{path: "/v1/goals/{goal}/more"}},
	"PUT /v1/goals/{path...}":               {{path: "/v1/goals/{goal}/more", body: `{"name":"Ship"}`}},
	"DELETE /v1/goals/{path...}":            {{path: "/v1/goals/{goal}/more"}},

	// Only a Worker.
	"POST /v1/worker/probe":                              {{}},
	"POST /v1/worker/cleanup":                            {{body: `{"id":"{thread}"}`}, {body: `{"id":"{job}"}`}},
	"POST /v1/worker/delivery":                           {{body: `{"worker_id":"mine","boot_id":"mine"}`}},
	"POST /v1/worker/claims":                             {{body: `{"claim_id":"mine","worker_id":"mine","boot_id":"mine","repositories":["{project}"],"sandboxed":true}`}},
	"POST /v1/worker/harness":                            {{body: `{"worker_id":"mine","boot_id":"mine"}`}},
	"POST " + folderSyncPath:                             {{body: `{"worker_id":"mine","boot_id":"mine","projects":[{"name":"{notebook}","state":"ready"}]}`}},
	"POST " + notebookSyncPath:                           {{body: `{"worker_id":"mine","boot_id":"mine"}`}},
	"POST /v1/worker/attempts/{attempt}/checkout":        {{path: "/v1/worker/attempts/{job}/checkout"}},
	"POST /v1/worker/attempts/{attempt}/heartbeat":       {{path: "/v1/worker/attempts/{job}/heartbeat"}},
	"POST /v1/worker/attempts/{attempt}/provider-intent": {{path: "/v1/worker/attempts/{job}/provider-intent"}},
	// TestPostgresWorkerNotes reads these two with a live attempt, also after access is lost.
	"POST /v1/worker/attempts/{attempt}/notes":              {{path: "/v1/worker/attempts/{job}/notes", body: `{"notebook":"{project}"}`}},
	"POST /v1/worker/attempts/{attempt}/note-file":          {{path: "/v1/worker/attempts/{job}/note-file", body: `{"notebook":"{project}","file":"one.png","offset":0}`}},
	"POST /v1/worker/attempts/{attempt}/note-result":        {{path: "/v1/worker/attempts/{job}/note-result", body: `{"changes":0,"files":0}`}},
	"POST /v1/worker/attempts/{attempt}/file":               {{path: "/v1/worker/attempts/{job}/file"}},
	"POST /v1/worker/attempts/{attempt}/proof":              {{path: "/v1/worker/attempts/{job}/proof"}},
	"POST /v1/worker/attempts/{attempt}/download":           {{path: "/v1/worker/attempts/{job}/download"}},
	"POST /v1/worker/attempts/{attempt}/finish":             {{path: "/v1/worker/attempts/{job}/finish", body: `{"status":"failed"}`}},
	"POST /v1/worker/attempts/{attempt}/live-notes/{call?}": {{path: "/v1/worker/attempts/{job}/live-notes/read"}},

	"GET /v1/goals": {{path: "/v1/goals?project={project}"}, {path: "/v1/goals?project={notebook}"}},
	"POST /v1/project-groups": {
		{body: `{"name":"Mine","folder":"{project}"}`},
		{body: `{"name":"Mine","folder":"{notebook}"}`},
		{body: `{"name":"","folder":"{project}"}`},
		{body: `{"name":"Mine","picture":"house","folder":"{project}"}`},
		{body: `{"name":"Mine","picture":"unknown","folder":"{project}"}`},
	},
	"PUT /v1/project-groups/{id}": {
		{"/v1/project-groups/{group}", `{"name":"Mine","revision":1}`},
		{"/v1/project-groups/{group}", `{"name":"Mine","revision":7}`},
		{"/v1/project-groups/{group}", `{"name":"Mine","picture":"house","revision":1}`},
		{"/v1/project-groups/{group}", `{"name":"Mine","picture":"unknown","revision":1}`},
		{"/v1/project-groups/{group}", `{"name":"Mine","main":"{project}","revision":1}`},
		{"/v1/project-groups/{group}", `{"name":"Mine","main":"widget","revision":1}`},
		{"/v1/project-groups/{openGroup}", `{"name":"Mine","main":"{project}","revision":1}`},
	},
	"DELETE /v1/project-groups/{id}":     {{path: "/v1/project-groups/{group}"}},
	"GET /v1/project-groups/{id}/canvas": {{path: "/v1/project-groups/{group}/canvas"}},
	"PUT /v1/project-groups/{id}/canvas": {
		{"/v1/project-groups/{group}/canvas", `{"moved":[{"folder":"{project}","item":"","x":1,"y":1}]}`},
		{"/v1/project-groups/{group}/canvas", `{"rest":[{"folder":"widget","item":"request:{thread}","x":1,"y":1}]}`},
		{"/v1/project-groups/{group}/canvas", `{"moved":[{"folder":"{project}","item":"other","x":1,"y":1}]}`},
		{"/v1/project-groups/{openGroup}/canvas", `{"moved":[{"folder":"{project}","item":"","x":1,"y":1}]}`},
		{"/v1/project-groups/{openGroup}/canvas", `{"rest":[{"folder":"{notebook}","item":"","x":1,"y":1}]}`},
	},
	"DELETE /v1/project-groups/{id}/canvas": {{path: "/v1/project-groups/{group}/canvas"}},
	// Who sees the project makes a notebook, so TestANewNotebookIsPutInItsProject reads that answer.
	"POST /v1/folder/notebooks": {{body: `{"title":"Mine","project":"{group}"}`}},
	"PUT /v1/project-folders/{alias}": {
		{"/v1/project-folders/{project}", `{"project":null,"from":null}`},
		{"/v1/project-folders/{project}", `{"project":"{openGroup}","from":null}`},
		{"/v1/project-folders/{project}", `{"project":null,"from":"{group}"}`},
		{"/v1/project-folders/{notebook}", `{"project":"{openGroup}","from":null}`},
		{"/v1/project-folders/widget", `{"project":"{group}","from":null}`},
		{"/v1/project-folders/widget", `{"project":null,"from":"{group}"}`},
		{"/v1/project-folders/" + openNotebook, `{"project":null,"from":"{group}"}`},
		{"/v1/project-folders/" + openNotebook, `{"project":"{group}","from":"{group}"}`},
	},

	"GET /v1/assets/{id}": {{path: "/v1/assets/{asset}"}, {path: "/v1/assets/{codeAsset}"}, {path: "/v1/assets/{pageAsset}"}},
	"POST /v1/goals": {
		{body: `{"project":"{project}","name":"Ship"}`},
		{body: `{"project":" {project} ","name":"Ship"}`},
		{body: `{"project":"{notebook}","name":"Ship"}`},
		{body: `{"project":"{project}","name":""}`},
		{body: `{"project":"{project}","name":"Ship","owner":"alice"}`},
		{body: `{"project":"{project}","name":"Ship","owner":"dana"}`},
		{body: `{"project":"{project}","name":"Ship","owner":"nobody"}`},
		{body: `{"project":"{project}","name":"Ship","due_date":"soon"}`},
	},
	"POST /v1/goals/{id}/plan":              {{"/v1/goals/{goal}/plan", `{"assignee_kind":"person","assignee":"alice"}`}},
	"POST /v1/goals/{id}/plan/send-back":    {{"/v1/goals/{goal}/plan/send-back", `{"comment":"More"}`}},
	"POST /v1/goals/{id}/proposals/accept":  {{"/v1/goals/{goal}/proposals/accept", `{"ids":["one"]}`}},
	"POST /v1/goals/{id}/proposals/dismiss": {{"/v1/goals/{goal}/proposals/dismiss", `{"ids":["one"]}`}},
	"POST /v1/goals/{id}/proposals/restore": {{"/v1/goals/{goal}/proposals/restore", `{"ids":["one"]}`}},
	"GET /v1/goals/{id}":                    {{path: "/v1/goals/{goal}"}},
	"PUT /v1/goals/{id}": {
		{"/v1/goals/{goal}", `{"name":"Ship"}`},
		{"/v1/goals/{goal}", `{"name":""}`},
		{"/v1/goals/{goal}", `{"closed":true}`},
		{"/v1/goals/{goal}", `{"owner":"alice"}`},
		{"/v1/goals/{goal}", `{"owner":"dana"}`},
		{"/v1/goals/{goal}", `{"owner":"nobody"}`},
	},
	"DELETE /v1/goals/{id}": {{path: "/v1/goals/{goal}"}},

	"POST /v1/events": {
		{body: leakEvent("{project}", "Lunch", 0)},
		{body: leakEvent(" {project} ", "Lunch", 0)},
		{body: leakEvent("{notebook}", "Lunch", 0)},
		{body: leakEvent("{project}", "", 0)},
	},
	"GET /v1/events/{id}": {{path: "/v1/events/{event}"}},
	"PUT /v1/events/{id}": {
		{"/v1/events/{event}", leakEvent("{project}", "Lunch", 1)},
		{"/v1/events/{event}", leakEvent("{project}", "Lunch", 7)},
		{"/v1/events/{event}", leakEvent("widget", "Lunch", 1)},
		{"/v1/events/{event}", leakEvent("", "", 1)},
		{"/v1/events/{openEvent}", leakEvent("{project}", "Lunch", 1)},
		{"/v1/events/{openEvent}", leakEvent("{notebook}", "Lunch", 1)},
	},
	"DELETE /v1/events/{id}": {{path: "/v1/events/{event}"}, {path: "/v1/events/{event}?revision=7"}, {path: "/v1/events/{event}?revision=none"}},
	"PUT /v1/events/{id}/occurrences/{date}": {
		{"/v1/events/{event}/occurrences/" + leakDay(0), leakOneDay("{project}")},
		{"/v1/events/{event}/occurrences/" + leakDay(1), leakOneDay("widget")},
		{"/v1/events/{event}/occurrences/none", leakOneDay("")},
		{"/v1/events/{openEvent}/occurrences/" + leakDay(0), leakOneDay("{project}")},
	},
	"DELETE /v1/events/{id}/occurrences/{date}": {
		{path: "/v1/events/{event}/occurrences/" + leakDay(0) + "?revision=1"},
		{path: "/v1/events/{event}/occurrences/" + leakDay(1) + "?revision=7"},
		{path: "/v1/events/{event}/occurrences/" + leakDay(0)},
	},

	"GET /v1/templates": {{path: "/v1/templates?project={project}"}, {path: "/v1/templates?project={notebook}"}},
	"POST /v1/templates": {
		{body: `{"project":"{project}","name":"Paint","task":"Paint"}`},
		{body: `{"project":" {project} ","name":"Paint","task":"Paint"}`},
		{body: `{"project":"{notebook}","name":"Paint","task":"Paint"}`},
		{body: `{"project":"{project}","name":"Paint","task":"Paint","agent":"codex"}`},
		{body: `{"project":"{project}","name":"Paint","task":"Paint","agent":"nobody"}`},
		{body: `{"project":"{project}","name":"","task":"Paint"}`},
	},
	"GET /v1/templates/{id}": {{path: "/v1/templates/{template}"}},
	"PUT /v1/templates/{id}": {
		{"/v1/templates/{template}", `{"project":"{project}","name":"Paint","task":"Paint"}`},
		{"/v1/templates/{template}", `{"project":"widget","name":"Paint","task":"Paint"}`},
		{"/v1/templates/{template}", `{"project":"{project}","name":"","task":""}`},
		{"/v1/templates/{openTemplate}", `{"project":"{project}","name":"Paint","task":"Paint"}`},
	},
	"DELETE /v1/templates/{id}": {{path: "/v1/templates/{template}"}},

	"POST /v1/schedules": {
		{body: `{"repository":"{project}","task":"Paint","cron":"0 9 * * 1"}`},
		{body: `{"repository":" {project} ","task":"Paint","cron":"0 9 * * 1"}`},
		{body: `{"repository":"{notebook}","task":"Paint","cron":"0 9 * * 1"}`},
		{body: `{"repository":"{project}","task":"Paint","cron":"soon"}`},
		{body: `{"repository":"{project}","task":" ","cron":"0 9 * * 1"}`},
		{body: `{"repository":"{project}","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"agent","agent":"codex"}}`},
		{body: `{"repository":"{project}","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"agent","agent":"nobody"}}`},
		{body: `{"repository":"{project}","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"alice"}}`},
		{body: `{"repository":"{project}","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"dana"}}`},
		{body: `{"repository":" {project} ","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"dana"}}`},
		{body: `{"repository":"{project}","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"nobody"}}`},
	},
	"GET /v1/schedules/{id}": {{path: "/v1/schedules/{schedule}"}},
	"PATCH /v1/schedules/{id}": {
		{"/v1/schedules/{schedule}", `{"action":"pause"}`},
		{"/v1/schedules/{schedule}", `{"action":"resume"}`},
		{"/v1/schedules/{schedule}", `{"action":"edit","repository":"{project}","task":"Paint","cron":"0 9 * * 1"}`},
		{"/v1/schedules/{schedule}", `{"action":"edit","repository":"widget","task":"Paint","cron":"0 9 * * 1"}`},
		{"/v1/schedules/{schedule}", `{"action":"edit","repository":"widget","task":" ","cron":"0 9 * * 1"}`},
		{"/v1/schedules/{schedule}", `{"action":"edit","repository":"widget","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"dana"}}`},
		{"/v1/schedules/{openSchedule}", `{"action":"edit","repository":"{project}","task":"Paint","cron":"0 9 * * 1"}`},
		{"/v1/schedules/{openSchedule}", `{"action":"edit","repository":"{project}","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"alice"}}`},
		{"/v1/schedules/{openSchedule}", `{"action":"edit","repository":"{project}","task":"Paint","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"dana"}}`},
	},
	"DELETE /v1/schedules/{id}":      {{path: "/v1/schedules/{schedule}"}},
	"GET /v1/schedules/{id}/runs":    {{path: "/v1/schedules/{schedule}/runs"}, {path: "/v1/schedules/{schedule}/runs?limit=1"}},
	"POST /v1/schedules/{id}/run":    {{path: "/v1/schedules/{schedule}/run"}},
	"GET /v1/schedules/{id}/history": {{path: "/v1/schedules/{schedule}/history"}, {path: "/v1/schedules/{schedule}/history?after_revision=1"}},

	"POST /v1/threads": {
		{body: `{"repository":"{project}","task":"Paint"}`},
		{body: `{"repository":" {project} ","task":"Paint"}`},
		{body: `{"repository":"{project}","task":"Paint","agent":"codex"}`},
		{body: `{"repository":"{project}","task":"Paint","agent":"nobody"}`},
		{body: `{"repository":"{project}","task":"Paint","start":false}`},
		{body: `{"repository":"{project}","task":"Paint","start":false,"owner":"alice"}`},
		{body: `{"repository":"{project}","task":"Paint","start":false,"owner":"dana"}`},
		{body: `{"repository":"{project}","task":"Paint","start":false,"owner":"nobody"}`},
		{body: `{"repository":"{notebook}","task":"Paint"}`},
		{body: `{"repository":"{notebook}","task":"Paint","web_research":true}`},
		{body: `{"repository":"{notebook}","task":"Paint","sources":["a.md"]}`},
	},
	"GET /v1/threads/{id}/proof/{key}": {{path: "/v1/threads/{thread}/proof/{proof}"}},
	"GET /v1/threads/{id}":             {{path: "/v1/threads/{thread}"}},
	"GET /v1/threads/{id}/entries":     {{path: "/v1/threads/{thread}/entries"}, {path: "/v1/threads/{thread}/entries?after=none"}, {path: "/v1/threads/{thread}/entries?limit=1"}},
	"POST /v1/threads/{id}/comments": {
		{"/v1/threads/{thread}/comments", `{"body":"Hello"}`},
		{"/v1/threads/{thread}/comments", `{"body":"@codex hello @Alice"}`},
		{"/v1/threads/{thread}/comments", `{"body":"Use blue","steer_job_id":"{job}"}`},
		{"/v1/threads/{thread}/comments", `{"body":"Stop","steer_job_id":"{job}","stop":true}`},
	},
	"POST /v1/threads/{id}/presence": {
		{"/v1/threads/{thread}/presence", `{"client_id":"tab-1","state":"open"}`},
		{"/v1/threads/{thread}/presence", `{"client_id":"tab-1","state":"typing"}`},
		{"/v1/threads/{thread}/presence", `{"client_id":"tab-1","state":"closed"}`},
	},
	"POST /v1/threads/{id}/jobs": {
		{"/v1/threads/{thread}/jobs", `{"repository":"widget","task":"Again"}`},
		{"/v1/threads/{thread}/jobs", `{"repository":"{project}","task":"Again"}`},
		{"/v1/threads/{open}/jobs", `{"repository":"{project}","task":"Again"}`},
	},
	"POST /v1/threads/{id}/complete": {{path: "/v1/threads/{thread}/complete"}},
	"POST /v1/threads/{id}/fresh":    {{"/v1/threads/{thread}/fresh", `{"job":"{job}","source":"Birch","destination":"Alder","revision":2}`}},
	"POST /v1/threads/{id}/merge":    {{path: "/v1/threads/{thread}/merge"}},
	"PUT /v1/threads/{id}/goal": {
		{"/v1/threads/{thread}/goal", `{"goal_id":null}`},
		{"/v1/threads/{thread}/goal", `{"goal_id":"{goal}"}`},
		{"/v1/threads/{open}/goal", `{"goal_id":"{goal}"}`},
	},
	"PUT /v1/threads/{id}/working": {
		{"/v1/threads/{thread}/working", `{"working":true}`},
		{"/v1/threads/{thread}/working", `{"working":false}`},
	},
	"PUT /v1/threads/{id}/owner": {
		{"/v1/threads/{thread}/owner", `{"owner":""}`},
		{"/v1/threads/{thread}/owner", `{"owner":"alice"}`},
		{"/v1/threads/{thread}/owner", `{"owner":"dana"}`},
		{"/v1/threads/{thread}/owner", `{"owner":"nobody"}`},
	},
	"GET /v1/threads/{id}/blockers":                 {{path: "/v1/threads/{thread}/blockers"}},
	"PUT /v1/threads/{id}/blockers/{blocker_id}":    {{path: "/v1/threads/{thread}/blockers/{open}"}, {path: "/v1/threads/{open}/blockers/{thread}"}},
	"DELETE /v1/threads/{id}/blockers/{blocker_id}": {{path: "/v1/threads/{thread}/blockers/{open}"}, {path: "/v1/threads/{open}/blockers/{thread}"}},
	"PUT /v1/threads/{id}/agent": {
		{"/v1/threads/{thread}/agent", `{"agent":""}`},
		{"/v1/threads/{thread}/agent", `{"agent":"automatic"}`},
		{"/v1/threads/{thread}/agent", `{"agent":"codex"}`},
	},
	"PUT /v1/threads/{id}/due-date": {{"/v1/threads/{thread}/due-date", `{"due_date":"2027-02-03"}`}, {"/v1/threads/{thread}/due-date", `{"due_date":"soon"}`},
		{"/v1/threads/{thread}/due-date", `{"due_date":"2027-02-03","start_date":"2027-02-04"}`}},
	"PUT /v1/threads/{id}/priority": {{"/v1/threads/{thread}/priority", `{"priority":"low"}`}, {"/v1/threads/{thread}/priority", `{"priority":"most"}`}},
	"PUT /v1/threads/{id}/labels":   {{"/v1/threads/{thread}/labels", `{"labels":["Design"]}`}},
	"PUT /v1/threads/{id}/position": {
		{"/v1/threads/{thread}/position", `{"above":"{open}","below":null}`},
		{"/v1/threads/{open}/position", `{"above":"{thread}","below":null}`},
		{"/v1/threads/{open}/position", `{"above":null,"below":"{thread}"}`},
	},
	"POST /v1/threads/{id}/criteria":               {{"/v1/threads/{thread}/criteria", `{"text":"Ready"}`}},
	"PUT /v1/threads/{id}/criteria/{cid}":          {{"/v1/threads/{thread}/criteria/{criterion}", `{"checked":true}`}},
	"DELETE /v1/threads/{id}/criteria/{cid}":       {{"/v1/threads/{thread}/criteria/{removable}", ``}},
	"PUT /v1/threads/{id}/criteria/{cid}/position": {{"/v1/threads/{thread}/criteria/{criterion}/position", `{"below":"{neighbor}"}`}},
	"GET /v1/threads/{id}/tasks":                   {{path: "/v1/threads/{thread}/tasks"}},
	"POST /v1/threads/{id}/tasks":                  {{"/v1/threads/{thread}/tasks", `{"text":"Paint"}`}, {"/v1/threads/{thread}/tasks", `{"text":"Paint","person":"dana"}`}},
	"PATCH /v1/threads/{id}/tasks/{task}":          {{"/v1/threads/{thread}/tasks/{task}", `{"text":"Paint"}`}},
	"DELETE /v1/threads/{id}/tasks/{task}":         {{path: "/v1/threads/{thread}/tasks/{task}"}},
	"POST /v1/threads/{id}/tasks/{task}/complete":  {{"/v1/threads/{thread}/tasks/{task}/complete", `{"result":"Dry"}`}},
	"POST /v1/threads/{id}/tasks/start":            {{path: "/v1/threads/{thread}/tasks/start"}},
	"POST /v1/threads/{id}/tasks/stop":             {{path: "/v1/threads/{thread}/tasks/stop"}},
	"POST /v1/threads/{id}/tasks/{task}/retry":     {{path: "/v1/threads/{thread}/tasks/{task}/retry"}},
	"POST /v1/threads/{id}/tasks/{task}/skip":      {{path: "/v1/threads/{thread}/tasks/{task}/skip"}},
	"POST /v1/threads/{id}/tasks/{task}/reopen":    {{path: "/v1/threads/{thread}/tasks/{task}/reopen"}},
	"PUT /v1/threads/{id}/assets/{asset_id}":       {{path: "/v1/threads/{thread}/assets/{asset}"}, {path: "/v1/threads/{open}/assets/{asset}"}},
	"DELETE /v1/threads/{id}/assets/{asset_id}":    {{path: "/v1/threads/{thread}/assets/{asset}"}, {path: "/v1/threads/{open}/assets/{asset}"}},

	"POST /v1/jobs": {
		{body: `{"repository":"{project}","task":"Paint"}`},
		{body: `{"repository":"{project}","task":"Paint","issue":3}`},
	},
	"GET /v1/jobs/{id}":                        {{path: "/v1/jobs/{job}"}},
	"GET /v1/jobs/{id}/download":               {{path: "/v1/jobs/{job}/download"}},
	"GET /v1/jobs/{id}/files":                  {{path: "/v1/jobs/{job}/files"}, {path: "/v1/jobs/{job}/files?path=" + leakMarker + ".txt"}, {path: "/v1/jobs/{job}/files?path=none.txt"}},
	"POST /v1/jobs/{id}/publish":               {{path: "/v1/jobs/{job}/publish"}},
	"POST /v1/jobs/{id}/publication-check":     {{path: "/v1/jobs/{job}/publication-check"}},
	"POST /v1/jobs/{id}/cancel":                {{path: "/v1/jobs/{job}/cancel"}},
	"GET /v1/jobs/{id}/history":                {{path: "/v1/jobs/{job}/history"}},
	"GET /v1/jobs/{id}/events":                 {{path: "/v1/jobs/{job}/events"}, {path: "/v1/jobs/{job}/events?after=1"}},
	"GET /v1/jobs/{id}/issue-provenance":       {{path: "/v1/jobs/{job}/issue-provenance"}},
	"GET /v1/jobs/{id}/provider-recovery":      {{path: "/v1/jobs/{job}/provider-recovery"}},
	"POST /v1/jobs/{id}/reconcile":             {{path: "/v1/jobs/{job}/reconcile"}},
	"POST /v1/jobs/{id}/disposition/{status?}": {{path: "/v1/jobs/{job}/disposition/failed"}},

	"GET " + anyNotebook + "/pages":           {{path: secretNotes + "/pages"}},
	"GET " + anyNotebook + "/download":        {{path: secretNotes + "/download"}},
	"GET " + anyNotebook + "/download/{docx}": {{path: secretNotes + "/download/" + leakMarker + ".docx"}, {path: secretNotes + "/download/none.docx"}},
	"GET " + anyNotebook + "/sources":         {{path: secretNotes + "/sources"}},
	"POST " + anyNotebook + "/sources": {
		{secretNotes + "/sources", `{"upload":"0123456789abcdef0123456789abcdef","file":"a.md","offset":0,"data":"YQ==","done":true}`},
		{secretNotes + "/sources", `{"upload":"0123456789abcdef0123456789abcdef","abort":true}`},
	},
	"POST " + anyNotebook + "/pictures": {
		{secretNotes + "/pictures", `{"upload":"0123456789abcdef0123456789abcdef","file":"` + leakMarker + `.png","offset":0,"data":"YQ==","done":true}`},
		{secretNotes + "/pictures", `{"upload":"0123456789abcdef0123456789abcdef","abort":true}`},
		{secretNotes + "/pictures", `{"upload":"0123456789abcdef0123456789abcdef","file":"a.svg","offset":0,"data":"YQ==","done":true}`},
	},
	"GET " + anyNotebook + "/pictures/{file}": {{path: secretNotes + "/pictures/" + leakMarker + ".png"}, {path: secretNotes + "/pictures/none.png"}, {path: secretNotes + "/pictures/none.md"}},
	"GET " + anyPage: {{path: secretPage}, {path: secretNotes + "/pages/none.md"}, {path: secretNotes + "/pages/none.txt"}},
	"PUT " + anyPage: {
		{secretPage, `{"content":"Mine","base_hash":"` + strings.Repeat("a", 64) + `"}`},
		{secretPage, `{"content":"Mine","base_hash":""}`},
		{secretNotes + "/pages/new.md", `{"content":"Mine","base_hash":""}`},
	},
	"GET " + anyPage + "/links":             {{path: secretPage + "/links"}},
	"GET " + anyPage + "/history":           {{path: secretPage + "/history"}},
	"GET " + anyPage + "/history/{version}": {{path: secretPage + "/history/" + leakVersion}, {path: secretPage + "/history/none"}},
	"POST " + anyPage + "/history/{version}/restore": {
		{secretPage + "/history/" + leakVersion + "/restore", `{"base_hash":"` + strings.Repeat("a", 64) + `"}`},
	},

	"GET " + anyPage + "/live": {{path: secretPage + "/live"}},
	"GET " + anyPage + "/live/events": {
		{path: secretPage + "/live/events?client_id={client}&epoch={epoch}&from_seq=0"},
		{path: secretPage + "/live/events"},
		{path: openPage + "/live/events?client_id={client}&epoch={epoch}&from_seq=0"},
	},
	"POST " + anyPage + "/live/steps": {
		{secretPage + "/live/steps", `{"epoch":"{epoch}","base_rev":1,"client_id":"{client}","step_id":"{key}","changes":[[0,"Mine"]]}`},
		{openPage + "/live/steps", `{"epoch":"{epoch}","base_rev":1,"client_id":"{client}","step_id":"{key}","changes":[[0,"Mine"]]}`},
	},
	"POST " + anyPage + "/live/presence": {
		{secretPage + "/live/presence", `{"epoch":"{epoch}","client_id":"{client}","cursor":null}`},
		{openPage + "/live/presence", `{"epoch":"{epoch}","client_id":"{client}","cursor":null}`},
	},
	"POST " + anyPage + "/live/save": {{secretPage + "/live/save", `{"epoch":"{epoch}"}`}},
	"POST " + anyPage + "/live/suggestions/keep-all": {
		{secretPage + "/live/suggestions/keep-all", `{"epoch":"{epoch}","ids":["{suggestion}"]}`},
		{openPage + "/live/suggestions/keep-all", `{"epoch":"{epoch}","ids":["{suggestion}"]}`},
	},
	"POST " + anyPage + "/live/suggestions/drop-all": {{secretPage + "/live/suggestions/drop-all", `{"epoch":"{epoch}","ids":["{suggestion}"]}`}},
	"POST " + anyPage + "/live/suggestions/{suggestion}/{decision}": {
		{secretPage + "/live/suggestions/{suggestion}/keep", `{"epoch":"{epoch}"}`},
		{secretPage + "/live/suggestions/{suggestion}/drop", `{"epoch":"{epoch}"}`},
		{openPage + "/live/suggestions/{suggestion}/drop", `{"epoch":"{epoch}"}`},
	},
	"POST " + anyPage + "/live/comments": {{secretPage + "/live/comments", `{"epoch":"{epoch}","rev":1,"from":0,"to":2,"body":"Mine"}`}},
	"POST " + anyPage + "/live/comments/{comment}/replies": {
		{secretPage + "/live/comments/{comment}/replies", `{"body":"Mine"}`},
		{openPage + "/live/comments/{comment}/replies", `{"body":"Mine"}`},
	},
	"POST " + anyPage + "/live/comments/{comment}/resolve": {{path: secretPage + "/live/comments/{comment}/resolve"}},
	"POST " + anyPage + "/live/comments/{comment}/reopen":  {{path: secretPage + "/live/comments/{comment}/reopen"}},
	"DELETE " + anyPage + "/live/comments/{comment}/messages/{message}": {
		{path: secretPage + "/live/comments/{comment}/messages/{reply}"},
		{path: openPage + "/live/comments/{comment}/messages/{reply}"},
	},

	"POST " + anyNotebook + "/delegations": {
		{secretNotes + "/delegations", passageWork(leakMarker+".md", "")},
		{secretNotes + "/delegations", passageWork(leakMarker+".md", "{work}")},
		{openNotes + "/delegations", passageWork(leakMarker+".md", "{work}")},
	},
	"GET " + anyNotebook + "/delegations/{delegation}":         {{path: secretNotes + "/delegations/{work}"}, {path: openNotes + "/delegations/{work}"}},
	"POST " + anyNotebook + "/delegations/{delegation}/cancel": {{path: secretNotes + "/delegations/{work}/cancel"}, {path: openNotes + "/delegations/{work}/cancel"}},
	"GET " + anyNotebook + "/results/{result}":                 {{path: secretNotes + "/results/{job}"}, {path: openNotes + "/results/{job}"}},
	"GET " + anyNotebook + "/results/{result}/pictures/before/{file}": {
		{path: secretNotes + "/results/{job}/pictures/before/" + leakMarker + ".png"},
		{path: openNotes + "/results/{job}/pictures/before/" + leakMarker + ".png"},
	},
	"GET " + anyNotebook + "/results/{result}/pictures/after/{file}": {
		{path: secretNotes + "/results/{job}/pictures/after/" + leakMarker + ".png"},
		{path: openNotes + "/results/{job}/pictures/after/" + leakMarker + ".png"},
	},
	"POST " + anyNotebook + "/results/{result}/{action}": {
		{path: secretNotes + "/results/{job}/keep"},
		{secretNotes + "/results/{job}/decide", `{"decisions":[]}`},
		{secretNotes + "/results/{job}/keep", `{"skip_pages_with_problems":true}`},
		{path: secretNotes + "/results/{job}/discard"},
		{path: secretNotes + "/results/{job}/restore-before"},
		{path: secretNotes + "/results/{job}/combine"},
		{secretNotes + "/results/{job}/choose", `{"choice":"result"}`},
		{path: openNotes + "/results/{job}/discard"},
	},
}

const (
	anyNotebook = "/v1/folder/notebooks/{name}"
	anyPage     = anyNotebook + "/pages/{file}"
	secretNotes = "/v1/folder/notebooks/{notebook}"
	secretPage  = secretNotes + "/pages/" + leakMarker + ".md"
	openNotes   = "/v1/folder/notebooks/" + openNotebook
	openPage    = openNotes + "/pages/open.md"
)

var leakVersion = noteVersionID(1)

// eachLeakCall runs check for every example. A route that has none and is read by no other test fails.
func eachLeakCall(t *testing.T, check func(route route, method string, call leakCall)) {
	t.Helper()
	examples, readers := maps.Clone(leakExamples), maps.Clone(leakReaders)
	for _, route := range routes {
		for _, method := range strings.Split(route.methods, ", ") {
			name := method + " " + route.path
			calls := examples[name]
			if len(calls) == 0 && readers[name] == nil {
				t.Errorf("%s has no example in leakExamples and no test in leakReaders", name)
			}
			delete(examples, name)
			delete(readers, name)
			for _, call := range calls {
				if call.path == "" {
					call.path = route.path
				}
				if reached, _, _ := findRoute(leakCallPath(call)); reached.path != route.path {
					t.Errorf("%s: the example %s reaches %s", name, call.path, reached.path)
				}
				check(route, method, call)
			}
		}
	}
	for name := range examples {
		t.Errorf("leakExamples has %s, which is no such route", name)
	}
	for name := range readers {
		t.Errorf("leakReaders has %s, which is no such route", name)
	}
}

// leakCallPath is the path without its query. A run is named by an ID, which some routes check.
func leakCallPath(call leakCall) string {
	return strings.ReplaceAll(strings.Split(call.path, "?")[0], "{job}", unknownID)
}

// asksAccess is true for a route that names what a project holds, so it answers a teammate only with the project access.
func asksAccess(route route) bool {
	return slices.Contains([]routeAccess{accessTicket, accessJob, accessProject, accessNotebook}, route.access)
}

// both sends a call for a target of the limited project and for a name that does not exist.
func (w *leakWorld) both(caller leakCaller, method string, call leakCall, target leakTarget) (limited, missing string) {
	w.t.Helper()
	return w.answer(caller, method, call.path, call.body, target.filled(), limitedProject, limitedNotebook),
		w.answer(caller, method, call.path, call.body, leakTarget{}.filled(), unknownProject, unknownProject)
}

func TestLimitedProjectsAnswerLikeMissingOnes(t *testing.T) {
	testLimitedProjectsAnswerLikeMissingOnes(t)
}
func TestPostgresLimitedProjectsAnswerLikeMissingOnes(t *testing.T) {
	testLimitedProjectsAnswerLikeMissingOnes(t)
}
func testLimitedProjectsAnswerLikeMissingOnes(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.pushWorld()
	callers := append([]leakCaller{signedOut}, outsiders...)
	before := map[string]string{}
	eachLeakCall(t, func(route route, method string, call leakCall) {
		for _, caller := range callers {
			if slices.Contains(leakAnswers, method+" "+route.path) {
				_, before[caller.String()+method+call.path] = w.both(caller, method, call, leakTarget{})
			}
		}
	})
	w.addLimitedNotebook()
	w.addLimitedWork()
	w.limit("alice")
	w.background()
	stored := w.stored()
	eachLeakCall(t, func(route route, method string, call leakCall) {
		bodies := []string{call.body}
		if method != http.MethodGet {
			bodies = append(bodies, `{}`, `{"unknown":1}`, `[`)
		}
		for _, caller := range callers {
			for i, body := range bodies {
				call.body = body
				answers := i == 0 && slices.Contains(leakAnswers, method+" "+route.path) && route.callers&caller.kinds() != 0
				for _, target := range w.targetsOf(route) {
					limited, missing := w.both(caller, method, call, target)
					if limited != missing {
						t.Errorf("%s: %s %s %s on %s\n  answers  %s\n  not like %s", caller, method, call.path, body, target.name, limited, missing)
					}
					if strings.HasPrefix(limited, "2") != answers || strings.Contains(limited, leakMarker) {
						t.Errorf("%s: %s %s %s on %s answers %s", caller, method, call.path, body, target.name, limited)
					}
					if was := before[caller.String()+method+call.path]; answers && limited != was {
						t.Errorf("%s: %s %s answers\n  %s\n  and before there was a limited project\n  %s", caller, method, call.path, limited, was)
					}
					if refusal := leakRefusal(route, caller); !answers && !strings.HasPrefix(limited, refusal) {
						t.Errorf("%s: %s %s answers %s, want %s", caller, method, call.path, limited, refusal)
					}
				}
			}
		}
	})
	if now := w.stored(); !reflect.DeepEqual(now, stored) {
		t.Errorf("a refused call changed the limited project\n  from %+v\n  to   %+v", stored, now)
	}
}

// kinds are what the caller is to a route's callers.
func (c leakCaller) kinds() routeCallers {
	switch {
	case c.dashboard:
		return dashboardSubmitter
	case c == signedOut:
		return anyone
	default:
		return submitterToken | anyone
	}
}

// leakRefusal starts the answer to a refused call. An admin's route looks like no route at all, and a Worker's asks for
// the Worker's secret.
func leakRefusal(route route, caller leakCaller) string {
	switch {
	case route.path == workerJoinPath: // It has no sign-in, and this server takes no other compute.
		return "404 "
	case caller == signedOut || route.access == accessWorker && !caller.dashboard:
		return "401 "
	case route.access == accessWorker || route.access == accessAdmin:
		return "404 "
	default:
		return "4"
	}
}

// Each test in leakReaders has an outsider read its route while the project is limited.
func TestLeakReadersReadTheirRoutes(t *testing.T) {
	saved := routes
	t.Cleanup(func() { routes = saved })
	var read sync.Map
	routes = slices.Clone(saved)
	for i, route := range saved {
		routes[i].handle = func(h *Handler, c routeCall) {
			if store, ok := h.manager.(*leakStore); ok && c.submitter() {
				access, err := store.leakDatabase.ProjectAccess(context.Background())
				if err == nil && !access.CanOpen(c.caller.ID, limitedProject) {
					read.Store(c.r.Method+" "+route.path, true)
				}
			}
			route.handle(h, c)
		}
	}
	for name, reader := range leakReaders {
		read.Clear()
		t.Run(name, func(t *testing.T) {
			reader(t)
			if _, ok := read.Load(name); !ok {
				t.Errorf("the test in leakReaders asks %s for no outsider", name)
			}
		})
	}
}

// The main leak tests read PostgreSQL too. See openLeakDatabase.
func TestPostgresLimitedProjects(t *testing.T) {
	tests := map[string]func(*testing.T){}
	for _, test := range append(slices.Collect(maps.Values(leakReaders)),
		TestLimitedProjectsAnswerLikeMissingOnes, TestLeakExamplesReachTheProject, TestUnreadProjectAccessRefuses, TestATicketNeedsTheProjectsOfAllItsRuns, TestNotesOfARunFromAHiddenNotebook,
		TestMembersAndAdminOpenLimitedProjects, TestMembersAndAdminUseWhatLimitedProjectsHold, TestScheduleRunsOfALimitedProject, TestScheduleChangesInALimitedProject, TestPushOfLimitedProjects,
		TestCardsStayWhereAnyoneMovedThem, TestCanvasOfAFolderInAHiddenProject, TestCanvasOfRequestsSomeoneCannotRead, TestACanvasIsDecidedWithTheAccessOfTheMoment, TestCanvasEventsReachWhoSeesTheCard,
		TestCalendarEventsReachWhoSeesThem, TestPostgresLimitedNotebooksOfTheDatabase,
	) {
		tests[runtime.FuncForPC(reflect.ValueOf(test).Pointer()).Name()] = test
	}
	for name, test := range tests {
		t.Run(name[strings.LastIndex(name, ".")+1:], test)
	}
}

// Someone who may open the project gets another answer from every route, so the examples do reach what it holds.
func TestLeakExamplesReachTheProject(t *testing.T)         { testLeakExamplesReachTheProject(t) }
func TestPostgresLeakExamplesReachTheProject(t *testing.T) { testLeakExamplesReachTheProject(t) }
func testLeakExamplesReachTheProject(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedNotebook()
	w.addLimitedWork()
	w.limit("bob")
	reached := map[string]bool{}
	eachLeakCall(t, func(route route, method string, call leakCall) {
		if !asksAccess(route) {
			return
		}
		name := method + " " + route.path
		reached[name] = reached[name] || route.callers&(dashboardSubmitter|submitterToken) == 0
		for _, caller := range []leakCaller{{"bob", true}, {"bob", false}} {
			for _, target := range w.targetsOf(route) {
				limited, missing := w.both(caller, method, call, target)
				reached[name] = reached[name] || limited != missing
			}
		}
	})
	for name, ok := range reached {
		if !ok {
			t.Errorf("%s answers a member as if the project did not exist", name)
		}
	}
}

// answer is the whole response to a call, with what the caller sent about the target replaced by its placeholder.
func (w *leakWorld) answer(caller leakCaller, method, path, body string, target leakTarget, project, notebook string) string {
	w.t.Helper()
	open, key := w.open[caller.id], w.key()
	fill := strings.NewReplacer("{key}", key,
		"{proof}", target.proof, "{criterion}", target.criterion, "{neighbor}", target.neighbor, "{removable}", target.removable, "{task}", target.task, "{work}", target.work, "{client}", target.client, "{epoch}", target.epoch,
		"{suggestion}", target.suggestion, "{comment}", target.comment, "{reply}", target.commentReply, "{thread}", target.thread, "{job}", target.job, "{goal}", target.goal, "{template}", target.template, "{schedule}", target.schedule, "{group}", target.group, "{openGroup}", open.group,
		"{event}", target.event, "{asset}", target.asset, "{codeAsset}", target.codeAsset, "{pageAsset}", target.pageAsset, "{openEvent}", open.event,
		"{project}", project, "{notebook}", notebook, "{open}", open.thread, "{openTemplate}", open.template, "{openSchedule}", open.schedule)
	response := w.askWith(caller, method, fill.Replace(path), fill.Replace(body), key, 1)
	header, err := json.Marshal(response.Header())
	w.check(err)
	return strings.NewReplacer(target.thread, "{id}", target.job, "{id}", target.goal, "{id}", target.template, "{id}", target.schedule, "{id}", target.group, "{id}", target.event, "{id}", target.work, "{id}").Replace(fmt.Sprintf("%d %s %s", response.Code, header, strings.TrimSpace(response.Body.String())))
}

// stored is everything the refused calls could have changed.
func (w *leakWorld) stored() []any {
	var all []any
	for _, target := range w.targets {
		job, err := w.store.Get(target.job)
		w.check(err)
		all = append(all, job)
		if target.thread == unknownID {
			continue
		}
		thread, err := w.store.GetThread(target.thread)
		w.check(err)
		comments, err := w.store.ThreadComments(context.Background(), target.thread)
		w.check(err)
		all = append(all, thread, comments)
	}
	for _, person := range []string{"bob", "dana"} {
		thread, err := w.store.GetThread(w.open[person].thread)
		w.check(err)
		all = append(all, thread)
	}
	page, err := w.store.ListThreads(context.Background(), 0, 0, 100)
	w.check(err)
	goals, err := w.store.ListGoals("")
	w.check(err)
	templates, err := w.store.ListRequestTemplates("")
	w.check(err)
	schedules, err := w.store.ListAllSchedules()
	w.check(err)
	window, err := restjobs.NewCalendarRange(leakDay(-1), leakDay(50), "UTC")
	w.check(err)
	events, _, err := w.store.ListCalendar(window, restjobs.OpenProjects{All: true})
	w.check(err)
	_, groups, err := w.store.StoredProjectGroups(context.Background())
	w.check(err)
	for _, group := range groups {
		all = append(all, w.storedPlaces(restjobs.ProjectCanvas(group.ID)))
	}
	return append(append(all, len(page.Threads), goals, templates, schedules, events, groups), w.storedNotes()...)
}

// The lists of an outsider are what they were before the limited project had work, page for page.
func TestListsOfLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	type page struct {
		rows   string
		length int
	}
	pages := func(caller leakCaller, path string) (all []page) {
		t.Helper()
		for next := ""; ; {
			response := w.must(caller, "GET", path+next, "")
			var body map[string]json.RawMessage
			w.check(json.Unmarshal(response.Body.Bytes(), &body))
			var cursor string
			if raw := body["next_cursor"]; raw != nil {
				w.check(json.Unmarshal(raw, &cursor))
			}
			delete(body, "next_cursor") // It is random.
			rest, err := json.Marshal(body)
			w.check(err)
			var rows []json.RawMessage
			for _, name := range []string{"threads", "jobs"} {
				if body[name] != nil {
					w.check(json.Unmarshal(body[name], &rows))
				}
			}
			all = append(all, page{string(rest), len(rows)})
			if cursor == "" {
				return all
			}
			if next = "&cursor=" + cursor; len(all) > 20 {
				t.Fatalf("%s: %s never ends", caller, path)
			}
		}
	}
	lists := map[leakCaller][]string{}
	for _, caller := range outsiders {
		lists[caller] = []string{"/v1/threads?limit=2"}
		if caller.dashboard {
			lists[caller] = append(lists[caller], "/v1/threads?scope=project&limit=2")
		} else {
			lists[caller] = append(lists[caller], "/v1/jobs?limit=2")
		}
	}
	before := map[string][]page{}
	for caller, paths := range lists {
		for _, path := range paths {
			before[caller.String()+path] = pages(caller, path)
		}
	}
	w.addLimitedWork()
	// The limited work is newest, so a filter after the cut would leave the first page empty.
	if len(pages(leakCaller{"bob", true}, "/v1/threads?limit=2")) == len(before["bob by dashboard/v1/threads?limit=2"]) {
		t.Fatal("bob's list did not grow with his tickets in the project, so this test shows nothing")
	}
	w.limit("alice")
	w.background()
	for caller, paths := range lists {
		for _, path := range paths {
			now := pages(caller, path)
			if !reflect.DeepEqual(now, before[caller.String()+path]) {
				t.Errorf("%s: %s = %+v\n  want %+v", caller, path, now, before[caller.String()+path])
			}
			for i, page := range now {
				if page.length != 2 && i < len(now)-1 {
					t.Errorf("%s: page %d of %s has %d rows and a cursor, want 2", caller, i+1, path, page.length)
				}
			}
		}
	}
}

func TestMembersAndAdminOpenLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedWork()
	created, assigned, running := w.targets[0], w.targets[1], w.targets[2]
	all := []leakCaller{{"alice", true}, {"alice", false}, {"bob", true}, {"bob", false}, {"admin", true}, {"admin", false}}
	reads := []string{
		"/v1/threads?limit=50", "/v1/jobs?limit=50", "/v1/threads/" + created.thread, "/v1/threads/" + assigned.thread, "/v1/threads/" + running.thread,
		"/v1/threads/" + created.thread + "/entries", "/v1/jobs/" + created.job, "/v1/jobs/" + created.job + "/files?path=" + leakMarker + ".txt",
		"/v1/jobs/" + created.job + "/history", "/v1/jobs/" + created.job + "/download",
	}
	// The people who cannot open the project leave the choices for a mention. Nothing else changes for a member.
	w.handler.recordSandboxedLocked("worker", true, false, nil) // Without the sandbox, a queued run says that it waits for it.
	const dana = `,{"kind":"person","id":"dana","name":"Dana"}`
	read := func(caller leakCaller, path string) string {
		response := w.ask(caller, "GET", path, "")
		return fmt.Sprint(response.Code, response.Header(), response.Body)
	}
	answers := map[string]string{}
	for _, caller := range all {
		for _, path := range reads {
			answers[caller.String()+path] = strings.Replace(read(caller, path), dana, "", 1)
		}
	}
	if !strings.Contains(read(all[0], reads[5]), dana) {
		t.Fatal("dana was no choice for a mention, so this test does not show that she leaves")
	}
	w.limit("alice", "bob")
	seen := 0
	for _, caller := range all {
		for _, path := range reads {
			answer := read(caller, path)
			if answer != answers[caller.String()+path] {
				t.Errorf("%s: %s changed\n  from %s\n  to   %s", caller, path, answers[caller.String()+path], answer)
			}
			if strings.Contains(answer, leakMarker) {
				seen++
			}
		}
	}
	if seen < 30 {
		t.Errorf("only %d of the answers show the project", seen)
	}
	bob, path := leakCaller{"bob", true}, "/v1/threads/"+assigned.thread
	w.must(bob, "POST", path+"/comments", `{"body":"Hello"}`)
	w.must(bob, "PUT", path+"/priority", `{"priority":"low"}`)
	w.must(bob, "PUT", path+"/labels", `{"labels":["Design"]}`)
	w.must(bob, "PUT", path+"/due-date", `{"due_date":null}`)
	w.must(bob, "PUT", path+"/position", `{"above":"`+created.thread+`","below":null}`)
	w.must(bob, "PUT", path+"/agent", `{"agent":"automatic"}`)
	w.must(bob, "PUT", path+"/owner", `{"owner":"alice"}`)
	w.must(bob, "POST", "/v1/jobs/"+running.job+"/cancel", "")
	w.must(bob, "POST", "/v1/threads/"+created.thread+"/complete", "")
	w.must(leakCaller{"bob", false}, "POST", "/v1/threads", `{"repository":"`+limitedProject+`","task":"More","start":false,"owner":"alice"}`)
	// Only a member can be assigned a new ticket of the project.
	assertError(t, w.ask(bob, "POST", "/v1/threads", `{"repository":"`+limitedProject+`","task":"More","start":false,"owner":"dana"}`), http.StatusBadRequest, "invalid_owner")
}

// A follow-up can name another project. The ticket and all its runs then need both.
func TestATicketNeedsTheProjectsOfAllItsRuns(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	bob := leakCaller{"bob", true}
	thread, first := w.run("bob", "widget", "Mixed")
	w.finish(restjobs.StatusSucceeded, "open")
	key := fmt.Sprintf("leak-%d", w.keys)
	_, second, _, err := w.store.AdmitThreadJobAs(thread, w.key(), "bob", restjobs.Request{Repository: limitedProject, Task: leakMarker})
	w.check(err)
	w.finish(restjobs.StatusSucceeded, leakMarker)
	w.must(bob, "GET", "/v1/threads/"+thread, "")
	w.limit("alice")
	for _, path := range []string{"/v1/threads/" + thread, "/v1/threads/" + thread + "/entries", "/v1/jobs/" + first, "/v1/jobs/" + second.ID, "/v1/jobs/" + first + "/download"} {
		if response := w.ask(bob, "GET", path, ""); response.Code != http.StatusNotFound {
			t.Errorf("%s = %d %s, want 404", path, response.Code, response.Body)
		}
	}
	for caller, path := range map[leakCaller]string{bob: "/v1/threads?limit=50", {"bob", false}: "/v1/jobs?limit=50"} {
		if body := w.must(caller, "GET", path, "").Body.String(); strings.Contains(body, thread) || strings.Contains(body, first) {
			t.Errorf("%s lists the ticket or its run: %s", path, body)
		}
	}
	// The key of the ticket answers with the ticket, so it is hidden too.
	r := httptest.NewRequest("POST", "/v1/threads", strings.NewReader(`{"repository":"widget","task":"Mixed"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+namedPrincipalToken("bob"))
	r.Header.Set("Idempotency-Key", key)
	response := httptest.NewRecorder()
	w.handler.ServeHTTP(response, r)
	assertError(t, response, http.StatusNotFound, "not_found")
}

// A run in an open project can have been given notes from a notebook that was limited since. Who may not open it now is not
// told of them, by a name, a title or a number.
func TestNotesOfARunFromAHiddenNotebook(t *testing.T) {
	w := newLeakWorld(t)
	secret := restjobs.RunNote{Folder: limitedNotebook, File: leakMarker + ".md", Title: leakMarker, Kind: "decision"}
	short := []restjobs.RunNote{secret, {Folder: openNotebook, File: "colours.md", Title: "Colours"}}
	// In the long lists some of the notes that did not fit are of the hidden notebook. In open all the listed ones can be read.
	full, opened := []restjobs.RunNote{secret}, []restjobs.RunNote{}
	for i := range restjobs.MaxRunNotes - 1 {
		full = append(full, restjobs.RunNote{Folder: openNotebook, File: fmt.Sprintf("page-%d.md", i), Title: "Page"})
	}
	opened = append(append(opened, full[1:]...), short[1])
	cut := map[string]int{limitedNotebook: 100, openNotebook: 21}
	type run struct {
		thread, job string
		notes       []restjobs.RunNote
		leftOut     map[string]int
	}
	add := func(person string, status restjobs.Status, notes []restjobs.RunNote, leftOut map[string]int) run {
		t.Helper()
		thread, job := w.run(person, "widget", "Paint")
		claim, err := w.store.ClaimNextAttempt()
		w.check(err)
		w.check(w.store.RecordVerificationEvidenceForAttempt(claim.Attempt, restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{}, Notes: notes, NotesLeftOut: leftOut}))
		w.check(w.store.FinishAttempt(claim.Attempt, status))
		return run{thread, job, notes, leftOut}
	}
	own, failed, long := add("bob", restjobs.StatusSucceeded, short, nil), add("bob", restjobs.StatusFailed, short, nil), add("bob", restjobs.StatusSucceeded, full, cut)
	assigned, admins := add("alice", restjobs.StatusSucceeded, short, nil), add("admin", restjobs.StatusSucceeded, short, nil)
	hiddenRest := add("bob", restjobs.StatusSucceeded, opened, cut)
	secrets := make([]restjobs.RunNote, len(opened))
	for i := range secrets {
		secrets[i] = restjobs.RunNote{Folder: limitedNotebook, File: fmt.Sprintf("%s-%d.md", leakMarker, i), Title: leakMarker}
	}
	hiddenAll := add("bob", restjobs.StatusSucceeded, secrets, cut)
	runs := []run{own, failed, long, hiddenRest, hiddenAll, assigned, admins}
	w.must(leakCaller{"alice", true}, "PUT", "/v1/threads/"+assigned.thread+"/owner", `{"owner":"bob"}`)

	type listed struct {
		Notes      []restjobs.RunNote `json:"notes"`
		NotesTotal int                `json:"notes_total"`
	}
	bob, dana, alice, admin := leakCaller{"bob", true}, leakCaller{"dana", true}, leakCaller{"alice", true}, leakCaller{"admin", true}
	// ofThread and ofJob are the notes a person sees at a ticket and at a run.
	ofThread := func(caller leakCaller, run run) listed {
		t.Helper()
		var answer struct {
			Jobs []listed `json:"jobs"`
		}
		w.check(json.Unmarshal(w.must(caller, "GET", "/v1/threads/"+run.thread, "").Body.Bytes(), &answer))
		return answer.Jobs[0]
	}
	ofJob := func(caller leakCaller, run run) (answer listed) {
		t.Helper()
		w.check(json.Unmarshal(w.must(caller, "GET", "/v1/jobs/"+run.job, "").Body.Bytes(), &answer))
		return answer
	}
	all := func(run run) listed {
		return listed{run.notes, len(run.notes) + run.leftOut[limitedNotebook] + run.leftOut[openNotebook]}
	}
	open := func(run run) listed {
		var seen []restjobs.RunNote
		for _, note := range run.notes {
			if note.Folder != limitedNotebook {
				seen = append(seen, note)
			}
		}
		if len(seen) < len(run.notes) {
			return listed{seen, len(seen)}
		}
		return listed{seen, len(seen) + run.leftOut[openNotebook]}
	}
	want := func(when string, caller leakCaller, run run, got, want listed) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s, %s sees %d notes of %d, want %d of %d", when, caller, len(got.Notes), got.NotesTotal, len(want.Notes), want.NotesTotal)
		}
	}
	for _, run := range runs {
		want("before", bob, run, ofThread(bob, run), all(run))
	}
	w.limit("alice")
	for _, run := range runs {
		for _, caller := range []leakCaller{bob, dana} {
			want("after", caller, run, ofThread(caller, run), open(run))
		}
		want("after", alice, run, ofThread(alice, run), all(run))
	}
	for _, run := range []run{own, failed, long, hiddenRest, hiddenAll} {
		want("after", bob, run, ofJob(bob, run), open(run))
	}
	want("after", alice, assigned, ofJob(alice, assigned), all(assigned))
	want("after", admin, admins, ofThread(admin, admins), all(admins))
	// An administrator sees no more of the runs of others than their status, and an API token never sees the notes.
	want("after", admin, own, ofThread(admin, own), listed{})
	for _, run := range runs {
		for _, path := range []string{"/v1/threads/" + run.thread, "/v1/threads/" + run.thread + "/entries", "/v1/threads?limit=50", "/v1/threads?scope=project&limit=50", "/v1/jobs?limit=50", "/v1/jobs/" + run.job, "/v1/jobs/" + run.job + "/history", "/v1/jobs/" + run.job + "/events"} {
			for _, caller := range []leakCaller{bob, dana, {"bob", false}, {"dana", false}, {"alice", false}, {"admin", false}} {
				answer := w.ask(caller, "GET", path, "").Body.String()
				if strings.Contains(answer, leakMarker) || !caller.dashboard && strings.Contains(answer, `"notes`) {
					t.Errorf("%s: %s tells of the notes: %s", caller, path, answer)
				}
			}
			if answer := w.ask(admin, "GET", path, "").Body.String(); run.thread != admins.thread && strings.Contains(answer, leakMarker) {
				t.Errorf("%s: %s tells of the notes: %s", admin, path, answer)
			}
		}
	}
}

func TestRunStreamRefusesWhatItReadAsAccessWasLost(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedWork()
	running := w.targets[2]
	w.limit("alice", "bob")
	person := w.handler.viewer(httptest.NewRequest("GET", "/", nil), restserver.Principal{ID: "bob", Role: "submitter"})
	if _, _, err := person.JobStream(context.Background(), running.job); err != nil {
		t.Fatalf("a member's read = %v", err)
	}
	w.store.beforeRunRead = func() {
		w.limit("alice")
		w.check(w.store.RecordProgressForAttempt(w.attempt, restjobs.ProgressSummary{Stage: "document", State: "started"}))
	}
	job, history, err := person.JobStream(context.Background(), running.job)
	if !errors.Is(err, restjobs.ErrNotFound) || job.ID != "" || len(history.Events) != 0 {
		t.Fatalf("a read as access was lost = %q, %d events, %v; want ErrNotFound and nothing", job.ID, len(history.Events), err)
	}
}

func TestStreamsStopWhenAccessIsLost(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedWork()
	running := w.targets[2]
	w.limit("alice", "bob")
	var signedOut atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		if user := r.Header.Get("X-Test-User"); user != "" {
			r = r.WithContext(WithSessionCheck(r.Context(), func() bool { return !signedOut.Load() }))
			w.handler.ServeAsDashboardSubmitter(response, r, restserver.Principal{ID: user, Role: "submitter"})
			return
		}
		w.handler.ServeHTTP(response, r)
	}))
	t.Cleanup(server.Close)

	former := openReadyBoardStream(t, server, "X-Test-User", "bob")
	byToken := openReadyBoardStream(t, server, "Authorization", "Bearer "+namedPrincipalToken("bob"))
	never := openReadyBoardStream(t, server, "X-Test-User", "dana")
	member := openReadyBoardStream(t, server, "X-Test-User", "alice")
	setPriority(t, w.store, running.thread, "low")
	for _, stream := range []*boardStream{former, byToken, member} {
		if ids := stream.ids(); !slices.Equal(ids, []string{running.thread}) {
			t.Fatalf("a member's event = %v, want the ticket", ids)
		}
	}

	request, err := http.NewRequest("GET", server.URL+"/v1/jobs/"+running.job+"/events", nil)
	w.check(err)
	request.Header.Set("Authorization", "Bearer "+namedPrincipalToken("bob"))
	events, err := http.DefaultClient.Do(request)
	w.check(err)
	t.Cleanup(func() { events.Body.Close() })
	if events.StatusCode != http.StatusOK {
		t.Fatalf("a member's run events = %d", events.StatusCode)
	}

	progress := func(stage string) {
		t.Helper()
		w.check(w.store.RecordProgressForAttempt(w.attempt, restjobs.ProgressSummary{Stage: stage, State: "started"}))
	}
	seen := make(chan string, 64)
	go func() {
		defer close(seen)
		for lines := bufio.NewScanner(events.Body); lines.Scan(); {
			seen <- lines.Text()
		}
	}()
	progress("review")
	timeout := time.After(10 * time.Second)
	for shown := false; !shown; {
		select {
		case line, more := <-seen:
			if shown = strings.Contains(line, "review"); !more {
				t.Fatal("a member's run events ended")
			}
		case <-timeout:
			t.Fatal("a member's run events do not show the progress")
		}
	}
	// The board says so too, while bob may still read it.
	for _, stream := range []*boardStream{former, byToken, member} {
		if ids := stream.ids(); !slices.Equal(ids, []string{running.thread}) {
			t.Fatalf("a member's event = %v, want the ticket", ids)
		}
	}
	w.limit("alice")
	progress("document")
	for open := true; open; {
		select {
		case line, more := <-seen:
			if open = more; strings.Contains(line, "document") {
				t.Errorf("the run's events after access was lost: %s", line)
			}
		case <-timeout:
			t.Fatal("the run's events stay open after access was lost")
		}
	}

	setPriority(t, w.store, running.thread, "high")
	if ids := member.ids(); !slices.Equal(ids, []string{running.thread}) {
		t.Fatalf("the member's event = %v, want the ticket", ids)
	}
	for _, stream := range []*boardStream{former, byToken, never} {
		stream.silent(300 * time.Millisecond)
	}
	// The stream still carries what the person may open.
	setPriority(t, w.store, w.open["bob"].thread, "low")
	for _, stream := range []*boardStream{former, byToken} {
		if ids := stream.ids(); !slices.Equal(ids, []string{w.open["bob"].thread}) {
			t.Fatalf("event = %v, want the open ticket", ids)
		}
	}
	// While the access cannot be read nothing is sent and the stream stays open. The change follows later.
	refused := func(change string) {
		t.Helper()
		w.store.reads.Store(0)
		w.store.fail.Store(true)
		setPriority(t, w.store, w.open["bob"].thread, change)
		// Each of the four streams asks once a second, so all have asked before the ninth time.
		for deadline := time.Now().Add(10 * time.Second); w.store.reads.Load() < 9; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the streams asked for the access %d times, want them to go on asking", w.store.reads.Load())
			}
		}
	}
	refused("high")
	for _, stream := range []*boardStream{former, byToken} {
		stream.silent(300 * time.Millisecond)
	}
	w.store.fail.Store(false)
	for _, stream := range []*boardStream{former, byToken} {
		if ids := stream.ids(); !slices.Equal(ids, []string{w.open["bob"].thread}) {
			t.Fatalf("event = %v after the access could be read again, want the open ticket", ids)
		}
	}
	refused("low")
	former.silent(300 * time.Millisecond)
	signedOut.Store(true)
	former.wantEnd("signing out while the project access could not be read")
}

// Without the project access no route for a ticket, a run or what a project holds answers a submitter, not even that it
// does not exist.
func TestUnreadProjectAccessRefuses(t *testing.T)         { testUnreadProjectAccessRefuses(t) }
func TestPostgresUnreadProjectAccessRefuses(t *testing.T) { testUnreadProjectAccessRefuses(t) }
func testUnreadProjectAccessRefuses(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedNotebook()
	w.addLimitedWork()
	stored := w.stored()
	w.store.fail.Store(true)
	refused := func(route route, method string, call leakCall) {
		if !asksAccess(route) {
			// These answer without it. One that starts to ask needs a call of its own below, as the inbox has.
			for _, caller := range append([]leakCaller{{"admin", true}, {"admin", false}, signedOut}, outsiders...) {
				if caller == (leakCaller{"admin", true}) && strings.HasPrefix(route.path, "/v1/projects/") && strings.HasSuffix(route.path, "/access") {
					continue // It is what they ask for. project_people_test.go reads the refusal.
				}
				w.store.reads.Store(0)
				for _, target := range w.targetsOf(route) {
					w.both(caller, method, call, target)
				}
				if got := w.store.reads.Load(); got != 0 {
					t.Errorf("%s: %s %s read the project access %d times, want 0", caller, method, call.path, got)
				}
			}
			return
		}
		code := `"thread_unavailable"`
		if route.access == accessProject || route.access == accessNotebook {
			code = `"projects_unavailable"`
		}
		for _, caller := range outsiders {
			kind := submitterToken
			if caller.dashboard {
				kind = dashboardSubmitter
			}
			if route.callers&kind == 0 {
				continue
			}
			for _, target := range w.targetsOf(route) {
				limited, missing := w.both(caller, method, call, target)
				if limited != missing || !strings.HasPrefix(limited, "503 ") || !strings.Contains(limited, code) {
					t.Errorf("%s: %s %s answers\n  %s\n  and %s for a name that does not exist, want 503 %s", caller, method, call.path, limited, missing, code)
				}
			}
		}
	}
	eachLeakCall(t, refused)
	for _, path := range []string{"/v1/threads", "/v1/threads/events", "/v1/jobs", "/v1/digest", "/v1/goals", "/v1/templates", "/v1/schedules", "/v1/project-groups", leakCalendar(), "/v1/users/person/bob/work",
		"/v1/folder/notebooks", "/v1/folder/notebooks/search?q=paint", "/v1/folder/notebooks/working"} {
		route, _, _ := findRoute(strings.Split(path, "?")[0])
		refused(route, http.MethodGet, leakCall{path: path})
	}
	// The inbox is the caller's own, but what is in it is about tickets.
	refused(route{callers: signedIn, access: accessTicket}, http.MethodGet, leakCall{path: "/v1/notifications"})
	refused(route{callers: dashboard, access: accessNotebook}, http.MethodPost, leakCall{"/v1/folder/notebooks", `{"title":"Mine"}`})
	if now := w.stored(); !reflect.DeepEqual(now, stored) {
		t.Error("a refused call changed the store")
	}
	w.must(leakCaller{"admin", true}, "GET", "/v1/threads/"+w.targets[0].thread, "")
	for _, path := range []string{"/v1/threads", "/v1/goals", "/v1/goals/" + w.holdings[0].goal, "/v1/templates", "/v1/schedules", "/v1/digest", "/v1/notifications", leakCalendar(), "/v1/events/" + w.holdings[0].event} {
		w.must(leakCaller{"admin", false}, "GET", path, "")
	}
	for _, path := range []string{"", "/working", "/search?q=paint", "/" + limitedNotebook + "/pages", "/" + limitedNotebook + "/pages/" + leakMarker + ".md/live"} {
		w.must(leakCaller{"admin", true}, "GET", "/v1/folder/notebooks"+path, "")
	}
}

func TestProjectAccessIsReadOncePerRequest(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	w.addLimitedNotebook()
	w.addLimitedWork()
	w.limit("alice", "bob")
	// Without the sandbox, a queued run also asks why it waits, from the read that live pages share.
	w.handler.recordSandboxedLocked("worker", true, false, nil)
	thread, notes := "/v1/threads/"+w.targets[1].thread, "/v1/folder/notebooks/"+limitedNotebook
	asset := w.assetID(restjobs.AssetTicket, w.targets[0].thread)
	calls := []struct{ method, path, body string }{
		{"GET", "/v1/notifications", ""}, {"GET", "/v1/threads", ""}, {"GET", thread, ""}, {"GET", thread + "/entries", ""},
		{"POST", thread + "/comments", `{"body":"Hello @Bob"}`},
		{"PUT", thread + "/priority", `{"priority":"low"}`}, {"PUT", thread + "/assets/" + asset, ""}, {"DELETE", thread + "/assets/" + asset, ""},
		{"PUT", thread + "/owner", `{"owner":"bob"}`},
		{"POST", "/v1/threads", `{"repository":"` + limitedProject + `","task":"More","start":false,"owner":"bob"}`},
		{"POST", thread + "/jobs", `{"repository":"` + limitedProject + `","task":"Again"}`},
		{"GET", "/v1/jobs/" + w.targets[0].job, ""},
		{"GET", "/v1/goals", ""}, {"GET", "/v1/goals/" + w.holdings[0].goal, ""},
		{"POST", "/v1/goals", `{"project":"` + limitedProject + `","name":"More","owner":"bob"}`},
		{"PUT", "/v1/goals/" + w.holdings[0].goal, `{"owner":"bob"}`},
		{"GET", leakCalendar(), ""}, {"GET", "/v1/events/" + w.holdings[0].event, ""}, {"POST", "/v1/events", leakEvent(limitedProject, "More", 0)},
		{"GET", "/v1/project-groups", ""}, {"POST", "/v1/project-groups", `{"name":"More"}`}, {"PUT", "/v1/project-folders/" + openNotebook, `{"project":null,"from":null}`},
		{"GET", "/v1/templates", ""},
		{"PUT", "/v1/templates/" + w.holdings[0].template, `{"project":"` + limitedProject + `","name":"More","task":"More"}`},
		{"GET", "/v1/digest", ""},
		{"GET", "/v1/schedules", ""},
		{"POST", "/v1/schedules", `{"repository":"` + limitedProject + `","task":"More","cron":"0 0 1 1 *","assignee":{"kind":"person","owner":"bob"}}`},
		{"GET", "/v1/schedules/" + w.holdings[1].schedule + "/runs?limit=5", ""},
		{"GET", "/v1/folder/notebooks", ""}, {"GET", "/v1/folder/notebooks/working", ""}, {"GET", "/v1/folder/notebooks/search?q=paint", ""},
		{"GET", notes + "/results/" + w.notes[0].job, ""}, {"GET", notes + "/pages/" + leakMarker + ".md/live", ""}, {"GET", notes + "/delegations/" + w.notes[0].work, ""},
	}
	for _, caller := range []leakCaller{{"bob", true}, {"bob", false}, {"admin", true}, {"admin", false}} {
		for _, call := range calls {
			if caller.id == "admin" && strings.HasSuffix(call.path, "/jobs") {
				continue // Only the person who holds a ticket starts its runs.
			}
			if caller == (leakCaller{"bob", true}) && strings.HasPrefix(call.path, "/v1/schedules") {
				continue // The dashboard shows schedules to the admin only.
			}
			if !caller.dashboard && (strings.HasPrefix(call.path, "/v1/folder/") || strings.HasPrefix(call.path, "/v1/project-")) {
				continue
			}
			w.store.reads.Store(0)
			w.must(caller, call.method, call.path, call.body)
			// The admin asks for no access of their own; naming a teammate asks for that person's.
			names := strings.Contains(call.body, `"owner"`) || strings.HasSuffix(call.path, "/comments") || strings.HasSuffix(call.path, "/entries") || call.path == "/v1/schedules"
			want := int32(1)
			if caller.id == "admin" && !names {
				want = 0
			} else if strings.Contains(call.path, "/results/") {
				want = 2 // A database result is checked again after its slow read.
			}
			if got := w.store.reads.Load(); got != want {
				t.Errorf("%s: %s %s read the access %d times, want %d", caller, call.method, call.path, got, want)
			}
		}
	}
}
