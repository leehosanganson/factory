package restworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/checkoutput"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/workflow"
	"github.com/leehosanganson/factory/internal/workspace"
)

const startupRepositoryValidationTimeout = 10 * time.Second

var errExecutionFailed = errors.New("REST job execution failed")

// WorkspaceManager is the per-repository workspace lifecycle used by an executor.
type WorkspaceManager interface {
	RepositoryRoot() string
	CaptureContext(context.Context) (restworkspace.SourceRevision, error)
	CreateRevisionContext(context.Context, string, restworkspace.SourceRevision) (restworkspace.Workspace, error)
	CreateAttemptRevisionContext(context.Context, string, int64, restworkspace.SourceRevision) (restworkspace.Workspace, error)
	RetainedWorkspaceForGeneration(string, int64) (restworkspace.Workspace, error)
	VerifyResultDirectory(string) error
	MarkSucceeded(string) error
}

// FactoryExecutorConfig contains trusted server settings and non-public Factory
// workflow settings such as verification checks and prompt overrides.
type FactoryExecutorConfig struct {
	Server                       restserver.Config
	Workflow                     workflow.Config
	Workspaces                   map[string]WorkspaceManager
	WorkflowObserver             workflow.WorkflowObserver
	RecordVerificationEvidence   func(restjobs.AttemptHandle, restjobs.VerificationEvidence) error
	RecordProgress               func(restjobs.AttemptHandle, restjobs.ProgressSummary) error
	Provider                     restprovider.Publisher
	RecordProviderAttempt        func(restjobs.AttemptHandle, restjobs.ProviderAttempt) error
	MarkProviderAttemptUncertain func(restjobs.AttemptHandle) error

	// ChangedFiles reports what the workspace changed relative to HEAD, for the
	// pull request body. It is the same evidence the result page shows. Nil
	// reports no files.
	ChangedFiles func(context.Context, string) ([]restjobs.ChangedFile, bool)

	// ProjectChecks runs the project's own checks in the job worktree after the
	// workflow succeeds. It is used only when no operator verification checks
	// are configured. Nil keeps the no-checks-configured evidence.
	ProjectChecks ProjectChecker

	// RedactCheckOutput hides the server's secrets in what PipelineChecks print.
	RedactCheckOutput func(string) string
	// ValidateRepositoryRoot replaces Git-backed repository validation when set.
	// It must honor ctx; this seam is intended for tests and controlled callers.
	ValidateRepositoryRoot func(context.Context, string) error
}

type ProjectChecker func(ctx context.Context, job restjobs.Snapshot, worktree, sourceCommit string) (ProjectCheckResult, error)

// ProjectCheckResult is what ProjectChecks ran. Names gives each check's name
// in the pull request, in Evidence.Checks order; NoChecksReason is the plain
// sentence the pull request gives when no check ran. An error fails the job.
type ProjectCheckResult struct {
	Evidence       restjobs.VerificationEvidence
	Names          []string
	NoChecksReason string
}

// FactoryExecutor adapts one REST job to Factory's requirements, implement,
// review, and document workflow. It never publishes changes.
type FactoryExecutor struct {
	server                       restserver.Config
	workflow                     workflow.Config
	workspaces                   map[string]WorkspaceManager
	timeout                      time.Duration
	env                          []string
	agent                        func(workflow.Config, []string, io.Writer) workflow.Agent
	validateRepositoryRoot       func(context.Context, string) error
	observer                     workflow.WorkflowObserver
	progress                     func(restjobs.AttemptHandle, restjobs.ProgressSummary) error
	recordVerificationEvidence   func(restjobs.AttemptHandle, restjobs.VerificationEvidence) error
	provider                     restprovider.Publisher
	changedFiles                 func(context.Context, string) ([]restjobs.ChangedFile, bool)
	recordProviderAttempt        func(restjobs.AttemptHandle, restjobs.ProviderAttempt) error
	markProviderAttemptUncertain func(restjobs.AttemptHandle) error
	projectChecks                ProjectChecker
	redactCheckOutput            func(string) string
}

// NewFactoryExecutor validates the trusted configuration and builds the
// multi-stage executor. Repository aliases must each have a configured workspace
// manager; managers must be constructed for the corresponding trusted root.
func NewFactoryExecutor(config FactoryExecutorConfig) (*FactoryExecutor, error) {
	return NewFactoryExecutorContext(context.Background(), config)
}

// NewFactoryExecutorContext constructs an executor while bounding startup Git
// validation by both the caller's lifecycle context and a fixed timeout.
func NewFactoryExecutorContext(ctx context.Context, config FactoryExecutorConfig) (*FactoryExecutor, error) {
	if ctx == nil {
		return nil, errors.New("invalid repository validation context")
	}
	validationCtx, cancelValidation := context.WithTimeout(ctx, startupRepositoryValidationTimeout)
	defer cancelValidation()
	return newFactoryExecutor(validationCtx, config, startupRepositoryValidationTimeout)
}

