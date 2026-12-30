package restworker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/workflow"
	"github.com/leehosanganson/factory/internal/workspace"
)

const (
	executorJobID      = "01234567-89ab-4cde-8fab-0123456789ab"
	restJobOutputLimit = 16 << 20
)

type testWorkspaceManager struct {
	root         string
	workspace    restworkspace.Workspace
	createdID    string
	markedID     string
	markErr      error
	createErr    error
	createFn     func(context.Context) (restworkspace.Workspace, error)
	verifyErr    error
	verifyCalls  int
	verifiedPath string
	revision     restworkspace.SourceRevision
	captureErr   error
}

func (m *testWorkspaceManager) RepositoryRoot() string { return m.root }

func (m *testWorkspaceManager) VerifyResultDirectory(path string) error {
	m.verifyCalls++
	m.verifiedPath = path
	if m.verifyErr != nil {
		return m.verifyErr
	}
	if filepath.Clean(path) != path || (filepath.Base(path) != executorJobID && filepath.Base(filepath.Dir(filepath.Dir(path))) != executorJobID) {
		return errors.New("invalid result directory")
	}
	return nil
}

func (m *testWorkspaceManager) CaptureContext(context.Context) (restworkspace.SourceRevision, error) {
	return m.revision, m.captureErr
}

func (m *testWorkspaceManager) CreateRevisionContext(ctx context.Context, id string, revision restworkspace.SourceRevision) (restworkspace.Workspace, error) {
	m.createdID = id
	if m.createFn != nil {
		return m.createFn(ctx)
	}
	if m.createErr != nil {
		return restworkspace.Workspace{}, m.createErr
	}
	workspace := m.workspace
	workspace.SourceRevision = revision
	return workspace, nil
}

func (m *testWorkspaceManager) CreateAttemptRevisionContext(ctx context.Context, id string, generation int64, revision restworkspace.SourceRevision) (restworkspace.Workspace, error) {
	m.createdID = id
	if generation == 0 {
		return m.CreateRevisionContext(ctx, id, revision)
	}
	if m.createFn != nil {
		return m.createFn(ctx)
	}
	if m.createErr != nil {
		return restworkspace.Workspace{}, m.createErr
	}
	workspace := m.workspace
	workspace.Generation = generation
	workspace.WorktreePath = filepath.Join(filepath.Dir(workspace.WorktreePath), "attempts", fmt.Sprint(generation), "worktree")
	workspace.StatePath = filepath.Join(filepath.Dir(workspace.WorktreePath), "state")
	workspace.OutputPath = filepath.Join(filepath.Dir(workspace.WorktreePath), "output")
	workspace.SourceRevision = revision
	if err := os.MkdirAll(filepath.Dir(workspace.WorktreePath), 0o700); err != nil {
		return restworkspace.Workspace{}, err
	}
	if output, err := exec.Command("git", "-C", m.root, "worktree", "add", "--detach", workspace.WorktreePath, "HEAD").CombinedOutput(); err != nil {
		return restworkspace.Workspace{}, fmt.Errorf("create attempt fixture worktree: %v: %s", err, output)
	}
	for _, path := range []string{workspace.StatePath, workspace.OutputPath} {
		if err := os.Mkdir(path, 0o700); err != nil {
			return restworkspace.Workspace{}, err
		}
	}
	m.workspace = workspace
	return workspace, nil
}

func (m *testWorkspaceManager) RetainedWorkspaceForGeneration(id string, generation int64) (restworkspace.Workspace, error) {
	workspace := m.workspace
	workspace.Generation = generation
	workspace.WorktreePath = filepath.Join(filepath.Dir(workspace.WorktreePath), "attempts", fmt.Sprint(generation), "worktree")
	workspace.StatePath = filepath.Join(filepath.Dir(workspace.WorktreePath), "state")
	workspace.OutputPath = filepath.Join(filepath.Dir(workspace.WorktreePath), "output")
	return workspace, nil
}

func (m *testWorkspaceManager) MarkSucceeded(id string) error {
	m.markedID = id
	return m.markErr
}

func TestFactoryExecutorRejectsReplyBeforeWorkflow(t *testing.T) {
	job := restjobs.Snapshot{ID: executorJobID, Request: restjobs.Request{Reply: &restjobs.ReplyRef{Agent: "pi"}}}
	result := (&FactoryExecutor{}).Execute(context.Background(), job, restjobs.AttemptHandle{})
	if result.Err == nil || !strings.Contains(result.Err.Error(), "require a remote Worker") {
		t.Fatalf("reply result: %+v", result)
	}
}

