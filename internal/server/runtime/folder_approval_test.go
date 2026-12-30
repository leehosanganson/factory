package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const folderTestSecret = "folder-worker-secret-0123456789abcdef"

// handlerTransport answers a client's calls from a handler, without a network.
type handlerTransport struct{ handler http.Handler }

func (h handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	res := httptest.NewRecorder()
	h.handler.ServeHTTP(res, r)
	return res.Result(), nil
}

func folderTestClient(handler http.Handler) *remoteWorkerClient {
	return &remoteWorkerClient{baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{handler}}, secret: folderTestSecret, workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
}

type folderTicketStore interface {
	restjobs.Manager
	restjobs.ThreadStore
	ClaimNextAttempt() (restjobs.AttemptClaim, error)
	RecordVerificationEvidenceForAttempt(restjobs.AttemptHandle, restjobs.VerificationEvidence) error
	FinishAttempt(restjobs.AttemptHandle, restjobs.Status) error
}

// folderTicket is alice's ticket on the project "site", with a real project, Worker steps and Controller.
type folderTicket struct {
	t                      *testing.T
	root, project, results string
	open                   func() folderTicketStore
	store                  folderTicketStore
	h                      *restapi.Handler
	worker                 *remoteWorkerClient
	id                     string
	runs                   []string
	checks                 [][]string
}

func newFolderTicket(t *testing.T, open func() folderTicketStore) *folderTicket {
	t.Helper()
	f := &folderTicket{t: t, results: resolvedTempDir(t), open: open}
	f.root, f.project = folderTestRoot(t)
	f.start()
	return f
}

// start opens the store with a new Controller, which knows nothing the store does not hold.
func (f *folderTicket) start() {
	f.t.Helper()
	f.store = f.open()
	keyFile := filepath.Join(resolvedTempDir(f.t), "api-key")
	if err := os.WriteFile(keyFile, []byte(strings.Repeat("k", 48)), 0o600); err != nil {
		f.t.Fatal(err)
	}
	key, err := restserver.LoadAPIKey(keyFile)
	if err != nil {
		f.t.Fatal(err)
	}
	f.h, err = restapi.New(f.store, key, restapi.Config{
		MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, DashboardOperatorID: "ops",
		Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil },
		RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: struct{ restapi.RemoteWorkerStore }{}},
	})
	if err != nil {
		f.t.Fatal(err)
	}
	f.worker = folderTestClient(f.h)
	f.sync()
}

// run lets the agent edit the ticket's workspace and returns the files the run lists. A nil edit only answers.
func (f *folderTicket) run(edit func(dir string) error) string {
	f.t.Helper()
	return f.runAgent(folderEditRunner{edit})
}

// begin admits the ticket's next run and claims it.
func (f *folderTicket) begin() restjobs.AttemptClaim {
	f.t.Helper()
	request := restjobs.Request{Repository: "site", Task: "change the site"}
	if f.id == "" {
		created, _, err := f.store.AdmitThreadAs("folder-ticket", "alice", request)
		if err != nil {
			f.t.Fatal(err)
		}
		f.id, f.runs = created.Thread.ID, []string{created.Jobs[0].ID}
	} else {
		_, job, _, err := f.store.AdmitThreadJobAs(f.id, "follow-up-"+f.runs[len(f.runs)-1], "alice", request)
		if err != nil {
			f.t.Fatal(err)
		}
		f.runs = append(f.runs, job.ID)
	}
	attempt, err := f.store.ClaimNextAttempt()
	if err != nil {
		f.t.Fatal(err)
	}
	return attempt
}