func newFactoryExecutor(ctx context.Context, config FactoryExecutorConfig, validationTimeout time.Duration) (*FactoryExecutor, error) {
	if err := config.Server.Validate(); err != nil {
		return nil, fmt.Errorf("invalid REST executor configuration")
	}
	if err := config.Workflow.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Factory workflow configuration")
	}
	timeout, err := time.ParseDuration(config.Server.Limits.JobTimeout)
	if err != nil || timeout <= 0 {
		return nil, errors.New("invalid REST job timeout")
	}
	if validationTimeout <= 0 {
		return nil, errors.New("invalid repository validation timeout")
	}
	validateRoot := config.ValidateRepositoryRoot
	if validateRoot == nil {
		validateRoot = validateExactRepositoryRoot
	}
	validationCtx, cancelValidation := context.WithTimeout(ctx, validationTimeout)
	defer cancelValidation()
	workspaces := make(map[string]WorkspaceManager, len(config.Workspaces))
	for alias, workspace := range config.Workspaces {
		root := config.Server.Repositories[alias]
		if root == "" || workspace == nil || validateRoot(validationCtx, root) != nil || validationCtx.Err() != nil || workspace.RepositoryRoot() != root {
			return nil, errors.New("workspace managers must match configured repository aliases and roots")
		}
		workspaces[alias] = workspace
	}
	for alias := range config.Server.Repositories {
		if workspaces[alias] == nil {
			return nil, errors.New("workspace manager missing for configured repository")
		}
	}
	return &FactoryExecutor{
		server: cloneServerConfig(config.Server), workflow: cloneWorkflowConfig(config.Workflow), workspaces: workspaces,
		timeout: timeout, env: allowlistedEnvironment(os.Environ()), validateRepositoryRoot: validateRoot, observer: config.WorkflowObserver, progress: config.RecordProgress, recordVerificationEvidence: config.RecordVerificationEvidence, provider: config.Provider, changedFiles: config.ChangedFiles, recordProviderAttempt: config.RecordProviderAttempt, markProviderAttemptUncertain: config.MarkProviderAttemptUncertain, projectChecks: config.ProjectChecks, redactCheckOutput: config.RedactCheckOutput,
		agent: func(config workflow.Config, env []string, output io.Writer) workflow.Agent {
			return workflow.Runner{Config: config, Env: env, OutputWriter: output, DisableTranscript: true}
		},
	}, nil
}

// NewLocalJobManager builds the selected job store from validated trusted
// server settings. A configured durable-store failure is returned directly;
// there is no fallback to volatile memory.
func NewLocalJobManager(config restserver.Config) (restjobs.Store, error) {
	return newLocalJobManager(config, false)
}

// NewLocalServerJobManager opens the configured store with server ownership
// semantics, preventing a second process from running startup recovery against
// a database owned by a live REST server.
func NewLocalServerJobManager(config restserver.Config) (restjobs.Store, error) {
	return newLocalJobManager(config, true)
}

// The in-process executor runs a fixed command, not a remote Worker's
// dashboard settings. Only attribute an explicitly selected Pi provider and model.
func localHarnessSelection(config restserver.HarnessConfig) restjobs.HarnessSelection {
	var selection restjobs.HarnessSelection
	if filepath.Base(config.Executable) != "pi" {
		return selection
	}
	for i, arg := range config.Args {
		if arg == "--" {
			break
		}
		if arg == "--provider" && i+1 < len(config.Args) && harness.ValidChoice(config.Args[i+1]) {
			selection.Provider = config.Args[i+1]
		}
		if arg == "--model" && i+1 < len(config.Args) && harness.ValidChoice(config.Args[i+1]) {
			selection.Model = config.Args[i+1]
		}
	}
	return selection
}

func newLocalJobManager(config restserver.Config, server bool) (restjobs.Store, error) {
	if err := config.Validate(); err != nil {
		return nil, errors.New("invalid REST job manager configuration")
	}
	timeout, _ := time.ParseDuration(config.Limits.JobTimeout)
	limits := restjobs.Config{
		JobTimeout:    timeout,
		LocalHarness:  localHarnessSelection(config.Harness),
		QueueCapacity: config.Limits.QueueCapacity, MaxConcurrentJobs: config.Limits.Workers,
		MaxRecords: config.Limits.MaxRecords, MaxEventsPerJob: config.Limits.MaxEventsPerJob,
		MaxTaskBytes: config.Limits.TaskBytes, RegistryBytes: config.Limits.RegistryBytes,
	}
	switch config.Persistence.Backend {
	case restserver.PersistenceBackendSQLite:
		if server {
			return restjobs.OpenSQLiteServerStore(config.Persistence.Path, limits)
		}
		return restjobs.OpenSQLiteStore(config.Persistence.Path, limits)
	case restserver.PersistenceBackendPostgres:
		if server {
			return restjobs.OpenPostgresServerStore(config.Persistence.DSN, limits)
		}
		return restjobs.OpenPostgresStore(config.Persistence.DSN, limits)
	default:
		return restjobs.NewManager(limits)
	}
}