func TestProviderReconciliationUsesExactGenerationAndLegacyWorkspace(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "test@example.com"}, {"config", "user.name", "Reconcile Test"}} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exec.Command("git", "-C", repo, "add", "tracked").Run()
	if output, err := exec.Command("git", "-C", repo, "commit", "-q", "-m", "base").CombinedOutput(); err != nil {
		t.Fatalf("commit source: %v: %s", err, output)
	}
	manager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: repo, ResultsRoot: filepath.Join(root, "server", "results")})
	if err != nil {
		t.Fatal(err)
	}
	server := restserver.DefaultConfig()
	server.Repositories = map[string]string{"trusted": repo}
	server.Harness = restserver.HarnessConfig{Executable: "agent", Args: []string{"{task}", "{system_prompt}"}}
	server.APIKeyFile = filepath.Join(root, "api-key")
	server.Limits.JobTimeout = "10s"
	executor, err := NewFactoryExecutor(FactoryExecutorConfig{Server: server, Workflow: workflow.DefaultConfig(), Workspaces: map[string]WorkspaceManager{"trusted": manager}})
	if err != nil {
		t.Fatal(err)
	}
	executor.server.Provider.Backend = "github"
	executor.server.Provider.Repositories = map[string]string{"trusted": "acme/widget"}
	executor.server.Provider.BaseBranch = "main"
	publish := func(t *testing.T, generation int64, legacy bool) (string, string) {
		t.Helper()
		var workspace restworkspace.Workspace
		if legacy {
			workspace, err = manager.Create(executorJobID)
		} else {
			var revision restworkspace.SourceRevision
			revision, err = manager.CaptureContext(context.Background())
			if err == nil {
				workspace, err = manager.CreateAttemptRevisionContext(context.Background(), executorJobID, generation, revision)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, config := range [][2]string{{"user.email", "test@example.com"}, {"user.name", "Reconcile Test"}} {
			if output, err := exec.Command("git", "-C", workspace.WorktreePath, "config", config[0], config[1]).CombinedOutput(); err != nil {
				t.Fatalf("configure attempt %s: %v: %s", config[0], err, output)
			}
		}
		if err := os.WriteFile(filepath.Join(workspace.WorktreePath, "change"), []byte("change\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		branch := "factory/job/" + executorJobID
		for _, args := range [][]string{{"add", "change"}, {"commit", "-q", "-m", "change"}, {"switch", "-c", branch}} {
			if output, err := exec.Command("git", append([]string{"-C", workspace.WorktreePath}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v: %s", args, err, output)
			}
		}
		commit, err := exec.Command("git", "-C", workspace.WorktreePath, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return workspace.WorktreePath, strings.TrimSpace(string(commit))
	}
	legacyPath, legacyCommit := publish(t, 0, true)
	attemptPath, commit := publish(t, 2, false)
	job := executorJob("read-only reconciliation")
	job.Status = restjobs.StatusFailed
	attempt := restjobs.ProviderAttempt{Generation: 2, Provider: "github", Repository: "acme/widget", Branch: "factory/job/" + executorJobID, Commit: commit}
	var calls int
	reconciler := testJobReconciler(func(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
		calls++
		if request.Worktree != attemptPath {
			t.Errorf("lookup worktree = %q, want exact generation path %q", request.Worktree, attemptPath)
		}
		return restprovider.Outcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: attempt.Branch, Commit: commit, State: "open"}, nil
	})
	ineligible := job
	ineligible.Status = restjobs.StatusRunning
	if outcome, err := executor.ReconcileProvider(context.Background(), ineligible, attempt, reconciler); err == nil || !outcome.Equal(restjobs.ProviderOutcome{}) || calls != 0 {
		t.Fatalf("ineligible reconciliation = %+v, %v, calls=%d; want rejection without provider lookup", outcome, err, calls)
	}
	wantOutcome := restjobs.ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: attempt.Branch, Commit: commit, State: "open"}
	if outcome, err := executor.ReconcileProvider(context.Background(), job, attempt, reconciler); err != nil || !outcome.Equal(wantOutcome) || calls != 1 {
		t.Fatalf("eligible reconciliation = %+v, %v, calls=%d; want %+v and one provider lookup", outcome, err, calls, wantOutcome)
	}
	if _, err := executor.ReconcileInterruptedProvider(context.Background(), job, attempt, reconciler); err != nil || calls != 2 {
		t.Fatalf("generation reconciliation = %v calls=%d", err, calls)
	}
	missing := attempt
	missing.Generation = 3
	if _, err := executor.ReconcileInterruptedProvider(context.Background(), job, missing, reconciler); err == nil || calls != 2 {
		t.Fatalf("missing generation fell back: err=%v lookup calls=%d", err, calls)
	}
	legacy := attempt
	legacy.Generation = 0
	legacy.Commit = legacyCommit
	if _, err := executor.ReconcileInterruptedProvider(context.Background(), job, legacy, testJobReconciler(func(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
		if request.Worktree != legacyPath {
			t.Errorf("legacy lookup worktree = %q, want %q", request.Worktree, legacyPath)
		}
		return restprovider.Outcome{Provider: "github", Repository: "acme/widget", Number: 8, URL: "https://github.com/acme/widget/pull/8", Branch: legacy.Branch, Commit: legacy.Commit, State: "open"}, nil
	})); err != nil {
		t.Fatalf("legacy reconciliation failed: %v", err)
	}

	// With a GitLab backend, only a GitLab attempt for the configured project
	// is looked up.
	executor.server.Provider.Backend = "gitlab"
	executor.server.Provider.Repositories = map[string]string{"trusted": "group/sub/widget"}
	if _, err := executor.ReconcileInterruptedProvider(context.Background(), job, attempt, reconciler); err == nil || calls != 2 {
		t.Fatalf("GitHub attempt looked up with a GitLab backend: err=%v calls=%d", err, calls)
	}
	gitLabAttempt := attempt
	gitLabAttempt.Provider, gitLabAttempt.Repository = "gitlab", "group/sub/widget"
	gitLabOutcome := restjobs.ProviderOutcome{Provider: "gitlab", Repository: "group/sub/widget", Number: 4, URL: "https://gitlab.example.com/group/sub/widget/-/merge_requests/4", Branch: attempt.Branch, Commit: commit, State: "open"}
	outcome, err := executor.ReconcileInterruptedProvider(context.Background(), job, gitLabAttempt, testJobReconciler(func(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
		if request.Repository != "group/sub/widget" {
			t.Errorf("GitLab lookup repository = %q", request.Repository)
		}
		return restprovider.Outcome{Provider: gitLabOutcome.Provider, Repository: gitLabOutcome.Repository, Number: gitLabOutcome.Number, URL: gitLabOutcome.URL, Branch: gitLabOutcome.Branch, Commit: gitLabOutcome.Commit, State: gitLabOutcome.State}, nil
	}))
	if err != nil || !outcome.Equal(gitLabOutcome) {
		t.Fatalf("GitLab reconciliation = %+v, %v", outcome, err)
	}
}

type testJobReconciler func(context.Context, restprovider.PublishRequest) (restprovider.Outcome, error)

func (f testJobReconciler) Reconcile(ctx context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
	return f(ctx, request)
}

func TestFactoryExecutorAndWorkerPersistUncertainProviderAttempt(t *testing.T) {
	databaseDir, err := os.MkdirTemp(t.TempDir(), "sqlite-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(databaseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(databaseDir, "jobs.db")
	store, err := restjobs.OpenSQLiteStore(database, restjobs.Config{
		QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 16,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	job, _, err := store.Admit("uncertain-publish", restjobs.Request{Repository: "trusted", Task: "publish verified change"})
	if err != nil {
		t.Fatal(err)
	}

	agent := &executorTestAgent{createFileDuringStage: "implement"}
	executor, _, repo := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	canonicalDatabaseDir, err := filepath.EvalSymlinks(databaseDir)
	if err != nil {
		t.Fatal(err)
	}
	resultsRoot := filepath.Join(canonicalDatabaseDir, "results")
	if err := os.Mkdir(resultsRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	workspaceManager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: repo, ResultsRoot: resultsRoot})
	if err != nil {
		t.Fatal(err)
	}
	executor.workspaces["trusted"] = workspaceManager
	executor.server.Provider.Repositories = map[string]string{"trusted": "acme/widget"}
	executor.server.Provider.BaseBranch = "main"
	executor.recordProviderAttempt = store.RecordProviderAttemptForAttempt
	executor.markProviderAttemptUncertain = store.MarkProviderAttemptUncertainForAttempt
	executor.recordVerificationEvidence = store.RecordVerificationEvidenceForAttempt
	attemptBeforePublish := make(chan restjobs.ProviderAttempt, 1)
	executor.provider = testJobPublisher(func(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
		attempt, err := store.ProviderAttempt(request.JobID)
		if err != nil {
			t.Errorf("ProviderAttempt(%q) during Publish = %v", request.JobID, err)
		} else {
			attemptBeforePublish <- attempt
		}
		return restprovider.Outcome{}, fmt.Errorf("%w: simulated lost response", restprovider.ErrUncertain)
	})

	coordinator, err := New(store, executor, CoordinatorConfig{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := coordinator.Shutdown(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	}()

	failed := waitForStatus(t, store, job.ID, restjobs.StatusFailed)
	if failed.Provider != nil {
		t.Fatalf("uncertain publication recorded provider outcome: %+v", failed.Provider)
	}
	select {
	case attempt := <-attemptBeforePublish:
		if attempt.Generation != 1 || attempt.Provider != "github" || attempt.Repository != "acme/widget" || attempt.Branch != "factory/job/"+job.ID || attempt.Commit == "" || attempt.Uncertain {
			t.Fatalf("persisted provider attempt visible during Publish = %+v", attempt)
		}
	case <-time.After(time.Second):
		t.Fatal("Publisher.Publish did not observe the persisted provider attempt")
	}
	persisted, err := store.ProviderAttempt(job.ID)
	if err != nil || !persisted.Uncertain {
		t.Fatalf("provider attempt after ErrUncertain = %+v, %v; want marked uncertain", persisted, err)
	}
	inspected, err := store.Get(job.ID)
	if err != nil || inspected.Status != restjobs.StatusFailed || inspected.Provider != nil {
		t.Fatalf("uncertain job inspection = %+v, %v; want failed with no provider outcome", inspected, err)
	}
	history, err := store.History(job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Events) == 0 || history.Events[len(history.Events)-1].Type != string(restjobs.StatusFailed) {
		t.Fatalf("uncertain job history = %+v, want terminal failed event", history.Events)
	}
}

func TestFactoryExecutorAndWorkerPersistSuccessfulProviderOutcomeBeforeCompletion(t *testing.T) {
	databaseDir, err := os.MkdirTemp(t.TempDir(), "sqlite-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(databaseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(databaseDir, "jobs.db"), restjobs.Config{
		QueueCapacity: 1, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 16,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	job, _, err := store.Admit("successful-publish", restjobs.Request{Repository: "trusted", Task: "publish verified change"})
	if err != nil {
		t.Fatal(err)
	}

	agent := &executorTestAgent{createFileDuringStage: "implement"}
	executor, _, repo := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	canonicalDatabaseDir, err := filepath.EvalSymlinks(databaseDir)
	if err != nil {
		t.Fatal(err)
	}
	workspaceManager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: repo, ResultsRoot: filepath.Join(canonicalDatabaseDir, "results")})
	if err != nil {
		t.Fatal(err)
	}
	executor.workspaces["trusted"] = workspaceManager
	executor.server.Provider.Repositories = map[string]string{"trusted": "acme/widget"}
	executor.server.Provider.BaseBranch = "main"
	executor.recordProviderAttempt = store.RecordProviderAttemptForAttempt
	executor.recordVerificationEvidence = store.RecordVerificationEvidenceForAttempt
	type publishObservation struct {
		request restprovider.PublishRequest
		attempt restjobs.ProviderAttempt
	}
	published := make(chan publishObservation, 1)
	outcome := restprovider.Outcome{
		Provider: "github", Repository: "acme/widget", Number: 7,
		URL: "https://github.com/acme/widget/pull/7", Branch: restprovider.JobBranch(job.ID), State: "open",
	}
	executor.provider = testJobPublisher(func(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
		attempt, err := store.ProviderAttempt(request.JobID)
		if err != nil {
			t.Errorf("ProviderAttempt(%q) during Publish = %v", request.JobID, err)
			return restprovider.Outcome{}, err
		}
		outcome.Commit = request.Commit
		outcome.Branch = request.Branch
		published <- publishObservation{request: request, attempt: attempt}
		return outcome, nil
	})

	completionObserved := make(chan restjobs.Snapshot, 1)
	observingExecutor := testCompletionObserver{
		Executor: executor,
		beforeComplete: func() {
			stored, err := store.Get(job.ID)
			if err != nil {
				t.Errorf("Get(%q) before Complete = %v", job.ID, err)
				return
			}
			completionObserved <- stored
		},
	}
	coordinator, err := New(store, observingExecutor, CoordinatorConfig{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := coordinator.Shutdown(ctx); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	}()

	final := waitForStatus(t, store, job.ID, restjobs.StatusSucceeded)
	var publishAttempt restjobs.ProviderAttempt
	select {
	case observation := <-published:
		publishAttempt = observation.attempt
		if observation.request.JobID != job.ID || observation.request.Repository != "acme/widget" {
			t.Errorf("Publish request identity = %+v", observation.request)
		}
		if want := restprovider.JobBranch(job.ID); observation.request.Branch != want || observation.attempt.Branch != want {
			t.Errorf("publish/persisted branches = %q/%q, want %q", observation.request.Branch, observation.attempt.Branch, want)
		}
		if observation.request.Commit == "" || observation.request.Commit != observation.attempt.Commit {
			t.Errorf("publish commit = %q, persisted attempt commit = %q; want same non-empty commit", observation.request.Commit, observation.attempt.Commit)
		}
		if observation.attempt.Generation != 1 || observation.attempt.Provider != "github" || observation.attempt.Repository != "acme/widget" || observation.attempt.Uncertain {
			t.Errorf("persisted attempt during Publish = %+v", observation.attempt)
		}
	case <-time.After(time.Second):
		t.Fatal("Publisher.Publish was not called")
	}
	select {
	case beforeComplete := <-completionObserved:
		if beforeComplete.Status != restjobs.StatusRunning || beforeComplete.Provider == nil {
			t.Fatalf("job before Executor.Complete = %+v; want running with provider outcome", beforeComplete)
		}
		want := restjobs.ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: restprovider.JobBranch(job.ID), Commit: publishAttempt.Commit, State: "open"}
		if beforeComplete.Provider.Commit == "" || beforeComplete.Provider.Commit != publishAttempt.Commit || !beforeComplete.Provider.Equal(want) {
			t.Fatalf("persisted provider outcome before Complete = %+v, want %+v", beforeComplete.Provider, want)
		}
	case <-time.After(time.Second):
		t.Fatal("Executor.Complete did not inspect the running job with persisted provider outcome")
	}
	if final.Provider == nil {
		t.Fatalf("final succeeded snapshot has no provider outcome: %+v", final)
	}
	wantFinal := restjobs.ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: restprovider.JobBranch(job.ID), Commit: publishAttempt.Commit, State: "open"}
	if final.Provider.Commit == "" || final.Provider.Commit != publishAttempt.Commit || !final.Provider.Equal(wantFinal) {
		t.Fatalf("final provider outcome = %+v, want %+v", final.Provider, wantFinal)
	}
}

type testCompletionObserver struct {
	Executor
	beforeComplete func()
}

func (e testCompletionObserver) Complete(ctx context.Context, job restjobs.Snapshot, attempt restjobs.AttemptHandle, result ExecutionResult) error {
	e.beforeComplete()
	return e.Executor.Complete(ctx, job, attempt, result)
}

func TestFactoryExecutorCompleteRejectsUnpersistedProviderOutcome(t *testing.T) {
	executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	executor.provider = testJobPublisher(func(context.Context, restprovider.PublishRequest) (restprovider.Outcome, error) {
		return restprovider.Outcome{}, nil
	})
	result := ExecutionResult{
		ProviderOutcome:         &restjobs.ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: restprovider.JobBranch(executorJobID), Commit: "0123456789abcdef0123456789abcdef01234567", State: "open"},
		ProviderOutcomeRequired: true,
	}

	err := executor.Complete(context.Background(), executorJob("unpersisted provider outcome"), executorAttempt(), result)
	if err != errExecutionFailed {
		t.Fatalf("Complete() error = %v, want generic execution failure", err)
	}
}

func TestFactoryExecutorCompleteLegacyAttemptRequiresWorkspaceManager(t *testing.T) {
	executor, manager, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	delete(executor.workspaces, "trusted")

	err := executor.Complete(context.Background(), executorJob("legacy completion"), restjobs.AttemptHandle{}, ExecutionResult{})
	if err != errExecutionFailed {
		t.Fatalf("Complete() error = %v, want generic execution failure", err)
	}
	if manager.markedID != "" {
		t.Fatalf("workspace marker called after manager removal: %q", manager.markedID)
	}
}

func TestFactoryExecutorCompleteLegacyAttemptSanitizesMarkSucceededError(t *testing.T) {
	executor, manager, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	manager.markErr = errors.New("private marker filesystem detail")

	err := executor.Complete(context.Background(), executorJob("legacy completion"), restjobs.AttemptHandle{}, ExecutionResult{})
	if err != errExecutionFailed {
		t.Fatalf("Complete() error = %v, want generic execution failure", err)
	}
	if strings.Contains(err.Error(), "private marker filesystem detail") {
		t.Fatalf("Complete() leaked marker error: %v", err)
	}
	if manager.markedID != executorJobID {
		t.Fatalf("MarkSucceeded() attempted for %q, want %q", manager.markedID, executorJobID)
	}
}

func TestProviderExecutionCannotMarkWorkspaceCompleteBeforeOutcomePersistence(t *testing.T) {
	executor, manager, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	executor.provider = testJobPublisher(func(context.Context, restprovider.PublishRequest) (restprovider.Outcome, error) {
		return restprovider.Outcome{}, nil
	})
	if err := executor.Complete(context.Background(), executorJob("protect provider side effect"), executorAttempt(), ExecutionResult{}); err == nil {
		t.Fatal("provider-configured job marked complete without persisted outcome")
	}
	if manager.markedID != "" {
		t.Fatalf("workspace marked complete prematurely: %q", manager.markedID)
	}
	job := executorJob("complete after durable provider outcome")
	job.Provider = &restjobs.ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: "factory/job/01234567-89ab-4cde-8fab-0123456789ab", Commit: "abc123", State: "open"}
	if err := executor.Complete(context.Background(), job, executorAttempt(), ExecutionResult{ProviderOutcome: job.Provider, ProviderOutcomeRequired: true}); err != nil {
		t.Fatal(err)
	}
	if manager.markedID != "" {
		t.Fatalf("provider completion attempted legacy cleanup marker: %q", manager.markedID)
	}
}

type testJobPublisher func(context.Context, restprovider.PublishRequest) (restprovider.Outcome, error)

func (f testJobPublisher) Publish(ctx context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
	return f(ctx, request)
}
func (f testJobPublisher) Ping(context.Context) error { return nil }

type executorTestAgent struct {
	tasks                 []string
	calls                 []string
	output                io.Writer
	failAt                string
	block                 bool
	outputBytes           int
	createFileDuringStage string
}

func (a *executorTestAgent) WithOutputWriter(output io.Writer) workflow.Agent {
	return a
}

func (a *executorTestAgent) Run(stage, prompt, task, workdir, log string) error {
	return a.RunWithContext(context.Background(), stage, prompt, task, workdir, log)
}

func (a *executorTestAgent) RunWithContext(ctx context.Context, stage, _, task, workdir, logPath string) error {
	a.tasks = append(a.tasks, task)
	a.calls = append(a.calls, stage)
	if stage == a.createFileDuringStage {
		if err := os.WriteFile(filepath.Join(workdir, "provider-change"), []byte("verified\n"), 0o600); err != nil {
			return err
		}
	}
	if _, err := os.Stat(logPath); err == nil {
		return errors.New("unexpected per-stage transcript")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	size := a.outputBytes
	if size == 0 {
		size = 16
	}
	if a.output != nil {
		_, _ = io.WriteString(a.output, strings.Repeat(stage[:1], size))
	}
	if a.block {
		<-ctx.Done()
		return ctx.Err()
	}
	if a.failAt == stage {
		return errors.New("private agent failure detail")
	}
	return nil
}

func newExecutorFixture(t *testing.T, timeout string, outputLimit int, agent *executorTestAgent, checks ...[]string) (*FactoryExecutor, *testWorkspaceManager, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "test@example.com"}, {"config", "user.name", "REST executor test"}} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked"), []byte("baseline\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "tracked"}, {"commit", "-q", "-m", "baseline"}} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	jobDir := filepath.Join(root, executorJobID)
	if err := os.Mkdir(jobDir, 0o700); err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(jobDir, "worktree")
	if output, err := exec.Command("git", "-C", repo, "worktree", "add", "--detach", worktree, "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("create test worktree: %v: %s", err, output)
	}
	state := filepath.Join(jobDir, "state")
	outputDir := filepath.Join(jobDir, "output")
	for _, dir := range []string{state, outputDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	manager := &testWorkspaceManager{root: repo, revision: restworkspace.SourceRevision{Commit: strings.TrimSpace(nestedGit(t, repo, "rev-parse", "HEAD")), Tree: strings.TrimSpace(nestedGit(t, repo, "rev-parse", "HEAD^{tree}"))}, workspace: restworkspace.Workspace{
		JobID: executorJobID, WorktreePath: worktree, StatePath: state, OutputPath: outputDir,
	}}
	server := restserver.DefaultConfig()
	server.Repositories = map[string]string{"trusted": repo}
	server.Harness = restserver.HarnessConfig{Executable: "rest-agent", Args: []string{"{task}", "{system_prompt}"}}
	server.APIKeyFile = filepath.Join(root, "api-key")
	server.Limits.JobTimeout = timeout
	server.Limits.HarnessOutput = outputLimit
	workflowConfig := workflow.Config{
		Command: "placeholder", Args: []string{"{task}", "{system_prompt}"}, StateDir: state,
		PipelineChecks: checks, AutoPublish: true,
	}
	executor, err := NewFactoryExecutor(FactoryExecutorConfig{
		Server: server, Workflow: workflowConfig,
		Workspaces: map[string]WorkspaceManager{"trusted": manager},
	})
	if err != nil {
		t.Fatalf("NewFactoryExecutor() error = %v", err)
	}
	executor.agent = func(_ workflow.Config, _ []string, output io.Writer) workflow.Agent {
		agent.output = output
		return agent
	}
	return executor, manager, repo
}

func TestAgentCriteriaExecutor(t *testing.T) {
	for _, mode := range []string{"colour", "own commit", "own files", "failed document", "long document", "unmarked document", "cut document", "full log", "failed full log"} {
		t.Run(mode, func(t *testing.T) { testCriteriaExecutor(t, mode) })
	}
}

func testCriteriaExecutor(t *testing.T, mode string) {
	fail, limit := strings.HasPrefix(mode, "failed"), 64<<10
	full := strings.HasSuffix(mode, "full log")
	if full {
		// Neither the answer nor the errors fill the log alone.
		limit = 10500
	}
	if mode == "cut document" {
		// The limit falls inside the ID of an answer.
		limit = 10000 + len("document error\n end of diagnostics\n00000000") + len(workflow.OutputTruncatedMarker)
	}
	executor, _, repo := newExecutorFixture(t, "10s", limit, nil)
	serverRoot := t.TempDir()
	if err := os.Chmod(serverRoot, 0700); err != nil {
		t.Fatal(err)
	}
	ws, err := restworkspace.New(restworkspace.Config{RepositoryRoot: repo, ResultsRoot: filepath.Join(serverRoot, "results")})
	if err != nil {
		t.Fatal(err)
	}
	executor.workspaces["trusted"] = ws
	s, err := restjobs.NewManager(restjobs.Config{QueueCapacity: 2, MaxConcurrentJobs: 1})
	if err != nil {
		t.Fatal(err)
	}
	ticket, _, err := s.AdmitThreadAs("work", "alice", restjobs.Request{Repository: "trusted", Task: "paint", InitialCriteria: []string{"Dry", "Blue"}})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	executor.agent = func(config workflow.Config, env []string, output io.Writer) workflow.Agent {
		config.Command = "sh"
		config.Args = []string{"-c", `printf '%s\n' "$1" | awk '/^open / { id[++n]=$2 } /^FACTORY-CRITERIA-/ { print "visible document"; print id[1] ": done"; print id[2] ": not done: needs paint"; printf "%c[32m%s%c[0m\n", 27, $0, 27; report=1 } END { if (n==2 && !report) print "saw both lines" }'`, "sh", "{task}", "{system_prompt}"}
		switch mode {
		case "colour":
		case "own commit":
			config.Args[1] = "test -f own || { echo x > own; git add own; git -c user.name=a -c user.email=a@example.test commit -qm own; }\n" + config.Args[1]
		case "own files":
			config.Args[1] = "echo x > own\n" + config.Args[1]
		default:
			config.Args[1] = `if [ "$3" = document ]; then
  echo 'document error' >&2
  printf "%0$5d\n" 1 >&2
  printf '%010000d end of diagnostics\n' 1
  printf '%s\n' "$1" | awk '/^FACTORY-CRITERIA-/ { print id ": done"; print } /^open / { id=$2 }'
  exit "$4"
fi`
			code := "0"
			if fail {
				code = "1"
			}
			errorBytes := "1"
			if full {
				errorBytes = "1000"
			}
			if mode == "unmarked document" {
				config.Args[1] = strings.Replace(config.Args[1], `": done"; print }`, `": done" }`, 1)
			}
			config.Args = append(config.Args, "{stage}", code, errorBytes)
		}
		return workflow.Runner{Config: config, Env: env, OutputWriter: output, DisableTranscript: true}
	}
	executor.recordVerificationEvidence = s.RecordVerificationEvidenceForAttempt
	var evidence restjobs.VerificationEvidence
	if mode == "own files" {
		executor.changedFiles = func(_ context.Context, worktree string) ([]restjobs.ChangedFile, bool) {
			if _, err := os.Stat(filepath.Join(worktree, "own")); err != nil {
				return nil, false
			}
			return []restjobs.ChangedFile{{Path: "own", Added: 1}}, false
		}
		executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, value restjobs.VerificationEvidence) error {
			evidence = value
			return nil
		}
	}
	if mode == "colour" || mode == "own commit" {
		executor.provider = testJobPublisher(func(context.Context, restprovider.PublishRequest) (restprovider.Outcome, error) {
			t.Fatal("published an answer without changes")
			return restprovider.Outcome{}, nil
		})
	}
	var ended workflow.WorkflowEvent
	executor.observer = workflow.WorkflowObserverFunc(func(event workflow.WorkflowEvent) error {
		if event.Stage == "document" && (event.Type == "stage.completed" || event.Type == "stage.failed") {
			ended = event
		}
		return nil
	})
	a := claim.ProcessAttempt()
	res := executor.Execute(t.Context(), claim.Job, a)
	switch mode {
	case "own commit":
		if res.Err == nil {
			t.Fatal("work that the agent committed itself passed as an answer without changes")
		}
		return
	case "own files":
		if res.Err != nil || evidence.Reply == "" || len(evidence.Changes) != 1 {
			t.Fatal("the changed file is not named beside the reply", res.Err, evidence)
		}
		return
	}
	if mode == "colour" && (res.ProviderOutcomeRequired || executor.Complete(t.Context(), claim.Job, a, res) != nil) {
		t.Fatal("could not complete the answer without publication")
	}
	log, err := os.ReadFile(filepath.Join(serverRoot, "results", a.JobID, "attempts", "1", "output", "workflow.log"))
	if (res.Err != nil) != fail {
		t.Fatal(res.Err)
	}
	if mode != "colour" {
		if err != nil || !strings.Contains(string(log), "document error") || !full && !strings.Contains(string(log), "end of diagnostics") || strings.Contains(string(log), "FACTORY-CRITERIA") || strings.Contains(string(log), ": done") {
			t.Fatalf("read %v, %d diagnostic bytes, ends with %q", err, len(log), log[max(0, len(log)-100):])
		}
		cut := full || mode == "cut document"
		if strings.HasSuffix(string(log), workflow.OutputTruncatedMarker) != cut || len(log) > limit {
			t.Fatalf("wrong end of the log, %d bytes: %q", len(log), log[max(0, len(log)-100):])
		}
		if mode == "cut document" && !strings.HasSuffix(string(log), "end of diagnostics"+workflow.OutputTruncatedMarker) {
			t.Fatalf("part of an answer stayed: %q", log[max(0, len(log)-100):])
		}
		states, err := filepath.Glob(filepath.Join(serverRoot, "results", a.JobID, "attempts", "1", "state", "runs", "*", "state.json"))
		if err != nil || len(states) != 1 {
			t.Fatal(states, err)
		}
		data, err := os.ReadFile(states[0])
		var state struct {
			OutputTruncated bool `json:"output_truncated"`
		}
		if err != nil || json.Unmarshal(data, &state) != nil || state.OutputTruncated != cut || ended.Truncated != cut {
			t.Fatalf("truncated: state %v, end of the stage %v, want %v, %v", state.OutputTruncated, ended.Truncated, cut, err)
		}
	}
	status := restjobs.StatusSucceeded
	if fail {
		status = restjobs.StatusFailed
	}
	if err := s.FinishAttempt(a, status); err != nil {
		t.Fatal(err)
	}
	if mode != "colour" {
		lines, err := s.ThreadCriteria(t.Context(), ticket.Thread.ID)
		if err != nil || lines[0].Checked || lines[1].Checked {
			t.Fatal("a long or failed answer checked a line", lines, err)
		}
		return
	}
	if err != nil || strings.ContainsRune(string(log), 27) || !strings.Contains(string(log), "visible document") || strings.Contains(string(log), "FACTORY-CRITERIA") || strings.Contains(string(log), "needs paint") || strings.Count(string(log), "saw both lines") != 3 {
		t.Errorf("workflow log: %s %v", log, err)
	}
	lines, err := s.ThreadCriteria(t.Context(), ticket.Thread.ID)
	if err != nil || !lines[0].Checked || lines[1].Checked {
		t.Fatal(lines, err)
	}
	job, err := s.Get(claim.Job.ID)
	if err != nil || job.Verification.Reply != "visible document\n\nNot done: Blue — needs paint" {
		t.Fatal(job.Verification, err)
	}
}