func (f *folderTicket) runAgent(agent harness.Runner) string {
	f.t.Helper()
	attempt := f.begin()
	ctx, id, position := context.Background(), f.runs[len(f.runs)-1], len(f.runs)
	controller := &folderTestController{}
	claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: "site"}, Job: remoteWorkerJob{ID: id, ThreadID: f.id, ThreadPosition: position}, Attempt: remoteWorkerAttempt{JobID: id, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
	claim.Job.Request.Repository, claim.Job.Request.Task = "site", "change the site"
	heartbeat := make(chan remoteHeartbeatResult, 1)
	heartbeat <- remoteHeartbeatResult{}
	config := restserver.RemoteWorkerConfig{ProjectsFolder: f.root, CommitName: folderCommitName, CommitEmail: folderCommitEmail, VerificationChecks: f.checks, Limits: restserver.RemoteWorkerLimits{JobTimeout: "10s", HarnessOutputBytes: 1024}}
	if err := runRemoteHarnessAttempt(ctx, ctx, func() {}, heartbeat, config, folderTestClient(controller), claim, agent, f.project, f.results, nil, ""); err != nil {
		f.t.Fatalf("run %d: %v", position, err)
	}
	if controller.finished.Status != restjobs.StatusSucceeded {
		f.t.Fatalf("run %d finished %+v", position, controller.finished)
	}
	if err := f.store.RecordVerificationEvidenceForAttempt(attempt.Attempt, restjobs.VerificationEvidence{Reply: controller.finished.Evidence.Reply, Changes: controller.finished.Evidence.Changes, AwaitingAnswer: controller.finished.Evidence.AwaitingAnswer}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.store.FinishAttempt(attempt.Attempt, restjobs.StatusSucceeded); err != nil {
		f.t.Fatal(err)
	}
	var listed []string
	for _, change := range controller.finished.Evidence.Changes {
		listed = append(listed, change.Path)
	}
	return strings.Join(listed, " ")
}

// sync reports the project and earlier results to the Controller, and returns the actions it hands out.
func (f *folderTicket) sync(results ...folderResult) []folderActionDelivery {
	f.t.Helper()
	projects, _ := scanProjectsFolder(context.Background(), f.root)
	response, err := f.worker.folderSync(context.Background(), folderSyncRequest{WorkerID: f.worker.workerID, BootID: f.worker.bootID, Projects: projects, Results: results})
	if err != nil {
		f.t.Fatal(err)
	}
	return response.Actions
}

// work takes the one waiting action and runs it in the project. The caller decides whether the answer arrives.
func (f *folderTicket) work() folderResult {
	f.t.Helper()
	actions := f.sync()
	if len(actions) != 1 {
		f.t.Fatalf("Worker was sent %+v, want one action", actions)
	}
	message, err := runFolderAction(context.Background(), f.root, actions[0])
	if err != nil {
		message = err.Error()
	}
	return folderResult{ID: actions[0].ID, OK: err == nil, Message: message}
}

// operate runs the operator's own apply or undo of the latest change.
func (f *folderTicket) operate(verb, run string) {
	f.t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/folder/projects/site/"+verb, strings.NewReader(`{"job_id":"`+run+`"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	f.h.ServeAsDashboardOperator(res, req)
	if res.Code != http.StatusAccepted {
		f.t.Fatalf("%s: %d %s", verb, res.Code, res.Body)
	}
	result := f.work()
	if !result.OK {
		f.t.Fatalf("%s: %s", verb, result.Message)
	}
	f.sync(result)
}

func (f *folderTicket) approve() {
	f.t.Helper()
	res := httptest.NewRecorder()
	f.h.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodPost, "/v1/threads/"+f.id+"/merge", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if res.Code != http.StatusAccepted {
		f.t.Fatalf("approve: %d %s", res.Code, res.Body)
	}
}

// offered returns the run whose change alice can approve.
func (f *folderTicket) offered() string {
	f.t.Helper()
	res := httptest.NewRecorder()
	f.h.ServeAsDashboardSubmitter(res, httptest.NewRequest(http.MethodGet, "/v1/threads/"+f.id, nil), restserver.Principal{ID: "alice", Role: "submitter"})
	var detail struct {
		Jobs []struct {
			ID     string                `json:"id"`
			Folder *restapi.FolderResult `json:"folder_result"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &detail); err != nil || res.Code != http.StatusOK {
		f.t.Fatalf("read the ticket: %d %s", res.Code, res.Body)
	}
	for _, job := range detail.Jobs {
		if job.Folder != nil && job.Folder.CanApprove {
			return job.ID
		}
	}
	return ""
}

func (f *folderTicket) done() bool {
	f.t.Helper()
	snapshot, err := f.store.GetThread(f.id)
	if err != nil {
		f.t.Fatal(err)
	}
	return snapshot.Thread.CompletedAt != nil
}

// approveAndClose approves, lets the Worker act and checks that the ticket closed.
func (f *folderTicket) approveAndClose() {
	f.t.Helper()
	f.approve()
	result := f.work()
	f.sync(result)
	if !result.OK || !f.done() {
		f.t.Fatalf("ticket closed %v, the Worker said %q", f.done(), result.Message)
	}
}

func (f *folderTicket) head() string { return folderTestGit(f.t, f.project, "rev-parse", "HEAD") }

// brings lists the files that merging the latest run's branch changes in the project.
func (f *folderTicket) brings() string {
	f.t.Helper()
	return strings.Join(strings.Fields(folderTestGit(f.t, f.project, "diff", "--name-only", "HEAD...factory/"+f.runs[len(f.runs)-1][:8])), " ")
}

func (f *folderTicket) has(name string) bool {
	_, err := os.Stat(filepath.Join(f.project, name))
	return err == nil
}

func writeEdit(name, text string) func(string) error {
	return func(dir string) error { return os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600) }
}

func removeEdit(names ...string) func(string) error {
	return func(dir string) error {
		var errs []error
		for _, name := range names {
			errs = append(errs, os.Remove(filepath.Join(dir, name)))
		}
		return errors.Join(errs...)
	}
}

func folderTicketMemory(t *testing.T) func() folderTicketStore {
	return func() folderTicketStore {
		store, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 16, MaxEventsPerJob: 32})
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
}

// folderTicketDatabase keeps the ticket when the Controller starts again.
func folderTicketDatabase(t *testing.T) func() folderTicketStore {
	path := filepath.Join(resolvedTempDir(t), "jobs.db")
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	var store *restjobs.SQLiteStore
	t.Cleanup(func() { _ = store.CloseStore() })
	return func() folderTicketStore {
		t.Helper()
		if store != nil {
			if err := store.CloseStore(); err != nil {
				t.Fatal(err)
			}
		}
		var err error
		store, err = restjobs.OpenSQLiteStore(path, restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 16, MaxEventsPerJob: 32})
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
}

// A new Controller does not know the change was applied, so it offers it again. Approve then only closes the ticket.
func TestApproveClosesATicketWhoseChangeWasAppliedBeforeARestart(t *testing.T) {
	f := newFolderTicket(t, folderTicketDatabase(t))
	f.run(writeEdit("one.txt", "1\n"))
	f.operate("apply", f.runs[0])
	applied := f.head()
	f.run(nil)
	f.start()
	if got := f.offered(); got != f.runs[0] {
		t.Fatalf("offered %q, want the first run", got)
	}
	f.approveAndClose()
	if f.head() != applied || !f.has("one.txt") {
		t.Fatal("approving an applied change changed the project")
	}
}

func TestApproveAgainAfterALostWorkerReplyClosesTheTicket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFolderTicket(t, folderTicketMemory(t))
		f.run(writeEdit("one.txt", "1\n"))
		f.approve()
		lost := f.work()
		applied := f.head()
		time.Sleep(4 * time.Minute)
		f.sync()
		if f.done() || f.offered() != f.runs[0] {
			t.Fatalf("closed %v, offered %q", f.done(), f.offered())
		}
		// A reply this late does not count.
		f.sync(lost)
		if f.done() {
			t.Fatal("a late reply closed the ticket")
		}
		f.approveAndClose()
		if f.head() != applied {
			t.Fatal("the second approval added a commit")
		}
	})
}

// A run that asks a question while a check fails saves no branch. When the next run fails, Approve must not offer that
// work: it offers the change saved before it, or nothing.
func TestApproveNeverOffersWorkThatWasNotSaved(t *testing.T) {
	for _, saved := range []bool{false, true} {
		f := newFolderTicket(t, folderTicketMemory(t))
		want := ""
		if saved {
			f.run(writeEdit("one.txt", "1\n"))
			want = f.runs[0]
		}
		f.checks = [][]string{{"false"}}
		if got := f.runAgent(&askRunner{writes: "half.txt", reply: "FACTORY-ASK-NONCE: Which colour?"}); got != "" {
			t.Fatalf("a run that saved nothing lists %q", got)
		}
		if err := f.store.FinishAttempt(f.begin().Attempt, restjobs.StatusFailed); err != nil {
			t.Fatal(err)
		}
		if got := f.offered(); got != want {
			t.Fatalf("saved %v: Approve offers run %q, want %q", saved, got, want)
		}
		if saved {
			f.approveAndClose()
			if !f.has("one.txt") || f.has("half.txt") {
				t.Fatalf("project has one.txt %v and half.txt %v", f.has("one.txt"), f.has("half.txt"))
			}
			continue
		}
		f.checks = nil
		if got := f.run(nil); got != "half.txt" || f.offered() != f.runs[2] {
			t.Fatalf("the run after it lists %q and Approve offers %q", got, f.offered())
		}
	}
}

func TestApproveClosesATicketWhoseChangesWereAllTakenBack(t *testing.T) {
	f := newFolderTicket(t, folderTicketMemory(t))
	before := f.head()
	f.run(writeEdit("one.txt", "1\n"))
	if got := f.run(removeEdit("one.txt")); got != "one.txt" || f.brings() != "" {
		t.Fatalf("taking the change back lists %q, its branch brings %q", got, f.brings())
	}
	f.approveAndClose()
	if f.head() != before {
		t.Fatal("approving a branch that adds nothing added a commit")
	}
}

// Approve is the explicit choice to apply a change, so an undone one is offered again and comes back whole, with the
// earlier runs' files, whether or not the project moved on after the undo.
func TestUndoneFolderChangeIsOfferedAgainAfterAnAnswer(t *testing.T) {
	for _, later := range []bool{false, true} {
		f := newFolderTicket(t, folderTicketMemory(t))
		f.run(writeEdit("one.txt", "1\n"))
		f.run(writeEdit("two.txt", "2\n"))
		f.operate("apply", f.runs[1])
		f.operate("undo", f.runs[1])
		if f.has("one.txt") || f.has("two.txt") {
			t.Fatal("undo left the changes in the project")
		}
		if later {
			folderTestGit(t, f.project, "commit", "-q", "--allow-empty", "-m", "Later")
		}
		f.run(nil)
		if got := f.offered(); got != f.runs[1] {
			t.Fatalf("offered %q, want the undone run", got)
		}
		f.approveAndClose()
		if !f.has("one.txt") || !f.has("two.txt") {
			t.Fatalf("later commit %v: the ticket closed with one.txt %v and two.txt %v in the project", later, f.has("one.txt"), f.has("two.txt"))
		}
	}
}

// What a person reviews is what Approve brings into the project.
func TestFolderFollowUpListsWhatItsBranchBrings(t *testing.T) {
	list := func(f *folderTicket, want string, edit func(string) error) {
		f.t.Helper()
		if got := f.run(edit); got != want || f.brings() != want {
			f.t.Fatalf("run %d lists %q and its branch brings %q, want %q", len(f.runs), got, f.brings(), want)
		}
	}
	t.Run("earlier change waits", func(t *testing.T) {
		f := newFolderTicket(t, folderTicketMemory(t))
		list(f, "one.txt", writeEdit("one.txt", "1\n"))
		if got := f.run(nil); got != "" {
			t.Fatalf("an answer lists %q", got)
		}
		list(f, "one.txt two.txt", writeEdit("two.txt", "2\n"))
		list(f, "two.txt", removeEdit("one.txt"))
	})
	t.Run("earlier change applied", func(t *testing.T) {
		f := newFolderTicket(t, folderTicketMemory(t))
		list(f, "one.txt", writeEdit("one.txt", "1\n"))
		f.operate("apply", f.runs[0])
		f.checks = [][]string{{"sh", "-c", `printf 'two.txt\0' | cmp - "$FACTORY_CHANGED_FILES"`}}
		list(f, "two.txt", writeEdit("two.txt", "2\n"))
		f.approveAndClose()
		if !f.has("one.txt") || !f.has("two.txt") {
			t.Fatal("a change is missing from the project")
		}
	})
	t.Run("earlier change applied and undone", func(t *testing.T) {
		f := newFolderTicket(t, folderTicketMemory(t))
		list(f, "one.txt", writeEdit("one.txt", "1\n"))
		f.operate("apply", f.runs[0])
		f.operate("undo", f.runs[0])
		list(f, "two.txt", writeEdit("two.txt", "2\n"))
		f.approveAndClose()
		if f.has("one.txt") || !f.has("two.txt") {
			t.Fatalf("one.txt %v, two.txt %v; Approve must bring only what was listed", f.has("one.txt"), f.has("two.txt"))
		}
	})
}