// Complete runs only after Coordinator persists a provider outcome. Attempt
// workspaces remain retained until cleanup can prove their processes stopped.
func (e *FactoryExecutor) Complete(ctx context.Context, job restjobs.Snapshot, attempt restjobs.AttemptHandle, result ExecutionResult) error {
	if ctx == nil || ctx.Err() != nil || job.ID == "" || result.ProviderOutcomeRequired != (e.provider != nil && !job.Request.NoPublish && !result.answerOnly) {
		return errExecutionFailed
	}
	if result.ProviderOutcomeRequired && (result.ProviderOutcome == nil || job.Provider == nil) {
		return errExecutionFailed
	}
	if e.provider == nil && attempt.Generation == 0 {
		workspaceManager := e.workspaces[job.Request.Repository]
		if workspaceManager == nil || workspaceManager.MarkSucceeded(job.ID) != nil {
			return errExecutionFailed
		}
	}
	// Attempt workspaces remain retained until cleanup can prove their
	// processes stopped.
	return nil
}

func (e *FactoryExecutor) ReconcileProvider(ctx context.Context, job restjobs.Snapshot, attempt restjobs.ProviderAttempt, reconciler restprovider.Reconciler) (restjobs.ProviderOutcome, error) {
	if job.Status != restjobs.StatusFailed {
		return restjobs.ProviderOutcome{}, errExecutionFailed
	}
	return e.ReconcileInterruptedProvider(ctx, job, attempt, reconciler)
}

func (e *FactoryExecutor) ReconcileInterruptedProvider(ctx context.Context, job restjobs.Snapshot, attempt restjobs.ProviderAttempt, reconciler restprovider.Reconciler) (restjobs.ProviderOutcome, error) {
	if ctx == nil || ctx.Err() != nil || job.ID == "" || (job.Status != restjobs.StatusFailed && job.Status != restjobs.StatusRunning) || reconciler == nil || attempt.Provider != e.providerName() || attempt.Repository != e.server.Provider.Repositories[job.Request.Repository] || attempt.Branch != restprovider.JobBranch(job.ID) {
		return restjobs.ProviderOutcome{}, errExecutionFailed
	}
	workspaceManager := e.workspaces[job.Request.Repository]
	if workspaceManager == nil || e.validateRepositoryRoot(ctx, e.server.Repositories[job.Request.Repository]) != nil {
		return restjobs.ProviderOutcome{}, errExecutionFailed
	}
	var workspace restworkspace.Workspace
	var err error
	if attempt.Generation > 0 {
		workspace, err = workspaceManager.RetainedWorkspaceForGeneration(job.ID, attempt.Generation)
	} else {
		retained, ok := workspaceManager.(interface {
			RetainedWorkspace(string) (restworkspace.Workspace, error)
		})
		if !ok {
			return restjobs.ProviderOutcome{}, errExecutionFailed
		}
		workspace, err = retained.RetainedWorkspace(job.ID)
	}
	if err != nil {
		return restjobs.ProviderOutcome{}, errExecutionFailed
	}
	branch, err := providerGitCommand(ctx, workspace.WorktreePath, "branch", "--show-current").Output()
	if err != nil || strings.TrimSpace(string(branch)) != attempt.Branch {
		return restjobs.ProviderOutcome{}, errExecutionFailed
	}
	commit, err := providerGitCommand(ctx, workspace.WorktreePath, "rev-parse", "--verify", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(commit)) != attempt.Commit {
		return restjobs.ProviderOutcome{}, errExecutionFailed
	}
	published, err := reconciler.Reconcile(ctx, restprovider.PublishRequest{
		JobID: job.ID, Repository: attempt.Repository, Worktree: workspace.WorktreePath,
		Branch: attempt.Branch, Commit: attempt.Commit, Title: restprovider.Change{JobID: job.ID, Task: job.Request.Task}.Title(),
		BaseBranch: e.server.Provider.BaseBranch,
	})
	if err != nil || published.Provider != attempt.Provider || published.Repository != attempt.Repository || published.Branch != attempt.Branch || published.Commit != attempt.Commit || published.State != "open" {
		return restjobs.ProviderOutcome{}, errExecutionFailed
	}
	return restjobs.ProviderOutcome{Provider: published.Provider, Repository: published.Repository, Number: published.Number, URL: published.URL, Branch: published.Branch, Commit: published.Commit, State: published.State}, nil
}

// recordingCheckRunner runs one check at a time and keeps the end of what it printed.
type recordingCheckRunner struct {
	workflow.ProcessPipelineCheckRunner
	printed checkoutput.Recorder
}