func executorJob(task string) restjobs.Snapshot {
	return restjobs.Snapshot{ID: executorJobID, Request: restjobs.Request{Repository: "trusted", Task: task}}
}

func executorAttempt() restjobs.AttemptHandle {
	return restjobs.AttemptHandle{JobID: executorJobID, Generation: 1, OwnerToken: strings.Repeat("a", 64)}
}

func executeFactoryForTest(executor *FactoryExecutor, ctx context.Context, job restjobs.Snapshot, attempt restjobs.AttemptHandle) error {
	result := executor.Execute(ctx, job, attempt)
	if result.Err != nil {
		return result.Err
	}
	return executor.Complete(ctx, job, attempt, result)
}

func TestFactoryExecutorRejectsProviderExecutionWithoutAttemptBeforeSideEffects(t *testing.T) {
	agent := &executorTestAgent{}
	executor, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	var providerCalls int
	executor.provider = testJobPublisher(func(context.Context, restprovider.PublishRequest) (restprovider.Outcome, error) {
		providerCalls++
		return restprovider.Outcome{}, nil
	})

	if err := executeFactoryForTest(executor, context.Background(), executorJob("must not start"), restjobs.AttemptHandle{}); !errors.Is(err, errExecutionFailed) {
		t.Fatalf("Execute() error = %v, want execution failure", err)
	}
	if len(agent.calls) != 0 || workspace.createdID != "" || providerCalls != 0 {
		t.Fatalf("provider execution without attempt caused side effects: stages=%v workspace=%q provider calls=%d", agent.calls, workspace.createdID, providerCalls)
	}
}

