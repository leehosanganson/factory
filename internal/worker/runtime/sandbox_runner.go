package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/gateway"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/claude"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
)

const (
	// sandboxStateDir is the folder in an agent's state directory that holds
	// the state a sandboxed agent returned. Only sandboxed runs read it.
	sandboxStateDir = "sandbox"
	// sandboxGrantSlack keeps a grant valid a little past the container's own
	// run timeout; the grant is revoked as soon as the run ends anyway.
	sandboxGrantSlack      = time.Minute
	sandboxRevokeTimeout   = 10 * time.Second
	sandboxValidateTimeout = 3 * time.Minute
	// sandboxValidateJob prefixes the job ID of a model check, which is no
	// job: "validate-<adapter>" with generation 0 names its grant, network,
	// and container on the gateway and Docker host. Job IDs are UUIDs, so it
	// never matches a real job's.
	sandboxValidateJob = "validate-"
	// sandboxMissingToolDetail is the check detail for a check whose program
	// is not in the sandbox image.
	sandboxMissingToolDetail = "The check's program is not in the sandbox image; build an image with it from factory-sandbox-agent."
	// sandboxHealthTTL is how long a sandbox health check stands, so claims
	// and heartbeats do not each run one.
	sandboxHealthTTL     = 20 * time.Second
	sandboxHealthTimeout = 5 * time.Second
	// sandboxLeaseTimeout bounds the one heartbeat that confirms the lease
	// before a stopped run's work is kept.
	sandboxLeaseTimeout = 5 * time.Second
)

// errSandboxAgentFailed marks a sandboxed run that the agent itself failed:
// the sandbox ran and returned a failed status. Every other error from a
// sandboxed attempt, apart from a stop or a timeout, is the sandbox's or the
// gateway's, and does not count against the agent's model settings.
var errSandboxAgentFailed = errors.New("sandboxed agent run failed")

// sandboxBlamesAgent reports whether a sandboxed attempt that ended with err
// counts as the agent failing, as any failed run does on the host. A timeout
// counts, as it does for a native agent; a sandbox, Docker, or gateway
// failure does not.
func sandboxBlamesAgent(ctx context.Context, err error) bool {
	return errors.Is(err, errSandboxAgentFailed) || errors.Is(err, sandbox.ErrTimeout) || errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// sandboxBackend starts sandboxed runs and gives each attempt a network of its
// own that only the model gateway joins.
type sandboxBackend interface {
	sandbox.Sandbox
	attemptNetwork(ctx context.Context, jobID string, generation int64) (name string, remove func() error, err error)
}

type dockerSandboxBackend struct{ *sandbox.Docker }

func (d dockerSandboxBackend) attemptNetwork(ctx context.Context, jobID string, generation int64) (string, func() error, error) {
	network, err := d.CreateNetwork(ctx, jobID, generation)
	if err != nil {
		return "", nil, err
	}
	return network.Name, network.Remove, nil
}

// gatewayGrants issues and revokes attempt grants on the model gateway.
// *gateway.AdminClient is one.
type gatewayGrants interface {
	Issue(ctx context.Context, request gateway.GrantRequest) (gateway.IssuedGrant, error)
	// Revoke returns what was left of the grant's budget, or nil when the
	// gateway did not say.
	Revoke(ctx context.Context, token string) (*gateway.Budget, error)
}

// attemptGrants shares one attempt's budget among its turns: a turn's grant
// asks for what the turns before it left. It is used by one turn at a time.
type attemptGrants struct {
	gatewayGrants
	// left is the last budget the gateway reported. It is nil before that, and
	// a grant then asks for the configured budget.
	left *gateway.Budget
	// untold is set when a turn's grant ended and the gateway did not say what
	// it left; logged, once that was logged.
	untold, logged bool
}

func (g *attemptGrants) Issue(ctx context.Context, request gateway.GrantRequest) (gateway.IssuedGrant, error) {
	if g.untold && !g.logged {
		g.logged = true
		log.Printf("the model gateway did not say what was left of job %s's budget, so its next turn does not count what the last one used", request.JobID)
	}
	if g.left != nil {
		request.MaxRequests, request.MaxRequestBytes = g.left.Requests, g.left.Bytes
		if g.left.Requests <= 0 || g.left.Bytes <= 0 {
			// Zero would ask for the gateway's default. With one of the two used
			// up, the other must not carry the attempt on, so both are the least.
			request.MaxRequests, request.MaxRequestBytes = 1, 1
		}
	}
	return g.gatewayGrants.Issue(ctx, request)
}

func (g *attemptGrants) Revoke(ctx context.Context, token string) (*gateway.Budget, error) {
	left, err := g.gatewayGrants.Revoke(ctx, token)
	g.untold = left == nil
	if left != nil {
		g.left = left
	}
	return left, err
}

// sandboxExecutor runs a sandboxed Worker's agents. It is the only way such a
// Worker runs one: there is no fallback to a process on the Worker's host.
type sandboxExecutor struct {
	workingNotes bool
	ticketSteps  bool
	// agentVersions maps an adapter to the version in the image, when that is known.
	agentVersions map[string]string
	backend       sandboxBackend
	grants        gatewayGrants
	gatewayURL    string
	maxRequests   int
	maxBytes      int64
	runTimeout    time.Duration
	// stopGrace is how long a stopped run has to hand back its work.
	stopGrace time.Duration
	// logins names, by adapter, the variables in the Worker's environment
	// that hold an operator login. Such an agent uses its own login through
	// the gateway's tunnel in place of a gateway key.
	logins map[string][]string
	// health is nil only in tests that do not check it.
	health *sandboxHealth
}

// login returns the operator login names for adapter, or nil when it uses
// gateway keys.
func (e *sandboxExecutor) login(adapter string) []string {
	return e.logins[adapter]
}

// loginProblem reports the first of names whose value in the Worker's
// environment is missing or too short to use, naming only the variable.
func loginProblem(names []string) error {
	for _, name := range names {
		if err := sandbox.CheckLoginValue(name, os.Getenv(name)); err != nil {
			return fmt.Errorf("%w in the Worker's environment", err)
		}
	}
	return nil
}

// healthy reports whether the sandbox's Docker host and gateway answered
// their last check.
func (e *sandboxExecutor) healthy() bool {
	return e.health == nil || e.health.ready()
}

// sandboxHealth caches whether the sandbox's Docker host and model gateway
// answer, so a Worker whose sandbox is down says it is not ready and is given
// no job until both answer again.
type sandboxHealth struct {
	check func(context.Context) error
	now   func() time.Time
	// mu guards checkedAt and up, and makes concurrent callers share a check.
	mu        sync.Mutex
	checkedAt time.Time
	up        bool
}

// newSandboxHealth starts healthy, as the start-up preflight has just passed.
func newSandboxHealth(check func(context.Context) error, now func() time.Time) *sandboxHealth {
	return &sandboxHealth{check: check, now: now, checkedAt: now(), up: true}
}

// ready returns the last check's answer while it stands, and checks again
// once it is older than sandboxHealthTTL.
func (h *sandboxHealth) ready() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.now().Sub(h.checkedAt) < sandboxHealthTTL {
		return h.up
	}
	ctx, cancel := context.WithTimeout(context.Background(), sandboxHealthTimeout)
	defer cancel()
	err := h.check(ctx)
	switch {
	case err != nil && h.up:
		log.Printf("sandbox is down, so the Worker takes no jobs until it answers again: %v", err)
	case err == nil && !h.up:
		log.Print("sandbox answers again, so the Worker takes jobs")
	}
	h.checkedAt, h.up = h.now(), err == nil
	return h.up
}