func (r *recordingCheckRunner) Run(ctx context.Context, workdir string, args []string, output io.Writer, env []string) (int, error) {
	r.printed.Start()
	return r.ProcessPipelineCheckRunner.Run(ctx, workdir, args, io.MultiWriter(&r.printed, output), env)
}

// Execute bounds workspace provisioning, every workflow stage, and configured
// checks with one job-wide deadline. All returned errors are intentionally
// generic because lower layers can include paths, command output, or secrets.
func (e *FactoryExecutor) Execute(ctx context.Context, job restjobs.Snapshot, attempt restjobs.AttemptHandle) (result ExecutionResult) {
	if job.Request.Reply != nil {
		return ExecutionResult{Err: errors.New("agent replies require a remote Worker")}
	}
	defer func() {
		if recover() != nil {
			result.Err = errExecutionFailed
		}
	}()
	result.ProviderOutcomeRequired = e.provider != nil && !job.Request.NoPublish
	if ctx == nil || (e.provider != nil || e.recordVerificationEvidence != nil || e.recordProviderAttempt != nil || e.markProviderAttemptUncertain != nil) && !validExecutorAttempt(attempt, job.ID) {
		result.Err = errExecutionFailed
		return result
	}
	jobCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if job.ID == "" || job.Request.Task == "" {
		result.Err = errExecutionFailed
		return result
	}
	evidence := restjobs.VerificationEvidence{
		Checks:      make([]restjobs.VerificationCheck, len(e.workflow.PipelineChecks)),
		Limitations: []string{restjobs.LimitationAgentNotVerdict},
	}
	for index := range evidence.Checks {
		evidence.Checks[index] = restjobs.VerificationCheck{Name: fmt.Sprintf("check-%02d", index+1), Outcome: restjobs.VerificationNotCompleted}
	}
	if len(evidence.Checks) == 0 {
		evidence.Limitations = append(evidence.Limitations, restjobs.LimitationNoChecksConfigured)
	}
	failure := restjobs.FailureWorkspace
	defer func() {
		if result.Err == nil || e.recordVerificationEvidence == nil {
			return
		}
		if jobCtx.Err() == context.DeadlineExceeded && !failure.PublicationRefused() && failure != restjobs.FailureSecret {
			failure = restjobs.FailureTimeout
		}
		if failure != "" {
			evidence.Failure = failure
			_ = e.recordVerificationEvidence(attempt, evidence)
		}
	}()
	root, ok := e.server.Repositories[job.Request.Repository]
	workspaceManager := e.workspaces[job.Request.Repository]
	if !ok || workspaceManager == nil || e.validateRepositoryRoot(jobCtx, root) != nil {
		result.Err = errExecutionFailed
		return result
	}
	if jobCtx.Err() != nil {
		result.Err = errExecutionFailed
		return result
	}
	revision, err := workspaceManager.CaptureContext(jobCtx)
	if err != nil || jobCtx.Err() != nil {
		result.Err = errExecutionFailed
		return result
	}
	var workspace restworkspace.Workspace
	if attempt.Generation > 0 {
		workspace, err = workspaceManager.CreateAttemptRevisionContext(jobCtx, job.ID, attempt.Generation, revision)
	} else {
		workspace, err = workspaceManager.CreateRevisionContext(jobCtx, job.ID, revision)
	}
	if err != nil || jobCtx.Err() != nil || workspace.SourceRevision != revision || workspace.Generation != attempt.Generation || validateWorkspace(workspaceManager, job.ID, workspace) != nil {
		result.Err = errExecutionFailed
		return result
	}
	outputFile, err := os.OpenFile(filepath.Join(workspace.OutputPath, "workflow.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		result.Err = errExecutionFailed
		return result
	}
	defer outputFile.Close()
	failure = ""
	capture := workflow.NewBoundedOutputWriter(jobCtx, outputFile, e.server.Limits.HarnessOutput)
	workflowConfig := e.workflow
	workflowConfig.Command = e.server.Harness.Executable
	workflowConfig.Args = append([]string(nil), e.server.Harness.Args...)
	workflowConfig.PipelineChecks = cloneChecks(e.workflow.PipelineChecks)
	workflowConfig.StateDir = workspace.StatePath
	workflowConfig.AutoPublish = false
	completedChecks := 0
	checkRunner := &recordingCheckRunner{}
	agent := e.agent(workflowConfig, append([]string(nil), e.env...), capture)
	claimPrompt := attempt.CriteriaPrompt() + job.AgentPrompt
	criteria, format := restjobs.CriteriaInstructions(claimPrompt)
	var report restjobs.CriteriaReport
	if runner, ok := agent.(workflow.Runner); ok && format.Prompt != "" {
		final := workflow.NewBoundedOutputWriter(jobCtx, nil, e.server.Limits.HarnessOutput)
		runner.DocumentOutput = final
		runner.DocumentPrompt = format.Prompt
		// Before the workflow records whether the log is full, and before the checks write to it.
		runner.DocumentDone = func() {
			text, cut := final.String(), final.Truncated()
			if cut {
				text = strings.TrimSuffix(text, workflow.OutputTruncatedMarker)
			}
			report = restjobs.ParseCriteria(text, format, cut, func(text string) string {
				text = workflow.TerminalSafeText(text)
				if e.redactCheckOutput != nil {
					text = e.redactCheckOutput(text)
				}
				return text
			})
			_, _ = io.WriteString(capture, report.Text)
			if cut {
				capture.Truncate()
			} else {
				_, _ = io.WriteString(capture, "\n")
			}
		}
		agent = runner
	}
	observer := workflow.WorkflowObserverFunc(func(event workflow.WorkflowEvent) error {
		if event.Type == "stage.started" || event.Type == "stage.completed" || event.Type == "stage.failed" {
			state := map[string]string{"stage.started": "started", "stage.completed": "completed", "stage.failed": "failed"}[event.Type]
			if recorder, ok := e.progressRecorder(); ok {
				if err := recorder(attempt, restjobs.ProgressSummary{Stage: event.Stage, State: state}); err != nil {
					return errExecutionFailed
				}
			}
		}
		if event.Type == "check.completed" && completedChecks < len(evidence.Checks) {
			outcome := restjobs.VerificationFailed
			switch event.Outcome {
			case "success":
				outcome = restjobs.VerificationPassed
			case "canceled":
				outcome = restjobs.VerificationCanceled
			}
			evidence.Checks[completedChecks].Outcome = outcome
			checkRunner.printed.Record(&evidence.Checks[completedChecks], e.redactCheckOutput)
			checkRunner.printed = checkoutput.Recorder{}
			completedChecks++
			if e.recordVerificationEvidence != nil && e.recordVerificationEvidence(attempt, evidence) != nil {
				return errExecutionFailed
			}
		}
		if e.observer != nil {
			return e.observer.ObserveWorkflowEvent(event)
		}
		return nil
	})
	pipeline := workflow.Workflow{
		Agent: agent, Config: workflowConfig,
		In: strings.NewReader(""), Out: io.Discard, Workdir: workspace.WorktreePath,
		Stages: []string{"requirements", "implement", "review", "document"},
		Gate:   false, RequireComplete: true, OutputWriter: capture, DisableTranscripts: true,
		DisableStateTask: true, PipelineCheckEnv: append([]string(nil), e.env...), PipelineCheckRunner: checkRunner, Observer: observer,
	}
	evidence.Run = attempt.ProcessRun()
	if e.recordVerificationEvidence != nil && e.recordVerificationEvidence(attempt, evidence) != nil {
		result.Err = errExecutionFailed
		return result
	}
	runErr := pipeline.RunContext(jobCtx, job.Comments.Prompt(job.Request.WorkerTask())+criteria)
	flushErr := capture.Flush()
	closeErr := outputFile.Close()
	if runErr != nil || flushErr != nil || closeErr != nil || jobCtx.Err() != nil {
		result.Err = errExecutionFailed
		var startErr *exec.Error
		var pathErr *os.PathError
		switch {
		case errors.Is(runErr, context.DeadlineExceeded):
			failure = restjobs.FailureTimeout
		case errors.As(runErr, &startErr), errors.As(runErr, &pathErr) && pathErr.Op == "fork/exec":
			failure = restjobs.FailureStart
		}
		if errors.Is(runErr, context.Canceled) && jobCtx.Err() == context.Canceled {
			result.Err = fmt.Errorf("%w: %w", errExecutionFailed, context.Canceled)
		}
		return result
	}
	// A workflow command can print diagnostics. Only forward a report,
	// not arbitrary stdout, where the job had no text reply before.
	if report.IsReply() {
		attempt.ReadCriteriaReport(&evidence, report)
		if e.recordVerificationEvidence != nil && e.recordVerificationEvidence(attempt, evidence) != nil {
			result.Err = errExecutionFailed
			return result
		}
	}
	var checkNames []string
	noChecksReason := ""
	if e.projectChecks != nil && len(e.workflow.PipelineChecks) == 0 {
		checked, checkErr := e.projectChecks(jobCtx, job, workspace.WorktreePath, workspace.SourceRevision.Commit)
		evidence.Checks, evidence.Limitations = checked.Evidence.Checks, checked.Evidence.Limitations
		checkNames, noChecksReason = checked.Names, checked.NoChecksReason
		if e.recordVerificationEvidence != nil && e.recordVerificationEvidence(attempt, evidence) != nil {
			result.Err = errExecutionFailed
			return result
		}
		if checkErr != nil || jobCtx.Err() != nil {
			failure = restjobs.FailureChecks
			result.Err = errExecutionFailed
			if errors.Is(checkErr, context.Canceled) && jobCtx.Err() == context.Canceled {
				result.Err = fmt.Errorf("%w: %w", errExecutionFailed, context.Canceled)
			}
			return result
		}
	}
	if result.ProviderOutcomeRequired {
		failure = restjobs.FailurePublish
		change := restprovider.Change{JobID: job.ID, Task: job.Request.Task, NoChecksReason: noChecksReason}
		change.SetRequirements(restjobs.PublicationCriteria(claimPrompt), nil)
		if source := job.Request.IssueProvenance; source != nil && source.Tracker == "github" && e.providerName() == restjobs.ProviderGitHub {
			change.SourceRepository, change.IssueNumber = source.SourceRepository, source.IssueNumber
		}
		if err := RemoveNestedRepositories(jobCtx, workspace.WorktreePath); err != nil {
			log.Printf("job %s: its worktree is not safe to read with Git: %v", job.ID, err)
			result.Err = errExecutionFailed
			return result
		}
		if e.changedFiles != nil {
			change.Files, change.FilesTruncated = e.changedFiles(jobCtx, workspace.WorktreePath)
		}
		// Name checks by their configured command in the pull request only;
		// recorded evidence keeps the anonymous check-NN or detected names.
		for i, check := range evidence.Checks {
			name := check.Name
			if i < len(e.workflow.PipelineChecks) {
				name = strings.Join(e.workflow.PipelineChecks[i], " ")
			} else if i < len(checkNames) {
				name = checkNames[i]
			}
			change.Checks = append(change.Checks, restprovider.Check{Name: name, Outcome: check.Outcome})
		}
		commit, err := prepareProviderBranch(jobCtx, workspace.WorktreePath, job.ID, change.CommitMessage())
		if err != nil {
			if errors.Is(err, ErrNoProviderChanges) {
				// Commits that the agent made itself also leave nothing to commit here, so its work must not pass as an answer.
				if e.recordVerificationEvidence != nil && evidence.AnswerOnly() && len(change.Files) == 0 && headIs(jobCtx, workspace.WorktreePath, workspace.SourceRevision.Commit) {
					result.ProviderOutcomeRequired = false
					result.answerOnly = true
					return result
				}
				failure = restjobs.FailureNoChanges
			}
			result.Err = errExecutionFailed
			return result
		}
		commit, report := CheckPublication(jobCtx, workspace.WorktreePath, workspace.SourceRevision.Commit, commit, change, true)
		if !report.Clean() {
			failure = restjobs.FailureSecret
			for i, c := range evidence.Checks {
				evidence.Checks[i] = restjobs.VerificationCheck{Name: c.Name, Outcome: c.Outcome}
			}
			result.Err = errExecutionFailed
			return result
		}
		branch := restprovider.JobBranch(job.ID)
		repository := e.server.Provider.Repositories[job.Request.Repository]
		if e.recordProviderAttempt != nil && e.recordProviderAttempt(attempt, restjobs.ProviderAttempt{Generation: attempt.Generation, Provider: e.providerName(), Repository: repository, Branch: branch, Commit: commit}) != nil {
			result.Err = errExecutionFailed
			return result
		}
		// Only an explicit push refusal rules out a write after dispatch.
		result.ProviderWriteMayHaveDispatched = true
		published, err := e.provider.Publish(jobCtx, restprovider.PublishRequest{JobID: job.ID, Repository: repository, Worktree: workspace.WorktreePath, Branch: branch, Commit: commit, Title: change.Title(), Summary: change.Summary(), BaseBranch: e.server.Provider.BaseBranch})
		if err != nil {
			var refusal restprovider.ReviewRefusal
			if errors.Is(err, restprovider.ErrDescriptionRefused) && errors.As(err, &refusal) {
				failure = restjobs.Failure(refusal)
			} else if errors.Is(err, restprovider.ErrPushRefused) {
				failure = restjobs.FailurePushRefused
				if errors.Is(err, restprovider.ErrWorkflowPermission) {
					failure = restjobs.FailureWorkflowPermission
				}
				result.ProviderWriteMayHaveDispatched = false
			} else if errors.Is(err, restprovider.ErrUncertain) && e.markProviderAttemptUncertain != nil {
				_ = e.markProviderAttemptUncertain(attempt)
			}
			result.Err = errExecutionFailed
			return result
		}
		result.ProviderOutcome = &restjobs.ProviderOutcome{Provider: published.Provider, Repository: published.Repository, Number: published.Number, URL: published.URL, Branch: published.Branch, Commit: published.Commit, State: published.State}
	} else if (job.Request.NoPublish || evidence.Reply != "") && e.changedFiles != nil {
		// The ticket says "No files were changed" beside an answer without a list.
		if evidence.Changes, evidence.ChangesTruncated = e.changedFiles(jobCtx, workspace.WorktreePath); len(evidence.Changes) > 0 && e.recordVerificationEvidence != nil && e.recordVerificationEvidence(attempt, evidence) != nil {
			result.Err = errExecutionFailed
		}
	}
	return result
}

// headIs reports whether the worktree still has commit checked out.
func headIs(ctx context.Context, worktree, commit string) bool {
	head, err := providerGitCommand(ctx, worktree, "rev-parse", "--verify", "HEAD").Output()
	return err == nil && strings.TrimSpace(string(head)) == commit
}

func (e *FactoryExecutor) progressRecorder() (func(restjobs.AttemptHandle, restjobs.ProgressSummary) error, bool) {
	return e.progress, e.progress != nil
}

// providerName is the provider that job branches are published to. A server
// with no backend set has no publisher, so GitHub is only the fallback name.
func (e *FactoryExecutor) providerName() string {
	if e.server.Provider.Backend == restjobs.ProviderGitLab {
		return restjobs.ProviderGitLab
	}
	return restjobs.ProviderGitHub
}

func validExecutorAttempt(attempt restjobs.AttemptHandle, jobID string) bool {
	if attempt.JobID != jobID || attempt.Generation <= 0 || len(attempt.OwnerToken) != 64 {
		return false
	}
	for _, char := range attempt.OwnerToken {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
			return false
		}
	}
	return true
}