func TestFactoryExecutorRejectsAttemptScopedExecutionWithoutAttemptBeforeSideEffects(t *testing.T) {
	for _, entry := range []struct {
		name string
		run  func(*FactoryExecutor) error
	}{
		{name: "Execute", run: func(executor *FactoryExecutor) error {
			return executeFactoryForTest(executor, context.Background(), executorJob("must not start"), restjobs.AttemptHandle{})
		}},
	} {
		t.Run(entry.name, func(t *testing.T) {
			agent := &executorTestAgent{}
			executor, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
			var callbacks int
			executor.recordVerificationEvidence = func(restjobs.AttemptHandle, restjobs.VerificationEvidence) error {
				callbacks++
				return nil
			}
			if err := entry.run(executor); !errors.Is(err, errExecutionFailed) {
				t.Fatalf("attempt-scoped entry error = %v, want execution failure", err)
			}
			if len(agent.calls) != 0 || workspace.createdID != "" || callbacks != 0 {
				t.Fatalf("legacy entry caused workflow side effects: stages=%v workspace=%q persistence callbacks=%d", agent.calls, workspace.createdID, callbacks)
			}
		})
	}
}

func TestNewLocalJobManagerUsesServerRegistryLimits(t *testing.T) {
	config := restserver.DefaultConfig()
	config.Repositories = map[string]string{"trusted": t.TempDir()}
	config.Harness = restserver.HarnessConfig{Executable: "agent", Args: []string{"{task}", "{system_prompt}"}}
	config.APIKeyFile = filepath.Join(t.TempDir(), "api-key")
	config.Limits.Workers = 1
	config.Limits.QueueCapacity = 2
	config.Limits.MaxRecords = 2
	config.Limits.MaxEventsPerJob = 3
	config.Limits.TaskBytes = 5
	manager, err := NewLocalJobManager(config)
	if err != nil {
		t.Fatalf("NewLocalJobManager() error = %v", err)
	}
	first, _, err := manager.Admit("first", restjobs.Request{Repository: "trusted", Task: "12345"})
	if err != nil {
		t.Fatalf("admit max-sized task: %v", err)
	}
	if _, _, err := manager.Admit("too-long", restjobs.Request{Repository: "trusted", Task: "123456"}); !errors.Is(err, restjobs.ErrInvalidInput) {
		t.Fatalf("admit over-limit task error = %v, want ErrInvalidInput", err)
	}
	if err := manager.AddEvent(first.ID, "safe", ""); err != nil {
		t.Fatalf("AddEvent(): %v", err)
	}
	if _, err := manager.ClaimNext(); err != nil {
		t.Fatalf("claim first record: %v", err)
	}
	if err := manager.Finish(first.ID, restjobs.StatusSucceeded); err != nil {
		t.Fatalf("finish first record: %v", err)
	}
	if _, _, err := manager.Admit("second", restjobs.Request{Repository: "trusted", Task: "other"}); err != nil {
		t.Fatalf("admit second registry record: %v", err)
	}
	if _, _, err := manager.Admit("third", restjobs.Request{Repository: "trusted", Task: "third"}); err != nil {
		t.Fatalf("admit at record cap should evict oldest terminal record: %v", err)
	}
	if _, err := manager.Get(first.ID); !errors.Is(err, restjobs.ErrNotFound) {
		t.Fatalf("oldest terminal record was not evicted: %v", err)
	}
}

func TestNewLocalServerJobManagerOwnsConfiguredSQLiteStore(t *testing.T) {
	databaseDir, err := os.MkdirTemp(t.TempDir(), "sqlite-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(databaseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	config := restserver.DefaultConfig()
	config.Repositories = map[string]string{"trusted": t.TempDir()}
	config.Harness = restserver.HarnessConfig{Executable: "agent", Args: []string{"{task}", "{system_prompt}"}}
	config.APIKeyFile = filepath.Join(t.TempDir(), "api-key")
	config.Persistence = restserver.PersistenceConfig{
		Backend: restserver.PersistenceBackendSQLite,
		Path:    filepath.Join(databaseDir, "jobs.db"),
	}

	closeStore := func(store restjobs.Store) error {
		closer, ok := store.(interface{ CloseStore() error })
		if !ok {
			return errors.New("server SQLite store does not expose CloseStore")
		}
		return closer.CloseStore()
	}
	var first restjobs.Store
	defer func() {
		if first != nil {
			if err := closeStore(first); err != nil {
				t.Errorf("close first server job manager: %v", err)
			}
		}
	}()
	first, err = NewLocalServerJobManager(config)
	if err != nil {
		t.Fatalf("open first server job manager: %v", err)
	}

	second, err := NewLocalServerJobManager(config)
	if err == nil {
		if second != nil {
			if closeErr := closeStore(second); closeErr != nil {
				t.Errorf("close unexpectedly opened second server job manager: %v", closeErr)
			}
		}
		t.Fatal("open second server job manager while first owns SQLite path; want ownership failure")
	}
	if !strings.Contains(err.Error(), "already owned") {
		t.Fatalf("second server job manager error = %v, want SQLite ownership failure", err)
	}

	if err := closeStore(first); err != nil {
		t.Fatalf("close first server job manager: %v", err)
	}
	first = nil

	third, err := NewLocalServerJobManager(config)
	if err != nil {
		t.Fatalf("open third server job manager after first closes: %v", err)
	}
	defer func() {
		if err := closeStore(third); err != nil {
			t.Errorf("close third server job manager: %v", err)
		}
	}()
	admitted, _, err := third.Admit("server-owned-store", restjobs.Request{Repository: "trusted", Task: "verify server ownership wiring"})
	if err != nil {
		t.Fatalf("admit through third server job manager: %v", err)
	}
	got, err := third.Get(admitted.ID)
	if err != nil {
		t.Fatalf("read admitted job through third server job manager: %v", err)
	}
	if got.ID != admitted.ID || got.Request.Task != admitted.Request.Task || got.Status != restjobs.StatusQueued {
		t.Fatalf("read job = %+v, want admitted queued job %+v", got, admitted)
	}
}

func TestNewLocalJobManagerReturnsConfiguredDurableStoreOpenFailures(t *testing.T) {
	for _, persistence := range []restserver.PersistenceConfig{
		{Backend: restserver.PersistenceBackendSQLite, Path: "relative.db"},
		{Backend: restserver.PersistenceBackendPostgres, DSN: "postgres://factory:credential-secret@127.0.0.1:1/factory?connect_timeout=1"},
	} {
		t.Run(persistence.Backend, func(t *testing.T) {
			config := restserver.DefaultConfig()
			config.Repositories = map[string]string{"trusted": t.TempDir()}
			config.Harness = restserver.HarnessConfig{Executable: "agent", Args: []string{"{task}", "{system_prompt}"}}
			config.APIKeyFile = filepath.Join(t.TempDir(), "api-key")
			config.Persistence = persistence
			if _, err := NewLocalJobManager(config); err == nil {
				t.Fatal("configured durable-store failure silently fell back to memory")
			} else if strings.Contains(err.Error(), "credential-secret") {
				t.Fatalf("store open error leaked DSN credentials: %v", err)
			}
		})
	}
}

func TestNewFactoryExecutorRequiresWorkspaceForMatchingTrustedRepository(t *testing.T) {
	validManager := &testWorkspaceManager{root: t.TempDir()}
	server := restserver.DefaultConfig()
	server.Repositories = map[string]string{"trusted": validManager.root}
	server.Harness = restserver.HarnessConfig{Executable: "agent", Args: []string{"{task}", "{system_prompt}"}}
	server.APIKeyFile = filepath.Join(t.TempDir(), "api-key")
	workflowConfig := workflow.Config{Command: "agent", Args: []string{"{task}", "{system_prompt}"}}
	if _, err := NewFactoryExecutor(FactoryExecutorConfig{Server: server, Workflow: workflowConfig}); err == nil {
		t.Fatal("NewFactoryExecutor() accepted a missing workspace manager")
	}
}

func TestFactoryExecutorRejectsUncapturableSourceBeforeWorkspaceOrWorkflow(t *testing.T) {
	agent := &executorTestAgent{}
	executor, manager, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	manager.captureErr = errors.New("unsupported source")
	if err := executeFactoryForTest(executor, context.Background(), executorJob("do not run"), restjobs.AttemptHandle{}); !errors.Is(err, errExecutionFailed) {
		t.Fatalf("Execute() error = %v, want sanitized execution failure", err)
	}
	if manager.createdID != "" || len(agent.calls) != 0 {
		t.Fatalf("unsupported source caused side effects: workspace=%q stages=%v", manager.createdID, agent.calls)
	}
}

func TestFactoryExecutorRejectsResultDirectoryOwnedByAnotherJob(t *testing.T) {
	agent := &executorTestAgent{}
	executor, manager, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	manager.verifyErr = errors.New("result directory belongs to another job")
	manager.createFn = func(_ context.Context) (restworkspace.Workspace, error) {
		workspace := manager.workspace
		workspace.JobID = executorJobID
		workspace.SourceRevision = manager.revision
		otherJobDir := filepath.Join(filepath.Dir(manager.root), "fedcba98-7654-4321-8abc-0123456789ab")
		workspace.WorktreePath = filepath.Join(otherJobDir, "worktree")
		workspace.StatePath = filepath.Join(otherJobDir, "state")
		workspace.OutputPath = filepath.Join(otherJobDir, "output")
		if err := os.MkdirAll(workspace.OutputPath, 0o700); err != nil {
			return restworkspace.Workspace{}, err
		}
		return workspace, nil
	}

	result := executor.Execute(context.Background(), executorJob("must not run"), restjobs.AttemptHandle{})
	if result.Err != errExecutionFailed {
		t.Fatalf("Execute() error = %v, want errExecutionFailed", result.Err)
	}
	if manager.verifyCalls != 1 || manager.verifiedPath != filepath.Join(filepath.Dir(manager.root), "fedcba98-7654-4321-8abc-0123456789ab") {
		t.Fatalf("VerifyResultDirectory calls=%d path=%q, want one check of the foreign job's result directory", manager.verifyCalls, manager.verifiedPath)
	}
	if len(agent.calls) != 0 {
		t.Fatalf("workflow ran for an unowned result directory: stages=%v", agent.calls)
	}
	if manager.markedID != "" {
		t.Fatalf("MarkSucceeded() called for rejected workspace: %q", manager.markedID)
	}
}

func TestFactoryExecutorRejectsInvalidWorkspaceBeforeVerifyingOrRunningWorkflow(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*restworkspace.Workspace)
	}{
		{
			name: "mismatched job ID",
			change: func(workspace *restworkspace.Workspace) {
				workspace.JobID = "fedcba98-7654-4321-8abc-0123456789ab"
			},
		},
		{
			name: "noncanonical absolute layout",
			change: func(workspace *restworkspace.Workspace) {
				workspace.WorktreePath = filepath.Join(filepath.Dir(workspace.WorktreePath), "unexpected-worktree")
			},
		},
		{
			name: "non-absolute paths",
			change: func(workspace *restworkspace.Workspace) {
				workspace.WorktreePath = filepath.Join("relative", "worktree")
				workspace.StatePath = filepath.Join("relative", "state")
				workspace.OutputPath = filepath.Join("relative", "output")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			agent := &executorTestAgent{}
			executor, manager, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
			manager.createFn = func(_ context.Context) (restworkspace.Workspace, error) {
				created := manager.workspace
				created.SourceRevision = manager.revision
				test.change(&created)
				return created, nil
			}

			result := executor.Execute(context.Background(), executorJob("must not run"), restjobs.AttemptHandle{})
			if result.Err != errExecutionFailed {
				t.Fatalf("Execute() error = %v, want errExecutionFailed", result.Err)
			}
			if manager.verifyCalls != 0 || manager.verifiedPath != "" {
				t.Fatalf("VerifyResultDirectory called before workspace rejection: calls=%d path=%q", manager.verifyCalls, manager.verifiedPath)
			}
			if len(agent.calls) != 0 {
				t.Fatalf("workflow ran for invalid workspace: stages=%v", agent.calls)
			}
			if manager.markedID != "" {
				t.Fatalf("MarkSucceeded() called for rejected workspace: %q", manager.markedID)
			}
		})
	}
}