// startRemoteSandbox checks the Docker host and the model gateway before the
// Worker takes any job, and fails closed if either is not ready.
func startRemoteSandbox(ctx context.Context, config restserver.RemoteWorkerConfig) (*sandboxExecutor, *sandbox.Docker, error) {
	s := config.Sandbox
	dockerConfig, report, admin, err := preflightRemoteSandbox(ctx, config, false)
	if err != nil {
		return nil, nil, err
	}
	for _, warning := range report.Warnings {
		log.Printf("sandbox preflight warning: %s", warning)
	}
	dockerConfig.Runtime = report.Runtime
	// The turn requests its files at the run limit. Docker kills it only after the hand-back window.
	runTimeout := dockerConfig.RunTimeout
	dockerConfig.RunTimeout += sandbox.StopGrace
	docker, err := sandbox.NewDocker(dockerConfig)
	if err != nil {
		return nil, nil, err
	}
	health := newSandboxHealth(func(ctx context.Context) error {
		if err := docker.Ping(ctx); err != nil {
			return err
		}
		_, err := admin.Health(ctx)
		return err
	}, time.Now)
	executor := &sandboxExecutor{workingNotes: report.WorkingNotes, ticketSteps: report.TicketSteps, agentVersions: report.AgentVersions, backend: dockerSandboxBackend{docker}, grants: admin, gatewayURL: s.Gateway.URL, maxRequests: s.Gateway.MaxRequests, maxBytes: s.Gateway.MaxBytes, runTimeout: runTimeout, stopGrace: sandbox.StopGrace, health: health}
	for adapter, login := range s.Logins {
		if executor.logins == nil {
			executor.logins = map[string][]string{}
		}
		executor.logins[adapter] = slices.Clone(login.Env)
	}
	return executor, docker, nil
}