func providerGitCommand(ctx context.Context, worktree string, args ...string) *exec.Cmd {
	gitArgs := append([]string{"-C", worktree, "-c", "core.hooksPath=/dev/null"}, args...)
	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	cmd.Env = allowlistedEnvironment(os.Environ())
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	return cmd
}

// CleanProjectCommit returns HEAD only when it matches the baseline and Git
// sees no changes with publication's index and settings. Warnings count as uncertainty.
func CleanProjectCommit(ctx context.Context, worktree, baseline string) string {
	if baseline == "" {
		return ""
	}
	out, err := providerGitCommand(ctx, worktree, "rev-parse", "HEAD^{commit}", baseline+"^{commit}").CombinedOutput()
	head, base, ok := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	if err != nil || !ok || head != base {
		return ""
	}
	status, err := providerGitCommand(ctx, worktree, "status", "--porcelain", "--untracked-files=all").CombinedOutput()
	if err != nil || len(status) != 0 {
		return ""
	}
	return head
}

func prepareProviderBranch(ctx context.Context, worktree, jobID, message string) (string, error) {
	return prepareProviderBranchWithIdentity(ctx, worktree, jobID, "Factory", "factory@localhost", message)
}

// PrepareRemoteProviderBranch commits checked changes with an operator-selected
// human identity; no harness text controls Git identity or command arguments.
func PrepareRemoteProviderBranch(ctx context.Context, worktree, jobID, name, email, message string) (string, error) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(email) == "" || strings.ContainsAny(name+email, "\x00\r\n") {
		return "", errors.New("provider commit identity is invalid")
	}
	return prepareProviderBranchWithIdentity(ctx, worktree, jobID, name, email, message)
}