func TestFactoryExecutorIncludesTicketComments(t *testing.T) {
	agent := &executorTestAgent{}
	executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	job := executorJob("implement feature")
	job.Comments = &restjobs.TicketComments{Notes: []restjobs.PromptComment{{Author: "bob", Role: "owner", Body: "keep both"}}}
	if err := executeFactoryForTest(executor, context.Background(), job, executorAttempt()); err != nil {
		t.Fatal(err)
	}
	if len(agent.tasks) == 0 || !strings.Contains(agent.tasks[0], job.Comments.Prompt(job.Request.Task)) {
		t.Fatalf("missing context: %q", agent.tasks)
	}
}

func TestFactoryExecutorRunsStagesAndChecksBeforeMarkingSuccessWithoutPublishing(t *testing.T) {
	agent := &executorTestAgent{}
	check := filepath.Join(t.TempDir(), "check.sh")
	if err := os.WriteFile(check, []byte("#!/bin/sh\nprintf 'check output'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	agent.outputBytes = 5 << 20
	executor, workspace, repo := newExecutorFixture(t, "10s", restJobOutputLimit, agent, []string{check})
	var evidence restjobs.VerificationEvidence
	executor.recordVerificationEvidence = func(attempt restjobs.AttemptHandle, recorded restjobs.VerificationEvidence) error {
		if attempt != executorAttempt() {
			t.Fatalf("evidence attempt = %+v", attempt)
		}
		evidence = recorded
		return nil
	}
	before, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := executeFactoryForTest(executor, context.Background(), executorJob("implement feature"), executorAttempt()); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got, want := strings.Join(agent.calls, ","), "requirements,implement,review,document"; got != want {
		t.Fatalf("stage order = %q, want %q", got, want)
	}
	if workspace.createdID != executorJobID || workspace.markedID != "" {
		t.Fatalf("attempt workspace IDs = create %q, cleanup marker %q; want created without marker", workspace.createdID, workspace.markedID)
	}
	if len(evidence.Checks) != 1 || evidence.Checks[0].DurationMS < 1 {
		t.Fatalf("recorded checks = %+v, want one with a time", evidence.Checks)
	}
	evidence.Checks[0].DurationMS = 0
	if evidence.Checks[0] != (restjobs.VerificationCheck{Name: "check-01", Outcome: restjobs.VerificationPassed, Output: "check output"}) || len(evidence.Limitations) != 1 || evidence.Limitations[0] != restjobs.LimitationAgentNotVerdict {
		t.Fatalf("recorded verification evidence = %+v", evidence)
	}
	capture, err := os.ReadFile(filepath.Join(workspace.workspace.OutputPath, "workflow.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(capture) > restJobOutputLimit || !strings.Contains(string(capture), "output truncated") {
		t.Fatalf("job-wide capture length=%d, content=%q", len(capture), capture)
	}
	after, err := exec.Command("git", "-C", repo, "rev-parse", "HEAD").Output()
	if err != nil || string(after) != string(before) {
		t.Fatalf("executor published or changed checkout HEAD: before=%q after=%q err=%v", before, after, err)
	}
}

func TestFactoryExecutorRecordsNoConfiguredCheckLimitation(t *testing.T) {
	agent := &executorTestAgent{}
	executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	var evidence restjobs.VerificationEvidence
	var records int
	executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, recorded restjobs.VerificationEvidence) error {
		records++
		evidence = recorded
		return nil
	}
	claim := restjobs.AttemptClaim{Attempt: executorAttempt(), Harness: restjobs.HarnessSelection{Provider: "openai"}}
	if err := executeFactoryForTest(executor, context.Background(), executorJob("do work"), claim.ProcessAttempt()); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if records != 1 || evidence.Run == nil || evidence.Run.Isolation != restjobs.IsolationProcess || evidence.Run.Service != "openai" {
		t.Fatalf("recorded %d times, run = %+v", records, evidence.Run)
	}
	if len(evidence.Checks) != 0 || len(evidence.Limitations) != 2 || evidence.Limitations[0] != restjobs.LimitationAgentNotVerdict || evidence.Limitations[1] != restjobs.LimitationNoChecksConfigured {
		t.Fatalf("no-check verification evidence = %+v", evidence)
	}
}

func TestFactoryExecutorRecordsStageProgressInWorkflowOrder(t *testing.T) {
	t.Run("all stages succeed", func(t *testing.T) {
		agent := &executorTestAgent{}
		executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
		var progress []restjobs.ProgressSummary
		executor.progress = func(_ restjobs.AttemptHandle, summary restjobs.ProgressSummary) error {
			progress = append(progress, summary)
			return nil
		}

		if err := executeFactoryForTest(executor, context.Background(), executorJob("do work"), executorAttempt()); err != nil {
			t.Fatalf("Execute() error = %v", err)
		}
		want := []restjobs.ProgressSummary{
			{Stage: "requirements", State: "started"}, {Stage: "requirements", State: "completed"},
			{Stage: "implement", State: "started"}, {Stage: "implement", State: "completed"},
			{Stage: "review", State: "started"}, {Stage: "review", State: "completed"},
			{Stage: "document", State: "started"}, {Stage: "document", State: "completed"},
		}
		if fmt.Sprint(progress) != fmt.Sprint(want) {
			t.Fatalf("stage progress = %+v, want %+v", progress, want)
		}
		if got := strings.Join(agent.calls, ","); got != "requirements,implement,review,document" {
			t.Fatalf("executed stages = %q", got)
		}
	})

	t.Run("agent failure ends progress at failed stage", func(t *testing.T) {
		agent := &executorTestAgent{failAt: "review"}
		executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
		var progress []restjobs.ProgressSummary
		executor.progress = func(_ restjobs.AttemptHandle, summary restjobs.ProgressSummary) error {
			progress = append(progress, summary)
			return nil
		}

		err := executeFactoryForTest(executor, context.Background(), executorJob("do work"), executorAttempt())
		if !errors.Is(err, errExecutionFailed) || strings.Contains(err.Error(), "private agent failure detail") {
			t.Fatalf("Execute() error = %v, want sanitized failure", err)
		}
		want := []restjobs.ProgressSummary{
			{Stage: "requirements", State: "started"}, {Stage: "requirements", State: "completed"},
			{Stage: "implement", State: "started"}, {Stage: "implement", State: "completed"},
			{Stage: "review", State: "started"}, {Stage: "review", State: "failed"},
		}
		if fmt.Sprint(progress) != fmt.Sprint(want) {
			t.Fatalf("stage progress = %+v, want %+v", progress, want)
		}
		if got := strings.Join(agent.calls, ","); got != "requirements,implement,review" {
			t.Fatalf("stages continued after failure: %q", got)
		}
	})

	t.Run("recorder failure stops execution and stays private", func(t *testing.T) {
		agent := &executorTestAgent{}
		executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
		const privateRecorderError = "private progress recorder failure"
		var progress []restjobs.ProgressSummary
		executor.progress = func(_ restjobs.AttemptHandle, summary restjobs.ProgressSummary) error {
			progress = append(progress, summary)
			if summary.Stage == "requirements" && summary.State == "completed" {
				return errors.New(privateRecorderError)
			}
			return nil
		}

		err := executeFactoryForTest(executor, context.Background(), executorJob("do work"), executorAttempt())
		if !errors.Is(err, errExecutionFailed) || strings.Contains(err.Error(), privateRecorderError) {
			t.Fatalf("Execute() error = %v, want sanitized failure", err)
		}
		// Workflow treats an observer error on stage.completed as the stage error;
		// it does not emit a second stage.failed event for that same stage.
		want := []restjobs.ProgressSummary{
			{Stage: "requirements", State: "started"}, {Stage: "requirements", State: "completed"},
		}
		if fmt.Sprint(progress) != fmt.Sprint(want) {
			t.Fatalf("stage progress = %+v, want %+v", progress, want)
		}
		if got := strings.Join(agent.calls, ","); got != "requirements" {
			t.Fatalf("stages continued after recorder failure: %q", got)
		}
	})
}

func TestFactoryExecutorRetainsWorkspaceUnmarkedOnStageOrCheckFailure(t *testing.T) {
	for _, test := range []struct {
		name  string
		stage string
		check bool
	}{
		{name: "agent stage", stage: "review"},
		{name: "verification check", check: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			agent := &executorTestAgent{failAt: test.stage}
			checks := [][]string(nil)
			if test.check {
				check := filepath.Join(t.TempDir(), "fail-check.sh")
				if err := os.WriteFile(check, []byte("#!/bin/sh\necho secret-on-stdout\necho token-on-stderr >&2\nexit 9\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				checks = [][]string{{check}}
			}
			executor, manager, _ := newExecutorFixture(t, "2s", 256, agent, checks...)
			executor.redactCheckOutput = func(text string) string { return strings.ReplaceAll(text, "secret", "[redacted]") }
			var evidence restjobs.VerificationEvidence
			executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, recorded restjobs.VerificationEvidence) error {
				evidence = recorded
				return nil
			}
			err := executeFactoryForTest(executor, context.Background(), executorJob("do work"), executorAttempt())
			if !errors.Is(err, errExecutionFailed) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "private") {
				t.Fatalf("Execute() error = %v, want sanitized failure", err)
			}
			if test.check {
				if len(evidence.Checks) != 1 || evidence.Checks[0].DurationMS < 1 {
					t.Fatalf("failed check evidence = %+v, want one check with a time", evidence)
				}
				evidence.Checks[0].DurationMS = 0
				if evidence.Checks[0] != (restjobs.VerificationCheck{Name: "check-01", Outcome: restjobs.VerificationFailed, Output: "[redacted]-on-stdout\ntoken-on-stderr"}) {
					t.Fatalf("failed check evidence = %+v", evidence)
				}
			}
			if manager.markedID != "" {
				t.Fatalf("failed workspace marked successful: %q", manager.markedID)
			}
			if _, err := os.Stat(manager.workspace.WorktreePath); err != nil {
				t.Fatalf("failed workspace was not retained: %v", err)
			}
		})
	}
}

func TestFactoryExecutorBoundsCombinedStageAndCheckFilesAndRecordsTruncation(t *testing.T) {
	checkRoot := t.TempDir()
	checkMarker := filepath.Join(checkRoot, "check-finished")
	check := filepath.Join(checkRoot, "large-check.sh")
	if err := os.WriteFile(check, []byte("#!/bin/sh\ndd if=/dev/zero bs=1048576 count=5 2>/dev/null | tr '\\000' c\ntouch '"+checkMarker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	agent := &executorTestAgent{outputBytes: 5 << 20}
	executor, manager, _ := newExecutorFixture(t, "20s", restJobOutputLimit, agent, []string{check})
	var evidence restjobs.VerificationEvidence
	executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, recorded restjobs.VerificationEvidence) error {
		evidence = recorded
		return nil
	}
	var observed []workflow.WorkflowEvent
	executor.observer = workflow.WorkflowObserverFunc(func(event workflow.WorkflowEvent) error {
		observed = append(observed, event)
		return nil
	})
	if err := executeFactoryForTest(executor, context.Background(), executorJob("sensitive user task"), executorAttempt()); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got := strings.Join(agent.calls, ","); got != "requirements,implement,review,document" {
		t.Fatalf("stages stopped after reaching the output cap: %q", got)
	}
	if _, err := os.Stat(checkMarker); err != nil {
		t.Fatalf("check did not finish draining after output cap: %v", err)
	}
	if len(evidence.Checks) != 1 || evidence.Checks[0].Outcome != restjobs.VerificationPassed {
		t.Fatalf("check completion evidence = %+v", evidence)
	}
	var retained int64
	for _, root := range []string{manager.workspace.StatePath, manager.workspace.OutputPath} {
		err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if !info.IsDir() {
				retained += info.Size()
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if retained > restJobOutputLimit+(256<<10) {
		t.Fatalf("output/state retained %d bytes; cap plus metadata allowance is %d", retained, restJobOutputLimit+(256<<10))
	}
	outputInfo, err := os.Stat(filepath.Join(manager.workspace.OutputPath, "workflow.log"))
	if err != nil || outputInfo.Size() != restJobOutputLimit {
		t.Fatalf("combined output file size=%v err=%v, want exact configured cap %d", outputInfo, err, restJobOutputLimit)
	}
	statePaths, err := filepath.Glob(filepath.Join(manager.workspace.StatePath, "runs", "*", "state.json"))
	if err != nil || len(statePaths) != 1 {
		t.Fatalf("state paths=%q err=%v", statePaths, err)
	}
	stateData, err := os.ReadFile(statePaths[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stateData), "[omitted]") || strings.Contains(string(stateData), strings.Repeat("r", 128)) || strings.Contains(string(stateData), strings.Repeat("c", 128)) {
		t.Fatal("workflow state duplicated task or stage output")
	}
	var state struct {
		OutputTruncated bool `json:"output_truncated"`
	}
	if err := json.Unmarshal(stateData, &state); err != nil || !state.OutputTruncated {
		t.Fatalf("state truncation metadata=%+v err=%v", state, err)
	}
	eventsData, err := os.ReadFile(filepath.Join(filepath.Dir(statePaths[0]), "workflow-events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(eventsData), `"type":"output.truncated"`) || !strings.Contains(string(eventsData), `"truncated":true`) || strings.Contains(string(eventsData), strings.Repeat("r", 128)) || strings.Contains(string(eventsData), strings.Repeat("c", 128)) {
		t.Fatalf("workflow events lack safe truncation metadata or include output: %s", eventsData)
	}
	foundAPIEvent := false
	for _, event := range observed {
		if event.Type == "output.truncated" && event.Truncated && event.Message == "combined workflow output cap reached" {
			foundAPIEvent = true
		}
		if strings.Contains(event.Message, "sensitive user task") || strings.Contains(event.Message, strings.Repeat("r", 128)) || strings.Contains(event.Message, strings.Repeat("c", 128)) {
			t.Fatalf("observer event exposed task/output data: %+v", event)
		}
	}
	if !foundAPIEvent {
		t.Fatalf("WorkflowObserver did not receive safe truncation event: %+v", observed)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(statePaths[0]), "task.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("task transcript was retained: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(statePaths[0]), "01-requirements.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stage transcript was retained: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(statePaths[0]), "pipeline-check-01.log")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("check transcript was retained: %v", err)
	}
}

func TestFactoryExecutorUsesConfiguredSharedOutputLimitAndDrainsStagesAndChecks(t *testing.T) {
	checkRoot := t.TempDir()
	checkOne := filepath.Join(checkRoot, "check-one.sh")
	checkTwo := filepath.Join(checkRoot, "check-two.sh")
	checkTwoMarker := filepath.Join(checkRoot, "check-two-finished")
	if err := os.WriteFile(checkOne, []byte("#!/bin/sh\nprintf 'check-one-output\\n'\ndd if=/dev/zero bs=4096 count=1 2>/dev/null\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkTwo, []byte("#!/bin/sh\nprintf 'check-two-output\\n'\ntouch '"+checkTwoMarker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	agent := &executorTestAgent{outputBytes: 2}
	const configuredLimit = 64
	executor, manager, _ := newExecutorFixture(t, "5s", configuredLimit, agent, []string{checkOne}, []string{checkTwo})
	if err := executeFactoryForTest(executor, context.Background(), executorJob("capture shared output"), restjobs.AttemptHandle{}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got := strings.Join(agent.calls, ","); got != "requirements,implement,review,document" {
		t.Fatalf("stages = %q", got)
	}
	if _, err := os.Stat(checkTwoMarker); err != nil {
		t.Fatalf("later check was not drained to completion: %v", err)
	}
	capture, err := os.ReadFile(filepath.Join(manager.workspace.OutputPath, "workflow.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(capture) != configuredLimit || !strings.Contains(string(capture), "rr") || !strings.Contains(string(capture), "check-one-output") || !strings.Contains(string(capture), "output truncated") {
		t.Fatalf("shared output length=%d content=%q, want configured cap and check output", len(capture), capture)
	}
}

func TestFactoryExecutorKeepsTheOutputOfAStoppedCheck(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	executor, _, _ := newExecutorFixture(t, "30s", restJobOutputLimit, &executorTestAgent{}, []string{"sh", "-c", `echo one passed; : > "$1"; exec sleep 30`, "sh", started})
	var evidence restjobs.VerificationEvidence
	executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, recorded restjobs.VerificationEvidence) error {
		evidence = recorded
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan ExecutionResult, 1)
	go func() { done <- executor.Execute(ctx, executorJob("do work"), executorAttempt()) }()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the check did not start")
		}
	}
	cancel()
	select {
	case result := <-done:
		if !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("Execute() error = %v, want it stopped", result.Err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the check did not stop")
	}
	if len(evidence.Checks) != 1 || evidence.Checks[0].DurationMS < 1 {
		t.Fatalf("stopped check evidence = %+v, want one check with a time", evidence)
	}
	evidence.Checks[0].DurationMS = 0
	if want := (restjobs.VerificationCheck{Name: "check-01", Outcome: restjobs.VerificationCanceled, Output: "one passed"}); evidence.Checks[0] != want {
		t.Fatalf("stopped check = %+v, want %+v", evidence.Checks[0], want)
	}
}

func TestFactoryExecutorPreservesOnlyConfirmedWorkflowCancellation(t *testing.T) {
	t.Run("canceled execution preserves both sentinels", func(t *testing.T) {
		agent := &executorTestAgent{}
		executor, _, _ := newExecutorFixture(t, "5s", restJobOutputLimit, agent)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := make(chan struct{})
		executor.agent = func(_ workflow.Config, _ []string, output io.Writer) workflow.Agent {
			return &cancelingExecutorTestAgent{executorTestAgent: agent, started: started}
		}
		resultDone := make(chan ExecutionResult, 1)
		go func() {
			resultDone <- executor.Execute(ctx, executorJob("cancel blocked execution"), executorAttempt())
		}()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("workflow did not reach blocked harness")
		}
		cancel()
		var result ExecutionResult
		select {
		case result = <-resultDone:
		case <-time.After(time.Second):
			t.Fatal("canceled workflow did not stop")
		}
		if !errors.Is(result.Err, errExecutionFailed) || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("canceled execution error = %v, want both sanitized failure and context cancellation", result.Err)
		}
	})

	t.Run("unrelated execution error stays generic", func(t *testing.T) {
		agent := &executorTestAgent{failAt: "requirements"}
		executor, _, _ := newExecutorFixture(t, "5s", restJobOutputLimit, agent)
		result := executor.Execute(context.Background(), executorJob("unrelated execution failure"), executorAttempt())
		if !errors.Is(result.Err, errExecutionFailed) || errors.Is(result.Err, context.Canceled) || strings.Contains(result.Err.Error(), "private agent failure") {
			t.Fatalf("unrelated execution error = %v, want only generic failure", result.Err)
		}
	})
}

type cancelingExecutorTestAgent struct {
	*executorTestAgent
	started chan struct{}
}

func (a *cancelingExecutorTestAgent) WithOutputWriter(io.Writer) workflow.Agent { return a }

func (a *cancelingExecutorTestAgent) RunWithContext(ctx context.Context, stage, prompt, task, workdir, logPath string) error {
	if stage == "requirements" {
		close(a.started)
		<-ctx.Done()
		return ctx.Err()
	}
	return a.executorTestAgent.RunWithContext(ctx, stage, prompt, task, workdir, logPath)
}

func TestFactoryExecutorUsesOneDeadlineForWorkspaceAndAllStages(t *testing.T) {
	const timeout = 100 * time.Millisecond
	checkTimeout := func(t *testing.T, executor *FactoryExecutor) {
		// Keep Git outside the fake clock. Validation consumes part of the same job budget.
		executor.validateRepositoryRoot = func(context.Context, string) error {
			time.Sleep(timeout / 2)
			return nil
		}
		synctest.Test(t, func(t *testing.T) {
			started := time.Now()
			err := executeFactoryForTest(executor, context.Background(), executorJob("wait"), restjobs.AttemptHandle{})
			if !errors.Is(err, errExecutionFailed) || time.Since(started) != timeout {
				t.Fatalf("Execute() error = %v after %s, want sanitized timeout after %s", err, time.Since(started), timeout)
			}
		})
	}
	t.Run("workspace creation", func(t *testing.T) {
		executor, manager, _ := newExecutorFixture(t, timeout.String(), 128, &executorTestAgent{})
		manager.createFn = func(ctx context.Context) (restworkspace.Workspace, error) {
			<-ctx.Done()
			return restworkspace.Workspace{}, ctx.Err()
		}
		checkTimeout(t, executor)
		if manager.createdID != executorJobID || manager.markedID != "" {
			t.Fatalf("workspace timeout created=%q marked=%q", manager.createdID, manager.markedID)
		}
	})
	t.Run("stage execution", func(t *testing.T) {
		agent := &executorTestAgent{block: true}
		executor, manager, _ := newExecutorFixture(t, timeout.String(), restJobOutputLimit, agent)
		checkTimeout(t, executor)
		if manager.markedID != "" || len(agent.calls) != 1 {
			t.Fatalf("timed-out workflow marked=%q stages=%v", manager.markedID, agent.calls)
		}
	})
}

func TestFactoryExecutorRepositoryValidationUsesJobContext(t *testing.T) {
	executor, manager, _ := newExecutorFixture(t, "5s", restJobOutputLimit, &executorTestAgent{})
	started := make(chan struct{})
	executor.validateRepositoryRoot = func(ctx context.Context, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- executeFactoryForTest(executor, ctx, executorJob("cancel root validation"), restjobs.AttemptHandle{})
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("repository validation did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, errExecutionFailed) || strings.Contains(err.Error(), "context") {
			t.Fatalf("Execute() error = %v, want sanitized failure", err)
		}
	case <-time.After(time.Second):
		t.Fatal("job cancellation did not stop repository validation")
	}
	if manager.createdID != "" {
		t.Fatalf("workspace created after canceled validation: %q", manager.createdID)
	}
}

func TestNewFactoryExecutorBoundsStartupRepositoryValidation(t *testing.T) {
	executor, _, _ := newExecutorFixture(t, "5s", restJobOutputLimit, &executorTestAgent{})
	started := make(chan struct{})
	config := FactoryExecutorConfig{
		Server: executor.server, Workflow: executor.workflow, Workspaces: executor.workspaces,
		ValidateRepositoryRoot: func(ctx context.Context, _ string) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		},
	}
	const validationTimeout = 20 * time.Millisecond
	start := time.Now()
	_, err := newFactoryExecutor(context.Background(), config, validationTimeout)
	if err == nil || strings.Contains(err.Error(), "context") || strings.Contains(err.Error(), executor.server.Repositories["trusted"]) {
		t.Fatalf("constructor error = %v, want sanitized timeout", err)
	}
	if elapsed := time.Since(start); elapsed < validationTimeout || elapsed > time.Second {
		t.Fatalf("startup validation elapsed %s, want bounded near %s", elapsed, validationTimeout)
	}
	select {
	case <-started:
	default:
		t.Fatal("startup repository validation did not start")
	}
}

func TestNewFactoryExecutorContextPropagatesShutdownCancellation(t *testing.T) {
	executor, _, _ := newExecutorFixture(t, "5s", restJobOutputLimit, &executorTestAgent{})
	started := make(chan struct{})
	config := FactoryExecutorConfig{
		Server: executor.server, Workflow: executor.workflow, Workspaces: executor.workspaces,
		ValidateRepositoryRoot: func(ctx context.Context, _ string) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := NewFactoryExecutorContext(ctx, config)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("startup repository validation did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil || strings.Contains(err.Error(), "context") || strings.Contains(err.Error(), executor.server.Repositories["trusted"]) {
			t.Fatalf("constructor error = %v, want sanitized cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown cancellation did not stop startup validation")
	}
}

func TestFactoryExecutorRejectsUntrustedAliasAndNonExactCheckoutBeforeWorkspace(t *testing.T) {
	agent := &executorTestAgent{}
	executor, manager, repo := newExecutorFixture(t, "1s", restJobOutputLimit, agent)
	for _, job := range []restjobs.Snapshot{
		{ID: executorJobID, Request: restjobs.Request{Repository: "unknown", Task: "do work"}},
		{ID: executorJobID, Request: restjobs.Request{Repository: "trusted", Task: "do work"}},
	} {
		if job.Request.Repository == "trusted" {
			executor.server.Repositories["trusted"] = filepath.Dir(repo)
		}
		if err := executeFactoryForTest(executor, context.Background(), job, restjobs.AttemptHandle{}); !errors.Is(err, errExecutionFailed) {
			t.Fatalf("Execute(%q) error = %v, want sanitized rejection", job.Request.Repository, err)
		}
		if manager.createdID != "" {
			t.Fatalf("workspace created for invalid repository selection: %q", manager.createdID)
		}
	}
}

func TestAllowlistedEnvironmentDropsAPIKeysAndSecretShapedNames(t *testing.T) {
	got := allowlistedEnvironment([]string{
		"PATH=/bin", "HOME=/home/worker", "LANG=C", "LC_ALL=C.UTF-8", "XDG_STATE_HOME=/private/state",
		"HTTPS_PROXY=http://proxy", "REST_SERVER_API_KEY=secret", "API_TOKEN=secret", "DB_PASSWORD=secret",
		"MY_SECRET_FLAG=secret", "FACTORY_MODE=production",
	})
	joined := strings.Join(got, "\n")
	for _, want := range []string{"PATH=/bin", "HOME=/home/worker", "LANG=C", "LC_ALL=C.UTF-8", "XDG_STATE_HOME=/private/state", "HTTPS_PROXY=http://proxy"} {
		if !strings.Contains(joined, want) {
			t.Errorf("allowlisted environment missing %q: %q", want, got)
		}
	}
	for _, forbidden := range []string{"API_KEY", "API_TOKEN", "PASSWORD", "SECRET", "FACTORY_MODE"} {
		if strings.Contains(joined, forbidden) {
			t.Errorf("environment leaked excluded variable %q: %q", forbidden, got)
		}
	}
}

func TestFactoryExecutorPassesOnlyAllowlistedEnvironmentToHarness(t *testing.T) {
	t.Setenv("LANG", "C.UTF-8")
	t.Setenv("REST_SERVER_API_KEY", "must-not-leak")
	t.Setenv("REST_TEST_SECRET", "must-not-leak")
	agentScript := filepath.Join(t.TempDir(), "agent.sh")
	envFile := filepath.Join(t.TempDir(), "agent-env")
	if err := os.WriteFile(agentScript, []byte("#!/bin/sh\nprintf '%s|%s|%s|%s' \"$PATH\" \"$LANG\" \"$REST_SERVER_API_KEY\" \"$REST_TEST_SECRET\" > \""+envFile+"\"\nhead -c 131072 /dev/zero | tr '\\000' x\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	executor, manager, _ := newExecutorFixture(t, "5s", 64<<10, &executorTestAgent{})
	executor.server.Harness.Executable = agentScript
	executor.env = allowlistedEnvironment(append(os.Environ(), "REST_SERVER_API_KEY=must-not-leak", "REST_TEST_SECRET=must-not-leak"))
	executor.agent = func(config workflow.Config, env []string, output io.Writer) workflow.Agent {
		return workflow.Runner{Config: config, Env: env, OutputWriter: output}
	}
	if err := executeFactoryForTest(executor, context.Background(), executorJob("check environment"), restjobs.AttemptHandle{}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	got, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(string(got), "|")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] != "" || parts[3] != "" {
		t.Fatalf("harness environment = %q, want basic environment and no credentials", got)
	}
	if manager.markedID != executorJobID {
		t.Fatalf("job did not complete after safe harness invocation: %q", manager.markedID)
	}
	capture, err := os.ReadFile(filepath.Join(manager.workspace.OutputPath, "workflow.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(capture) > 64<<10 || !strings.Contains(string(capture), "output truncated") {
		t.Fatalf("subprocess output capture length=%d, truncated=%v", len(capture), strings.Contains(string(capture), "output truncated"))
	}
}

func TestFactoryExecutorMarksARealWorkspaceOnlyAfterCompleteWorkflow(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "test@example.com"}, {"config", "user.name", "REST real workspace test"}} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked"), []byte("baseline\\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "tracked"}, {"commit", "-q", "-m", "baseline"}} {
		if output, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	serverRoot := filepath.Join(root, "server")
	if err := os.Mkdir(serverRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	workspaces, err := restworkspace.New(restworkspace.Config{RepositoryRoot: repo, ResultsRoot: filepath.Join(serverRoot, "results")})
	if err != nil {
		t.Fatal(err)
	}
	stageFile := filepath.Join(root, "stages")
	checkFile := filepath.Join(root, "check.sh")
	marker := filepath.Join(serverRoot, "results", executorJobID, ".completion.json")
	if err := os.WriteFile(checkFile, []byte("#!/bin/sh\ntest ! -e \""+marker+"\"\nprintf checks-passed\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	agentScript := filepath.Join(root, "agent.sh")
	if err := os.WriteFile(agentScript, []byte("#!/bin/sh\nprintf 'ran\\n' >> \""+stageFile+"\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	server := restserver.DefaultConfig()
	server.Repositories = map[string]string{"trusted": repo}
	server.Harness = restserver.HarnessConfig{Executable: agentScript, Args: []string{"{task}", "{system_prompt}"}}
	server.APIKeyFile = filepath.Join(root, "api-key")
	server.Limits.JobTimeout = "5s"
	workflowConfig := workflow.DefaultConfig()
	workflowConfig.PipelineChecks = [][]string{{checkFile}}
	executor, err := NewFactoryExecutor(FactoryExecutorConfig{
		Server: server, Workflow: workflowConfig, Workspaces: map[string]WorkspaceManager{"trusted": workspaces},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := executeFactoryForTest(executor, context.Background(), executorJob("real worktree"), restjobs.AttemptHandle{}); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	stageData, err := os.ReadFile(stageFile)
	if err != nil || strings.TrimSpace(string(stageData)) != "ran\nran\nran\nran" {
		t.Fatalf("real harness stages = %q, err=%v", stageData, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("successful job completion marker missing: %v", err)
	}
}

func TestFactoryExecutorPullRequestBodyListsWhatChangedWhenPublishing(t *testing.T) {
	agent := &executorTestAgent{createFileDuringStage: "implement"}
	executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	executor.server.Provider.Repositories = map[string]string{"trusted": "acme/widget"}
	executor.server.Provider.BaseBranch = "main"
	executor.changedFiles = func(context.Context, string) ([]restjobs.ChangedFile, bool) {
		return []restjobs.ChangedFile{{Path: "hello.txt", Added: 3}}, false
	}
	var summary string
	executor.provider = testJobPublisher(func(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
		summary = request.Summary
		return restprovider.Outcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: request.Branch, State: "open"}, nil
	})
	// Execute alone: Complete needs the coordinator to persist the provider outcome first.
	job := executorJob("add a greeting")
	job.Request.IssueProvenance = &restjobs.IssueProvenance{Tracker: "github", SourceRepository: "acme/issues", IssueNumber: 12}
	if result := executor.Execute(context.Background(), job, executorAttempt()); result.Err != nil || result.ProviderOutcome == nil {
		t.Fatalf("Execute() = %+v, want a published provider outcome", result)
	}
	if !strings.Contains(summary, "## What changed\n\nChanged 1 file: added 3 lines to `hello.txt`.\n") {
		t.Fatalf("in-process pull request body does not list what changed:\n%s", summary)
	}
	// The issue the job came from is named, so GitHub links the pull request on that issue.
	if !strings.Contains(summary, "\nFrom issue acme/issues#12.\n") {
		t.Fatalf("in-process pull request body does not name the source issue:\n%s", summary)
	}
}

// The change list is made with Git, so a repository the agent left must be gone before it.
func TestFactoryExecutorRemovesNestedRepositoriesBeforeListingChanges(t *testing.T) {
	agent := &executorTestAgent{createFileDuringStage: "implement"}
	executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent, []string{"git", "init", "-q", "nested"})
	executor.server.Provider.Repositories = map[string]string{"trusted": "acme/widget"}
	listed, found := false, false
	executor.changedFiles = func(_ context.Context, worktree string) ([]restjobs.ChangedFile, bool) {
		_, err := os.Stat(filepath.Join(worktree, "nested"))
		_, gitErr := os.Lstat(filepath.Join(worktree, "nested", ".git"))
		listed, found = err == nil, gitErr == nil
		return nil, false
	}
	executor.provider = testJobPublisher(func(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
		return restprovider.Outcome{Provider: "github", Repository: "acme/widget", Number: 7, Branch: request.Branch, State: "open"}, nil
	})
	if result := executor.Execute(context.Background(), executorJob("add a greeting"), executorAttempt()); result.Err != nil {
		t.Fatal(result.Err)
	}
	if !listed || found {
		t.Fatalf("listed changes with the check's folder = %v, with its repository = %v", listed, found)
	}
}

func TestFactoryExecutorSuccessDoesNotDependOnAttemptCleanupMarker(t *testing.T) {
	agent := &executorTestAgent{}
	executor, manager, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	manager.markErr = errors.New("marker filesystem detail")
	if err := executeFactoryForTest(executor, context.Background(), executorJob("complete work"), executorAttempt()); err != nil {
		t.Fatalf("attempt execution failed due to cleanup marker: %v", err)
	}
	if manager.markedID != "" {
		t.Fatalf("attempt workspace unexpectedly got a cleanup marker: %q", manager.markedID)
	}
}

func TestFactoryExecutorSecret(t *testing.T) {
	executor, _, _ := newExecutorFixture(t, "5s", restJobOutputLimit, &executorTestAgent{createFileDuringStage: "implement"})
	executor.server.Provider.Repositories = map[string]string{"trusted": "acme/widget"}
	executor.provider = testJobPublisher(func(context.Context, restprovider.PublishRequest) (restprovider.Outcome, error) {
		t.Fatal("dispatched")
		return restprovider.Outcome{}, nil
	})
	var failure restjobs.Failure
	executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, v restjobs.VerificationEvidence) error { failure = v.Failure; return nil }
	result := executor.Execute(t.Context(), executorJob(strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")), executorAttempt())
	if result.Err == nil || result.ProviderWriteMayHaveDispatched || failure != restjobs.FailureSecret {
		t.Fatalf("expected a hold, got %s", failure)
	}
}

func TestFactoryExecutorRefusedPush(t *testing.T) {
	executor, _, _ := newExecutorFixture(t, "3s", restJobOutputLimit, &executorTestAgent{createFileDuringStage: "implement"})
	executor.server.Provider.Repositories = map[string]string{"trusted": "acme/widget"}
	executor.provider = testJobPublisher(func(ctx context.Context, _ restprovider.PublishRequest) (restprovider.Outcome, error) {
		// The refusal arrives together with the time limit and still counts.
		<-ctx.Done()
		return restprovider.Outcome{}, restprovider.ErrPushRefused
	})
	var evidence restjobs.VerificationEvidence
	executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, value restjobs.VerificationEvidence) error {
		evidence = value
		return nil
	}
	result := executor.Execute(t.Context(), executorJob("add a greeting"), executorAttempt())
	if result.Err == nil || result.ProviderWriteMayHaveDispatched || evidence.Failure != "push_refused" {
		t.Fatalf("refused push: failure %s, possible write %t", evidence.Failure, result.ProviderWriteMayHaveDispatched)
	}
}

func TestFactoryExecutorFailsWithoutProviderChanges(t *testing.T) {
	executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, &executorTestAgent{})
	var evidence restjobs.VerificationEvidence
	executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, value restjobs.VerificationEvidence) error {
		evidence = value
		return nil
	}
	executor.provider = testJobPublisher(func(context.Context, restprovider.PublishRequest) (restprovider.Outcome, error) {
		t.Fatal("published empty change")
		return restprovider.Outcome{}, nil
	})
	result := executor.Execute(context.Background(), executorJob("check links"), executorAttempt())
	if result.Err == nil || !result.ProviderOutcomeRequired || evidence.Failure != restjobs.FailureNoChanges || evidence.Reply != "" {
		t.Fatalf("result=%+v evidence=%+v", result, evidence)
	}
}

func TestFactoryExecutorRunsProjectChecksInJobWorktreeAndNamesThemInPullRequest(t *testing.T) {
	for _, tt := range []struct {
		name        string
		checked     ProjectCheckResult
		wantSummary string
	}{
		{name: "detected tests", checked: ProjectCheckResult{
			Evidence: restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{{Name: restjobs.VerificationCheckTests, Outcome: restjobs.VerificationPassed}}, Limitations: []string{restjobs.LimitationAgentNotVerdict}},
			Names:    []string{"make test"},
		}, wantSummary: "make test"},
		{name: "owner checks it", checked: ProjectCheckResult{
			Evidence:       restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationAgentNotVerdict, restjobs.LimitationChecksChosenNone}},
			NoChecksReason: "The project owner chose to check this change themselves.",
		}, wantSummary: "The project owner chose to check this change themselves."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			agent := &executorTestAgent{createFileDuringStage: "implement"}
			executor, workspace, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
			var checkedIn string
			executor.projectChecks = func(_ context.Context, job restjobs.Snapshot, worktree, sourceCommit string) (ProjectCheckResult, error) {
				if sourceCommit == "" {
					t.Fatal("missing starting revision")
				}
				checkedIn = worktree
				return tt.checked, nil
			}
			var evidence restjobs.VerificationEvidence
			executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, recorded restjobs.VerificationEvidence) error {
				evidence = recorded
				return nil
			}
			executor.server.Provider.Repositories = map[string]string{"trusted": "acme/widget"}
			executor.server.Provider.BaseBranch = "main"
			var summary string
			executor.provider = testJobPublisher(func(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
				summary = request.Summary
				return restprovider.Outcome{Provider: "github", Repository: "acme/widget", Number: 1, URL: "https://github.com/acme/widget/pull/1", Branch: request.Branch, Commit: request.Commit, State: "open"}, nil
			})
			result := executor.Execute(context.Background(), executorJob("do work"), executorAttempt())
			if result.Err != nil {
				t.Fatalf("Execute() error = %v", result.Err)
			}
			if checkedIn != workspace.workspace.WorktreePath {
				t.Fatalf("project checks ran in %q, want job worktree %q", checkedIn, workspace.workspace.WorktreePath)
			}
			tt.checked.Evidence.Run = &restjobs.RunSummary{Isolation: restjobs.IsolationProcess}
			if !reflect.DeepEqual(evidence, tt.checked.Evidence) {
				t.Fatalf("recorded evidence = %+v, want %+v", evidence, tt.checked.Evidence)
			}
			if !strings.Contains(summary, tt.wantSummary) {
				t.Fatalf("pull request summary lacks %q:\n%s", tt.wantSummary, summary)
			}
		})
	}
}

func TestFactoryExecutorSkipsProjectChecksWhenOperatorChecksAreConfigured(t *testing.T) {
	agent := &executorTestAgent{}
	executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent, []string{"true"})
	called := false
	executor.projectChecks = func(context.Context, restjobs.Snapshot, string, string) (ProjectCheckResult, error) {
		called = true
		return ProjectCheckResult{}, nil
	}
	if err := executeFactoryForTest(executor, context.Background(), executorJob("do work"), executorAttempt()); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if called {
		t.Fatal("project checks ran although operator verification checks are configured")
	}
}

func TestFactoryExecutorFailsJobWhenProjectChecksReturnError(t *testing.T) {
	agent := &executorTestAgent{}
	executor, _, _ := newExecutorFixture(t, "10s", restJobOutputLimit, agent)
	want := restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{{Name: "website", Outcome: restjobs.VerificationNotCompleted}}, Limitations: []string{restjobs.LimitationAgentNotVerdict}}
	executor.projectChecks = func(context.Context, restjobs.Snapshot, string, string) (ProjectCheckResult, error) {
		return ProjectCheckResult{Evidence: want}, errors.New("private check failure detail")
	}
	var evidence restjobs.VerificationEvidence
	executor.recordVerificationEvidence = func(_ restjobs.AttemptHandle, recorded restjobs.VerificationEvidence) error {
		evidence = recorded
		return nil
	}
	err := executor.Execute(context.Background(), executorJob("do work"), executorAttempt()).Err
	if !errors.Is(err, errExecutionFailed) || strings.Contains(err.Error(), "private") {
		t.Fatalf("Execute() error = %v, want generic failure", err)
	}
	want.Run = &restjobs.RunSummary{Isolation: restjobs.IsolationProcess}
	want.Failure = restjobs.FailureChecks
	if !reflect.DeepEqual(evidence, want) {
		t.Fatalf("recorded evidence = %+v, want %+v", evidence, want)
	}
}