// preflightRemoteSandbox checks the Docker host, the image and the model gateway. With lookOnly it changes nothing.
func preflightRemoteSandbox(ctx context.Context, config restserver.RemoteWorkerConfig, lookOnly bool) (sandbox.DockerConfig, sandbox.PreflightReport, *gateway.AdminClient, error) {
	s := config.Sandbox
	fail := func(err error) (sandbox.DockerConfig, sandbox.PreflightReport, *gateway.AdminClient, error) {
		return sandbox.DockerConfig{}, sandbox.PreflightReport{}, nil, err
	}
	secret, err := restserver.LoadGatewayAdminSecret(s.Gateway.AdminSecretFile)
	if err != nil {
		return fail(err)
	}
	admin, err := gateway.NewAdminClient(s.Gateway.AdminURL, secret)
	if err != nil {
		return fail(err)
	}
	dockerConfig, err := config.DockerConfig()
	if err != nil {
		return fail(err)
	}
	report, err := sandbox.Preflight(ctx, dockerConfig, sandbox.PreflightOptions{Runtime: s.Runtime, RequireGVisor: s.RequireGVisor, LookOnly: lookOnly, CheckGateway: func(ctx context.Context) error {
		_, err := admin.Health(ctx)
		return err
	}})
	if err != nil {
		return fail(err)
	}
	return dockerConfig, report, admin, nil
}

// run sends files into a new sandbox on the attempt's own network, with a
// gateway grant for this attempt only that carries apiKey, if any. With an
// operator login in spec, the grant opens only the gateway's tunnel, carries
// no key, and the sandbox gets the login's names. The grant is revoked and
// the network removed however the run ends, including a panic. The returned
// bundle lies under staging.
//
// With keep, a person's stop and the attempt's time limit give the run a short
// time to hand back its work, and the bundle is returned although ctx has ended.
func (e *sandboxExecutor) run(ctx context.Context, jobID string, generation int64, spec sandbox.JobSpec, apiKey string, files []sandbox.SourceFile, staging string, keep *keepOnStop) (sandbox.Bundle, sandbox.Result, error) {
	network, removeNetwork, err := e.backend.attemptNetwork(ctx, jobID, generation)
	if err != nil {
		return sandbox.Bundle{}, sandbox.Result{}, stoppedOr(ctx, fmt.Errorf("create sandbox network: %w", err))
	}
	defer func() {
		if err := removeNetwork(); err != nil {
			log.Printf("sandbox network for job %s not removed; the next Worker start removes it", jobID)
		}
	}()
	provider := gateway.Provider(spec.Provider)
	request := gateway.GrantRequest{JobID: jobID, Generation: generation, Providers: []gateway.Provider{provider}, TTLSeconds: int64((e.runTimeout + sandboxGrantSlack) / time.Second), MaxRequests: e.maxRequests, MaxRequestBytes: e.maxBytes}
	switch {
	case spec.LoginEnv != nil:
		request.Tunnel = true
	case apiKey != "":
		request.Keys = map[gateway.Provider]string{provider: apiKey}
	}
	grant, err := e.grants.Issue(ctx, request)
	if err != nil {
		// A grant the gateway made after the request timed out cannot be
		// revoked without its token; it expires within the run timeout.
		return sandbox.Bundle{}, sandbox.Result{}, stoppedOr(ctx, fmt.Errorf("issue gateway grant: %w", err))
	}
	defer func() {
		revokeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sandboxRevokeTimeout)
		defer cancel()
		if _, err := e.grants.Revoke(revokeCtx, grant.Token); err != nil {
			log.Printf("gateway grant for job %s not revoked; it expires on its own", jobID)
		}
	}()
	runCtx, asked := ctx, (<-chan struct{})(nil)
	if keep != nil {
		var release func()
		runCtx, asked, release = keep.split(ctx)
		defer release()
	}
	job := sandbox.Job{ID: jobID, Generation: generation, Gateway: sandbox.GatewayAccess{Network: network, URL: e.gatewayURL, Token: grant.Token}, LoginEnv: spec.LoginEnv}
	if len(spec.Checks) != 0 {
		job.CheckDeadline, _ = ctx.Deadline()
	}
	bundle, err := sandbox.RunStoppable(runCtx, asked, e.stopGrace, e.backend, job, files, staging)
	if err != nil {
		if keep != nil && ctx.Err() != nil && !stopRequested(ctx) && !interrupted(ctx) {
			// runCtx was canceled for ctx's end; only ctx's own error, such as a
			// timeout, says why. A stop's and an interrupt's lost work is kept.
			err = errors.New(err.Error())
		}
		return sandbox.Bundle{}, sandbox.Result{}, stoppedOr(ctx, fmt.Errorf("sandbox run: %w", err))
	}
	result, err := sandbox.ReadResult(bundle)
	if err != nil {
		_ = os.RemoveAll(bundle.Dir)
		if ctx.Err() != nil {
			err = stoppedOr(ctx, fmt.Errorf("%w: %w", sandbox.ErrWorkLost, err))
		}
		return sandbox.Bundle{}, sandbox.Result{}, err
	}
	return bundle, result, nil
}