// ErrNoProviderChanges means the worktree has nothing to commit for the provider.
var ErrNoProviderChanges = errors.New("provider worktree contains no changes")

func prepareProviderBranchWithIdentity(ctx context.Context, worktree, jobID, name, email, message string) (string, error) {
	if strings.TrimSpace(message) == "" || strings.ContainsRune(message, 0) {
		return "", errors.New("provider commit message is invalid")
	}
	if ctx == nil || ctx.Err() != nil || !restprovider.JobIDValid(jobID) || !filepath.IsAbs(worktree) || filepath.Clean(worktree) != worktree {
		return "", errors.New("invalid provider worktree")
	}
	reported, err := providerGitCommand(ctx, worktree, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		reported, err = providerGitCommand(ctx, worktree, "rev-parse", "--show-cdup").Output()
		if err != nil || len(reported) != 0 {
			return "", errors.New("provider worktree is invalid")
		}
	} else if strings.TrimSpace(string(reported)) != worktree {
		return "", errors.New("provider worktree is invalid")
	}
	if err := RemoveNestedRepositories(ctx, worktree); err != nil {
		return "", err
	}
	if err := providerGitCommand(ctx, worktree, "switch", "--detach", "HEAD").Run(); err != nil {
		return "", errors.New("provider worktree could not be detached safely")
	}
	branch := restprovider.JobBranch(jobID)
	if err := providerGitCommand(ctx, worktree, "check-ref-format", "--branch", branch).Run(); err != nil {
		return "", errors.New("provider branch is invalid")
	}
	if err := providerGitCommand(ctx, worktree, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run(); err == nil {
		return "", errors.New("provider job branch already exists")
	}
	if err := ctx.Err(); err != nil {
		return "", errors.New("provider job was canceled")
	}
	if err := providerGitCommand(ctx, worktree, "switch", "-c", branch).Run(); err != nil {
		return "", errors.New("create provider job branch")
	}
	if err := providerGitCommand(ctx, worktree, "add", "--all").Run(); err != nil {
		return "", errors.New("stage verified provider changes")
	}
	if err := providerGitCommand(ctx, worktree, "diff", "--cached", "--quiet").Run(); err == nil {
		return "", ErrNoProviderChanges
	}
	if err := refuseStagedRepositories(ctx, worktree); err != nil {
		return "", err
	}
	commit := providerGitCommand(ctx, worktree, "-c", "core.hooksPath=/dev/null", "-c", "user.name="+name, "-c", "user.email="+email, "commit", "--no-gpg-sign", "--cleanup=verbatim", "-m", message)
	if err := commit.Run(); err != nil {
		return "", errors.New("commit verified provider changes")
	}
	head, err := providerGitCommand(ctx, worktree, "rev-parse", "--verify", "HEAD").Output()
	if err != nil {
		return "", errors.New("read provider commit")
	}
	value := strings.TrimSpace(string(head))
	if len(value) < 7 || len(value) > 64 || strings.Trim(value, "0123456789abcdefABCDEF") != "" {
		return "", errors.New("provider commit identity is invalid")
	}
	return value, nil
}

func validateWorkspace(manager WorkspaceManager, jobID string, workspace restworkspace.Workspace) error {
	if workspace.JobID != jobID || !filepath.IsAbs(workspace.WorktreePath) || !filepath.IsAbs(workspace.StatePath) || !filepath.IsAbs(workspace.OutputPath) {
		return errors.New("workspace paths are invalid")
	}
	resultDir := filepath.Dir(workspace.StatePath)
	if filepath.Clean(resultDir) != resultDir || workspace.WorktreePath != filepath.Join(resultDir, "worktree") || workspace.StatePath != filepath.Join(resultDir, "state") || workspace.OutputPath != filepath.Join(resultDir, "output") {
		return errors.New("workspace paths are not the expected job layout")
	}
	return manager.VerifyResultDirectory(resultDir)
}

func cloneServerConfig(config restserver.Config) restserver.Config {
	repositories := config.Repositories
	config.Repositories = make(map[string]string, len(repositories))
	for alias, root := range repositories {
		config.Repositories[alias] = root
	}
	config.Harness.Args = append([]string(nil), config.Harness.Args...)
	providerRepositories := config.Provider.Repositories
	config.Provider.Repositories = make(map[string]string, len(providerRepositories))
	for alias, repository := range providerRepositories {
		config.Provider.Repositories[alias] = repository
	}
	return config
}

func cloneWorkflowConfig(config workflow.Config) workflow.Config {
	config.Args = append([]string(nil), config.Args...)
	config.PipelineChecks = cloneChecks(config.PipelineChecks)
	if config.ParallelImplementation != nil {
		parallel := *config.ParallelImplementation
		config.ParallelImplementation = &parallel
	}
	return config
}

func cloneChecks(checks [][]string) [][]string {
	result := make([][]string, len(checks))
	for index, check := range checks {
		result[index] = append([]string(nil), check...)
	}
	return result
}

func validateExactRepositoryRoot(ctx context.Context, root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return errors.New("invalid repository root")
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return errors.New("invalid repository root")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil || resolved != root {
		return errors.New("invalid repository root")
	}
	command := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--show-toplevel")
	output, err := command.Output()
	reportedRoot := strings.TrimSuffix(string(output), "\n")
	if err != nil || reportedRoot != root || strings.Contains(reportedRoot, "\n") {
		return errors.New("configured path is not the exact Git checkout root")
	}
	return nil
}

func allowlistedEnvironment(source []string) []string {
	allowed := make(map[string]string)
	for _, entry := range source {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" || secretEnvironmentName(name) {
			continue
		}
		upper := strings.ToUpper(name)
		if name == "PATH" || name == "HOME" || name == "LANG" || strings.HasPrefix(upper, "LC_") || strings.HasPrefix(upper, "XDG_") || isProxyEnvironmentName(upper) {
			allowed[name] = value
		}
	}
	result := make([]string, 0, len(allowed))
	for _, name := range []string{"PATH", "HOME", "LANG"} {
		if value, ok := allowed[name]; ok {
			result = append(result, name+"="+value)
			delete(allowed, name)
		}
	}
	for name, value := range allowed {
		result = append(result, name+"="+value)
	}
	return result
}

func isProxyEnvironmentName(name string) bool {
	switch name {
	case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
		return true
	default:
		return false
	}
}

func secretEnvironmentName(name string) bool {
	upper := strings.ToUpper(name)
	for _, marker := range []string{"KEY", "SECRET", "TOKEN", "PASSWORD", "CREDENTIAL", "AUTH"} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}