// keepOnStop makes a person's stop, and a steer note's interrupt, keep what the agent did in the sandbox
// so far. A time limit asks for the work the same way. Without keepOnStop, each of them kills the container like any other end of the run.
type keepOnStop struct {
	// parent is the Worker's own context: its end kills a run that is still
	// handing back its work.
	parent context.Context
	// attempt is the attempt's context. A person's stop of it, and its time limit, hand the work back; any
	// other end kills the run, even one that is already handing its work back after an interrupt. Nil means
	// the context passed to split.
	attempt context.Context
	// confirmLease asks the Controller whether the attempt is still this
	// Worker's. Heartbeats end with the stop, so it is asked once more before
	// anything is written.
	confirmLease func() error
}

// split separates a person's stop, an interrupt or the time limit from every other end of ctx, which is the
// turn's: asked is closed by the first three, and the returned context ends with everything else.
func (k keepOnStop) split(ctx context.Context) (runCtx context.Context, asked <-chan struct{}, release func()) {
	runCtx, kill := context.WithCancel(context.WithoutCancel(ctx))
	stop := make(chan struct{})
	var once sync.Once
	askStop := func() { once.Do(func() { close(stop) }) }
	attempt := k.attempt
	if attempt == nil {
		attempt = ctx
	}
	turnEnded := context.AfterFunc(ctx, func() {
		if stopRequested(ctx) || interrupted(ctx) || timedOut(ctx) {
			askStop()
		} else {
			kill()
		}
	})
	attemptEnded := context.AfterFunc(attempt, func() {
		if stopRequested(attempt) || timedOut(attempt) {
			askStop()
		} else {
			kill()
		}
	})
	workerEnded := context.AfterFunc(k.parent, kill)
	return runCtx, stop, func() {
		turnEnded()
		attemptEnded()
		workerEnded()
		kill()
	}
}

// timedOut reports whether ctx ended because its time was up.
func timedOut(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.DeadlineExceeded)
}

// stoppedOr reports a canceled or timed-out attempt by its context's error,
// so a cancel the Controller asked for finishes the job as canceled.
func stoppedOr(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("sandbox attempt stopped: %w", errors.Join(ctxErr, err))
	}
	return err
}

// validate checks in a new sandbox that adapter reaches its model through the
// gateway with apiKey, or with its operator login. Only JobFile goes in.
func (e *sandboxExecutor) validate(ctx context.Context, adapter string, settings restapi.HarnessSettings, apiKey string) error {
	spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeValidate, Adapter: adapter, Provider: settings.Provider, Model: settings.Model, LoginEnv: e.login(adapter)}
	if !slices.Contains(sandbox.GatewayProviders(adapter), settings.Provider) {
		return harness.ValidationError{Reason: harness.ReasonUnknownProvider}
	}
	if loginProblem(spec.LoginEnv) != nil {
		return harness.ValidationError{Reason: harness.ReasonCredentialsUnavailable}
	}
	data, err := spec.Encode()
	if err != nil {
		return harness.ValidationError{Reason: harness.ReasonModelUnavailable}
	}
	ctx, stop := context.WithTimeout(ctx, sandboxValidateTimeout)
	defer stop()
	scratch, err := os.MkdirTemp("", "factory-sandbox-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	jobFile := filepath.Join(scratch, "job.json")
	if err := os.WriteFile(jobFile, data, 0o600); err != nil {
		return err
	}
	_, result, err := e.run(ctx, sandboxValidateJob+adapter, 0, spec, apiKey, []sandbox.SourceFile{{Name: sandbox.JobFile, Path: jobFile}}, scratch, nil)
	if err != nil {
		if ctx.Err() != nil {
			return harness.ValidationError{Reason: harness.ReasonTimeout}
		}
		return err
	}
	if result.Status.Outcome != sandbox.OutcomeSucceeded {
		return harness.ValidationError{Reason: validationReason(result.Status.Reason)}
	}
	return nil
}

// validationReason keeps a sandbox's failure reason only when it is one the
// Controller shows for a model check.
func validationReason(reason sandbox.Reason) string {
	switch reason := string(reason); reason {
	case harness.ReasonUnknownProvider, harness.ReasonCredentialsUnavailable, harness.ReasonAuthenticationRejected, harness.ReasonModelUnavailable, harness.ReasonProviderUnreachable, harness.ReasonQuotaExhausted, harness.ReasonTimeout:
		return reason
	}
	return harness.ReasonUnknown
}

// sandboxAgent is a sandboxed Worker's agent for one attempt. It stands where
// a native harness.Runner does, but runRemoteHarnessAttempt sends it and the
// checks into the sandbox together through runAttempt.
type sandboxAgent struct {
	noProof bool
	// review is set for an independent check: only its reply counts, whatever the sandbox returns.
	review                           bool
	executor                         *sandboxExecutor
	adapter, provider, model, apiKey string
	// keep is set for a run whose workspace the ticket's next run continues in.
	keep *keepOnStop
}

// Run refuses: a path that does not know the sandbox must not run the agent
// some other way.
func (sandboxAgent) Run(context.Context, harness.Task) (harness.Reply, error) {
	return harness.Reply{}, errors.New("a sandboxed agent runs only in its sandbox")
}

// runAttempt runs the agent once on task and then checks in a new sandbox, as one turn of sandboxTurns.
// The checks are the attempt's plan. See sandboxTurns.Run for what is kept and applied.
func (a sandboxAgent) runAttempt(ctx context.Context, jobID string, generation int64, task harness.Task, checks []sandbox.CheckSpec, outputDir string) (harness.Reply, []sandbox.CheckResult, error) {
	turns := &sandboxTurns{agent: a, jobID: jobID, generation: generation, checks: checks, outputDir: outputDir, attempt: ctx}
	reply, err := turns.Run(ctx, task)
	return reply, turns.checkResults, err
}

// sandboxPausedSentence tells a resumed agent why its prompt repeats the task and carries notes.
const sandboxPausedSentence = "You were paused so that the notes above could reach you. Your work so far is in the working folder, so continue from there."

// sandboxTurns runs the turns of one sandboxed attempt. Each turn is a new container with its own
// network and gateway grant, on the attempt's worktree and state. A turn can skip advisory checks
// only if the host and every turn so far confirmed a clean project.
//
// A turn that a steer note interrupts is stopped the way a person's stop is: its work and state are kept
// and the attempt goes on in a new turn. A person's stop and the attempt's end win over an interrupt.
type sandboxTurns struct {
	notebook            *sandbox.NoteReport
	checksOnly          bool
	mergePaths          []byte
	pullRequest, handIn bool
	agent               sandboxAgent
	jobID               string
	generation          int64
	checks              []sandbox.CheckSpec
	skipUnchanged       bool
	outputDir           string
	// attempt is the attempt's context. A turn's context ends with it, and also when a steer note
	// interrupts the turn.
	attempt context.Context
	// grants holds the attempt's budget from one turn to the next. The first
	// turn sets it.
	grants *attemptGrants
	// checkResults are the checks of the last turn, as far as they ran. A turn
	// that ended early proves nothing with them; they only say what was printed.
	checkResults []sandbox.CheckResult
}

// pausedPrompt is the prompt of a turn that resumes after steer notes: the original task, every note of
// the attempt, and why the agent was paused. It implements pausedRunner.
func (t *sandboxTurns) pausedPrompt(original string, notes []restjobs.PromptComment) string {
	return liveNotesPromptFallback(original, notes) + "\n\n" + sandboxPausedSentence
}

// Run runs one turn in a new container. An interrupted turn returns no error once its work is kept. A
// person's stop, the attempt's time limit, or a container that does not start returns an error; so does
// a stop whose work could not be kept, which wraps sandbox.ErrWorkLost.
//
// Reusable worktrees also keep unfinished changes, never a successful reply for them.
func (t *sandboxTurns) Run(ctx context.Context, turn harness.Task) (harness.Reply, error) {
	a := t.agent
	t.checkResults = nil
	spec := sandbox.JobSpec{Version: 1, Mode: sandbox.ModeAgent, Adapter: a.adapter, Provider: a.provider, Model: a.model, Prompt: turn.Prompt, FreshHistory: turn.FreshHistory, PullRequest: t.pullRequest, HandIn: t.pullRequest && t.handIn, NoProof: a.noProof, Review: a.review, TextOnly: turn.TextOnly, Resume: turn.Resume, ReplyLimit: turn.ReplyLimit, Checks: t.checks, LoginEnv: a.executor.login(a.adapter)}
	spec.Notebook = t.notebook != nil
	if t.checksOnly {
		spec.Mode = sandbox.ModeChecks
		spec.MergePaths = t.mergePaths
		spec.Prompt = ""
		spec.FreshHistory = ""
		spec.Resume = false
		spec.PullRequest = false
		spec.HandIn = false
	} else {
		spec.SkipUnchanged = t.skipUnchanged && !turn.TextOnly && (len(t.checks) == 0 || t.checks[0].Advisory)
	}
	if err := spec.Validate(); err != nil {
		return harness.Reply{}, err
	}
	if err := loginProblem(spec.LoginEnv); err != nil {
		return harness.Reply{}, err
	}
	scratch, err := os.MkdirTemp(t.outputDir, ".sandbox-")
	if err != nil {
		return harness.Reply{}, err
	}
	defer os.RemoveAll(scratch)
	var stateDir string
	if !t.checksOnly {
		stateDir = filepath.Join(turn.StateDir, sandboxStateDir)
	}
	var built []sandbox.SourceFile
	if a.review {
		review, err := restworker.ListReviewFiles(ctx, turn.WorkDir, scratch)
		if err != nil {
			return harness.Reply{}, stoppedOr(ctx, err)
		}
		built = review.Files
		spec.Prompt += missingFilesPrompt("Your folder cannot show these paths of the project. They are not missing from the work, so name in your proof what you could not check:", review.Missing)
		spec.Prompt += missingFilesPrompt("These paths held something else before the build, which Git in your folder cannot show. The work replaced or removed it, so do not take such a path for a new one:", review.MissingBefore)
	}
	snapshot, err := sandbox.BuildSnapshot(ctx, turn.WorkDir, spec, stateDir, scratch)
	if err != nil {
		return harness.Reply{}, stoppedOr(ctx, err)
	}
	snapshot.Files = append(snapshot.Files, built...)
	if turn.NotesDir != "" {
		notes, err := sandbox.TreeFiles(turn.NotesDir)
		if err != nil {
			if spec.Notebook {
				return harness.Reply{}, err
			}
			// The error can name a notebook, and notes are not worth the run.
			log.Printf("job %s: its project's notes could not be read, so the agent works without them", t.jobID)
		}
		for _, file := range notes {
			snapshot.Files = append(snapshot.Files, sandbox.SourceFile{Name: sandbox.JobNotesDir + "/" + file.Name, Path: file.Path})
		}
	}
	// A copy of the executor reports the container's start, which is when the turn's notes are delivered.
	executor := *a.executor
	executor.backend = startNotifier{sandboxBackend: a.executor.backend, started: turn.Started, usage: turn.Usage}
	if t.grants == nil {
		t.grants = &attemptGrants{gatewayGrants: a.executor.grants}
	}
	executor.grants = t.grants
	if executor.runTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, executor.runTimeout)
		defer cancel()
	}
	bundle, result, err := executor.run(ctx, t.jobID, t.generation, spec, a.apiKey, snapshot.Files, scratch, a.keep)
	if err != nil {
		if a.keep != nil {
			err = errors.Join(sandbox.ErrWorkLost, err)
		}
		return harness.Reply{}, err
	}
	if result.Status.Usage != nil {
		turn.Usage.Add(*result.Status.Usage)
	}
	expected := t.checks
	t.skipUnchanged = false
	if spec.SkipUnchanged && len(result.Checks) == 0 {
		hasPatch := slices.ContainsFunc(bundle.Files, func(file sandbox.File) bool {
			return file.Path == sandbox.PatchDeleted || strings.HasPrefix(file.Path, sandbox.PatchFilesDir+"/")
		})
		if !hasPatch {
			// An older helper may omit results based on the patch alone.
			// Keep the reply, but report unfinished checks without confirmation.
			expected = nil
			t.skipUnchanged = result.Status.ProjectUnchanged
		}
	}
	if ctx.Err() != nil {
		if checksMatchPlan(expected, result.Checks) {
			t.checkResults = result.Checks
		}
		return t.keepEndedTurn(ctx, bundle, result, turn, expected, snapshot.Files, stateDir, scratch)
	}
	if result.Status.Reason == sandbox.ReasonStopped {
		// Nobody asked for this stop: something ended the container.
		return harness.Reply{}, fmt.Errorf("%w: the sandbox was stopped from outside", sandbox.ErrWorkLost)
	}
	if result.Status.Outcome != sandbox.OutcomeSucceeded && a.keep != nil && !turn.TextOnly {
		failure := fmt.Errorf("%w: %w", errSandboxAgentFailed, harness.ValidationError{Reason: validationReason(result.Status.Reason)})
		if err := a.keepStopped(bundle, result, turn, t.checks, snapshot.Files, stateDir, t.outputDir, scratch); err != nil {
			failure = errors.Join(failure, sandbox.ErrWorkLost, err)
		}
		return harness.Reply{}, failure
	}
	if !turn.TextOnly {
		keepSandboxLogs(bundle, t.outputDir)
	}
	if !turn.TextOnly && !t.checksOnly && !a.review {
		if err := sandbox.ReplaceState(bundle, stateDir); err != nil {
			return harness.Reply{}, fmt.Errorf("keep sandboxed agent state: %w", err)
		}
		if result.Status.StateDropped && turn.HandInDir != "" {
			// Older helpers lost the hand-in with the state. Only mark it lost if none came back.
			if _, err := os.Lstat(turn.HandInDir); os.IsNotExist(err) {
				if err := os.WriteFile(turn.HandInDir, nil, 0o600); err != nil {
					return harness.Reply{}, fmt.Errorf("record the lost hand-in: %w", err)
				}
			}
		}
	}
	if result.Status.Outcome != sandbox.OutcomeSucceeded {
		return harness.Reply{}, fmt.Errorf("%w: %w", errSandboxAgentFailed, harness.ValidationError{Reason: validationReason(result.Status.Reason)})
	}
	if err := checkFinished(result, turn, expected); err != nil {
		return harness.Reply{}, errors.Join(sandbox.ErrWorkLost, err)
	}
	if t.checksOnly {
		t.checkResults = result.Checks
		return harness.Reply{}, nil
	}
	if spec.Notebook {
		*t.notebook, err = sandbox.ReadNoteReport(bundle)
		if err != nil {
			return harness.Reply{}, err
		}
		if err = os.Rename(filepath.Join(bundle.Dir, "notebook"), filepath.Join(turn.WorkDir, "notebook")); err != nil {
			return harness.Reply{}, err
		}
	}
	if turn.TextOnly || spec.Notebook || a.review {
		return harness.Reply{Text: result.Reply, Truncated: result.Status.ReplyTruncated}, nil
	}
	// A thread's later jobs reuse its worktree, which may hold ignored files
	// and leftovers the snapshot did not send; the patch must not replace them.
	if err := sandbox.CheckPatchSent(bundle, turn.WorkDir, snapshot.Files); err != nil {
		return harness.Reply{}, fmt.Errorf("%w: apply sandbox changes: %w", sandbox.ErrWorkLost, err)
	}
	if err := sandbox.ApplyPatch(bundle, turn.WorkDir); err != nil {
		return harness.Reply{}, fmt.Errorf("%w: apply sandbox changes: %w", sandbox.ErrWorkLost, err)
	}
	if err := rememberReturned(bundle, t.outputDir); err != nil {
		return harness.Reply{}, fmt.Errorf("%w: %w", sandbox.ErrWorkLost, err)
	}
	t.checkResults = result.Checks
	return harness.Reply{Text: result.Reply, Truncated: result.Status.ReplyTruncated}, nil
}

// missingFilesPrompt names the paths that the sandbox cannot show, so that a check does not count them as missing work.
func missingFilesPrompt(intro string, missing []sandbox.Skipped) string {
	if len(missing) == 0 {
		return ""
	}
	const most = 20
	var b strings.Builder
	b.WriteString("\n" + intro + "\n")
	for i, path := range missing {
		if i == most {
			fmt.Fprintf(&b, "- and %d more\n", len(missing)-most)
			break
		}
		fmt.Fprintf(&b, "- %q (%s)\n", path.Path, path.Reason)
	}
	return b.String()
}

// keepEndedTurn handles a turn whose run returned a result after its context ended. A person's stop keeps
// the work and ends the attempt, as does a time limit. An interrupt keeps the work and returns no error, so the attempt goes on
// in a new turn, unless the attempt itself has ended. Anything else ends the turn with an error and keeps
// nothing.
func (t *sandboxTurns) keepEndedTurn(ctx context.Context, bundle sandbox.Bundle, result sandbox.Result, turn harness.Task, expected []sandbox.CheckSpec, sent []sandbox.SourceFile, stateDir, scratch string) (harness.Reply, error) {
	stopped := stopRequested(t.attempt)
	paused := interrupted(ctx) && t.attempt.Err() == nil
	if t.agent.keep == nil || !(stopped || paused || timedOut(ctx) || timedOut(t.attempt)) {
		return harness.Reply{}, stoppedOr(ctx, errors.New("the run's result came too late"))
	}
	if err := t.agent.keepStopped(bundle, result, turn, expected, sent, stateDir, t.outputDir, scratch); err != nil {
		return harness.Reply{}, stoppedOr(ctx, fmt.Errorf("%w: %w", sandbox.ErrWorkLost, err))
	}
	if paused && !stopped && t.attempt.Err() == nil {
		return harness.Reply{}, nil
	}
	if t.attempt.Err() != nil {
		ctx = t.attempt
	}
	return harness.Reply{}, stoppedOr(ctx, nil)
}

// startNotifier reports when a run's container has started.
type startNotifier struct {
	sandboxBackend
	started func()
	// usage is the turn's.
	usage *harness.UsageLog
}

// Start starts the container and then calls started, if it is set and the start succeeded.
func (s startNotifier) Start(ctx context.Context, job sandbox.Job, snapshot io.Reader) (sandbox.Handle, error) {
	handle, err := s.sandboxBackend.Start(ctx, job, snapshot)
	if err != nil {
		// A stop can end the start just after the container got its job, so its agent may have run.
		s.usage.Add(harness.Usage{})
	} else if s.started != nil {
		s.started()
	}
	return handle, err
}

// checkFinished refuses a succeeded result that does not fit the job.
func checkFinished(result sandbox.Result, task harness.Task, checks []sandbox.CheckSpec) error {
	if len(result.Reply) > task.ReplyLimit {
		return fmt.Errorf("%w: reply exceeds the job's limit", sandbox.ErrMalformed)
	}
	if !checksMatchPlan(checks, result.Checks) {
		return fmt.Errorf("%w: check results do not match the plan", sandbox.ErrMalformed)
	}
	return nil
}

// keepStopped puts an unfinished run's changes in the worktree and its state in
// stateDir, for the ticket's next run. The result passes the same checks as a
// finished run's, and all of it is kept or none. An agent that finished just
// before the stop is kept too, but its result is not reported.
func (a sandboxAgent) keepStopped(bundle sandbox.Bundle, result sandbox.Result, task harness.Task, checks []sandbox.CheckSpec, sent []sandbox.SourceFile, stateDir, outputDir, scratch string) error {
	switch {
	case result.Status.Outcome == sandbox.OutcomeSucceeded:
		if err := checkFinished(result, task, checks); err != nil {
			return err
		}
	case result.Status.Reason != sandbox.ReasonStopped && result.Status.Reason != sandbox.ReasonAgentFailed && result.Status.Reason != harness.ReasonQuotaExhausted:
		return fmt.Errorf("the run ended with %s", result.Status.Reason)
	}
	if err := sandbox.CheckPatchSent(bundle, task.WorkDir, sent); err != nil {
		return err
	}
	if err := a.keep.confirmLease(); err != nil {
		return fmt.Errorf("the attempt's lease is not confirmed: %w", err)
	}
	keepSandboxLogs(bundle, outputDir)
	// First, because keeping the work is all or nothing. A name that then has no file does no harm.
	if err := rememberReturned(bundle, outputDir); err != nil {
		return err
	}
	return sandbox.KeepWork(bundle, task.WorkDir, stateDir, scratch)
}

// rememberReturned keeps which files the build returned, for the copy that an independent check gets.
func rememberReturned(bundle sandbox.Bundle, outputDir string) error {
	var names []string
	for _, file := range bundle.Files {
		if name, ok := strings.CutPrefix(file.Path, sandbox.PatchFilesDir+"/"); ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 || outputDir == "" {
		return nil
	}
	return restworker.RememberReturned(outputDir, names)
}

func checksMatchPlan(plan []sandbox.CheckSpec, results []sandbox.CheckResult) bool {
	if len(plan) != len(results) {
		return false
	}
	for i := range plan {
		if plan[i].Name != results[i].Name {
			return false
		}
	}
	return true
}

// keepSandboxLogs copies the run's logs into a new folder under outputDir,
// which stays on the Worker. A failed copy loses only the logs.
func keepSandboxLogs(bundle sandbox.Bundle, outputDir string) {
	dir, err := os.MkdirTemp(outputDir, "sandbox-logs-")
	if err != nil {
		log.Print("sandbox logs not kept")
		return
	}
	for _, file := range bundle.Files {
		if file.Kind != sandbox.KindLogs {
			continue
		}
		name := strings.TrimPrefix(file.Path, string(sandbox.KindLogs)+"/")
		target := filepath.Join(dir, filepath.FromSlash(name))
		data, err := os.ReadFile(filepath.Join(bundle.Dir, filepath.FromSlash(file.Path)))
		if err == nil {
			err = os.MkdirAll(filepath.Dir(target), 0o700)
		}
		if err == nil {
			err = os.WriteFile(target, data, 0o600)
		}
		if err != nil {
			log.Print("sandbox logs not kept")
			return
		}
	}
}

// warnSandboxSettings logs, once at start, the settings a sandboxed Worker
// ignores or that commonly fail in the sandbox, and each agent whose operator
// login the sandbox exposes to job code.
func warnSandboxSettings(config restserver.RemoteWorkerConfig) {
	var logins map[string]restserver.RemoteSandboxLogin
	if config.Sandbox != nil {
		logins = config.Sandbox.Logins
	}
	for _, profile := range config.HarnessProfiles {
		if profile.Adapter == "claude" && logins["claude"].Env == nil && claude.CredentialsReady(false) {
			log.Print("sandbox: the Worker's own Claude sign-in is ignored; save an Anthropic API key in Settings for sandboxed Claude Code")
			break
		}
	}
	gatewayKeys := false
	warned := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(config.HarnessProfiles)) {
		adapter := config.HarnessProfiles[name].Adapter
		if logins[adapter].Env == nil {
			gatewayKeys = true
		} else if !warned[adapter] {
			warned[adapter] = true
			log.Printf("sandbox: %s uses an operator login; job code in the sandbox can read it", nativeHarness{adapter: adapter}.name())
		}
	}
	if gatewayKeys && !config.RequireHarnessCredentials() {
		log.Print("sandbox: require_harness_credentials is off, so no API key saved in Settings reaches the gateway; the gateway's own key files must serve every model request")
	}
	if len(config.VerificationChecks) > 0 {
		log.Print("sandbox: verification_checks run in the sandbox image, which has no compilers or language toolchains beyond Node; a required check whose program is missing fails the job, so build an image with your toolchain from factory-sandbox-agent")
	}
}
