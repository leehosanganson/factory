package runtime

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/webresearch"
	restworker "github.com/leehosanganson/factory/internal/worker"
	restworkflow "github.com/leehosanganson/factory/internal/workflow"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

const remoteWorkerPollInterval = time.Second
const remoteWorkerHeartbeatInterval = 5 * time.Second
const remoteWorkerHTTPTimeout = 15 * time.Second

// remoteWorkerHeartbeatGrace is how long an attempt goes on without a
// confirmed heartbeat, such as while the Controller restarts. The Controller's
// lease lasts one minute, and it can start one claim request before the Worker
// counts. The rest leaves time to stop the agent before the lease ends.
const remoteWorkerHeartbeatGrace = time.Minute - remoteWorkerHTTPTimeout - 5*time.Second

// Leave room for private hand-in instructions, past tickets and the current ticket after a move.
const remoteWorkerResponseLimit = 800<<10 + restjobs.MaxPastTicketsBytes + restapi.MaxTicketHistoryBytes

type remoteWorkerClient struct {
	// harnessMu guards harnessRuns, which the control loop and claims share.
	harnessMu   sync.Mutex
	harnessRuns map[string]*harnessAgentRun
	modelLists  sync.WaitGroup
	baseURL     string
	delivery    atomic.Bool
	secretCheck atomic.Bool
	workerID    string
	bootID      string
	// checksPresetsRejected records that the Controller rejected checks_presets, so later claims omit it.
	checksPresetsRejected atomic.Bool
	// notebookSourcesRejected records that the Controller rejected notebook_sources, so later claims and syncs omit it.
	notebookSourcesRejected atomic.Bool
	codeTimesRejected       atomic.Int64
	repositories            []string
	threadSessions          bool
	secret                  string
	client                  *http.Client
	requireCredentials      bool
	publisher               restprovider.Publisher
	// providerToken authenticates published checks and is redacted from agent output.
	providerToken     string
	publicationConfig restserver.ProviderConfig
	// githubProjects advertises that this Worker clones connected projects.
	githubProjects bool
	// gitProjects advertises that this Worker copies public link projects.
	gitProjects bool
	// folderProjects advertises that this Worker has the projects folder mounted.
	folderProjects      bool
	research            func(context.Context, string) ([]webresearch.Page, error)
	webResearchRejected atomic.Bool
	replyJobsRejected   atomic.Bool
	// liveNotesRejected records that the Controller rejected live_notes, so later claims omit it.
	liveNotesRejected atomic.Bool
	// sandboxedRejected records that the Controller rejected sandboxed, so later claims omit it.
	sandboxedRejected atomic.Bool
	// projectNotesRejected records that the Controller rejected project_notes, so later claims omit it.
	projectNotesRejected atomic.Bool
	// formerWorkerIDs are the IDs this Worker had before, sent with each claim.
	formerWorkerIDs []string
	// formerWorkerIDsRejected records that the Controller rejected former_worker_ids, so later claims omit them.
	formerWorkerIDsRejected atomic.Bool
	// projectRepliesRejected records that the Controller rejected project_replies, so later claims omit it.
	projectRepliesRejected atomic.Bool
	// pastTicketsRejected is when the Controller rejected past_tickets, in Unix seconds, as agentBriefsRejected is for its field.
	pastTicketsRejected atomic.Int64
	// handInRejected is when the Controller rejected hand_in, in Unix seconds, as agentBriefsRejected is for its field.
	handInRejected atomic.Int64
	// agentBriefsRejected is when the Controller rejected agent_briefs, in Unix seconds. Claims omit it for
	// createdAgentsPause, and then ask again, so that agents get their instructions soon after the Controller is updated.
	agentBriefsRejected atomic.Int64
	// isolationRejected records that the Controller rejected isolation in an agent report, so later reports omit it.
	isolationRejected atomic.Bool
	// createdAgentsRejected is when the Controller rejected created_agents, in Unix seconds. Later reports omit it for
	// createdAgentsPause, and then ask again, because the Controller can be updated while the Worker runs.
	createdAgentsRejected atomic.Int64
	capabilitiesRejected  atomic.Int64
	// folderMu guards folderPublished, results stored in projects for the next folder sync.
	folderMu        sync.Mutex
	folderPublished []folderPublished
	// signIns are hidden in everything that is sent.
	signIns ownSignIns
	// sandbox runs every agent when the Worker's sandbox is on.
	sandbox *sandboxExecutor
	// host runs every agent and check in the host sandbox when it is on.
	host *hostsandbox.Sandbox
	// profile is the name and version of this Worker, as Linux/1.0.0.
	profile string
	// versions is nil where this Worker starts no agent to ask it.
	versions *agentVersions
}

// useHostSandbox makes every agent run and check in the host sandbox.
func (c *remoteWorkerClient) useHostSandbox(host *hostsandbox.Sandbox) {
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	c.host = host
	for _, run := range c.harnessRuns {
		run.native.host = host
	}
}

// useSandbox makes every agent run and check its model in the sandbox.
func (c *remoteWorkerClient) useSandbox(executor *sandboxExecutor) {
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	c.sandbox = executor
	warnings := newVersionWarnings(true)
	for _, run := range c.harnessRuns {
		run.native.sandbox = executor
		if version := executor.agentVersions[strings.TrimPrefix(run.native.adapter, "a2a-")]; version != "" {
			warnings.check(run.native.name(), version)
		}
	}
}

type remoteWorkerJob struct {
	Update         bool                     `json:"update,omitempty"`
	Comments       *restjobs.TicketComments `json:"ticket_comments,omitempty"`
	ThreadID       string                   `json:"thread_id,omitempty"`
	ThreadPosition int                      `json:"thread_position,omitempty"`
	ID             string                   `json:"id"`
	Request        struct {
		Repository      string `json:"repository"`
		Task            string `json:"task"`
		Issue           *int   `json:"issue,omitempty"`
		IssueProvenance *struct {
			Tracker          string `json:"tracker"`
			SourceRepository string `json:"source_repository"`
			IssueNumber      int    `json:"issue_number"`
			Version          string `json:"version"`
			URL              string `json:"url"`
			Title            string `json:"title"`
		} `json:"issue_provenance,omitempty"`
		Reply       bool     `json:"reply,omitempty"`
		NoPublish   bool     `json:"no_publish,omitempty"`
		Sources     []string `json:"sources,omitempty"`
		WebResearch bool     `json:"web_research,omitempty"`
	} `json:"request"`
}
type remoteWorkerAttempt struct {
	steps      *attemptSteps
	JobID      string `json:"job_id"`
	Generation int64  `json:"generation"`
	OwnerToken string `json:"owner_token"`
	WorkerID   string `json:"worker_id"`
	BootID     string `json:"boot_id"`
}
type remoteWorkerClaim struct {
	WorkingNotes  bool                              `json:"working_notes,omitempty"`
	PriorWork     *bool                             `json:"prior_work,omitempty"`
	Review        *restjobs.StepReview              `json:"review,omitempty"`
	Published     string                            `json:"published,omitempty"`
	AgentPrompt   string                            `json:"agent_prompt,omitempty"`
	TicketHistory string                            `json:"ticket_history,omitempty"`
	FreshCopy     bool                              `json:"fresh_copy,omitempty"`
	TicketStart   int                               `json:"ticket_start,omitempty"`
	MayRecreate   bool                              `json:"may_recreate,omitempty"`
	Harness       *restapi.WorkerHarnessReply       `json:"harness,omitempty"`
	Publication   *restjobs.RemotePublicationPolicy `json:"publication,omitempty"`
	GitHubProject *remoteWorkerGitHubProject        `json:"github_project,omitempty"`
	GitProject    *remoteWorkerGitLinkProject       `json:"git_project,omitempty"`
	FolderProject *remoteWorkerFolderProject        `json:"folder_project,omitempty"`
	// NotebookCombine is set by the Controller only for a combine job it admitted. It names the
	// result to combine, and the Worker prepares the helper files from it.
	NotebookCombine *remoteWorkerNotebookCombine `json:"notebook_combine,omitempty"`
	// NotebookFollowup identifies the job whose result a Check inspects or a follow-up reads as a patch.
	NotebookFollowup *remoteWorkerNotebookFollowup `json:"notebook_followup,omitempty"`
	// ChecksPreset is the project's check preset. An empty or unknown value means automatic.
	ChecksPreset string `json:"checks_preset,omitempty"`
	// ProjectNotes are the other notebooks of the job's project that the agent may read.
	ProjectNotes  []remoteWorkerNotebook `json:"project_notes,omitempty"`
	DatabaseNotes []remoteWorkerNotebook `json:"database_notes,omitempty"`
	noteClient    *remoteWorkerClient
	// PastTickets are the project's finished tickets that the agent may read, the newest first.
	PastTickets []remoteWorkerPastTicket `json:"past_tickets,omitempty"`
	// ProjectReply is set only for a reply whose agent gets its own copy of the project.
	ProjectReply *remoteWorkerProjectReply `json:"project_reply,omitempty"`
	ReturnFiles  bool                      `json:"return_files,omitempty"`
	HandInTasks  bool                      `json:"hand_in_tasks,omitempty"`
	HandInReport bool                      `json:"hand_in_report,omitempty"`
	// HandIn says that the agent may leave new notes and new tickets, which the finish carries.
	HandIn  bool                `json:"hand_in,omitempty"`
	Job     remoteWorkerJob     `json:"job"`
	Attempt remoteWorkerAttempt `json:"attempt"`
	// liveNotesAdapter is set on this Worker when the claimed agent can resume, so steer notes can reach it.
	liveNotesAdapter bool
	// liveNotesOffered is set on this Worker when its claim asked for live notes. The agent's program can be away for a
	// moment during an update, so a run that was already claimed must not ask again.
	liveNotesOffered bool
}
type remoteWorkerProjectReply struct {
	// ThreadID names the ticket whose earlier work the agent may see. It is empty when there is none to show.
	ThreadID string `json:"thread_id,omitempty"`
}
type remoteWorkerNotebook struct {
	Alias string `json:"alias"`
	Title string `json:"title"`
}

// remoteWorkerPastTicket is a finished ticket. Only its ID has a checked form; the texts are as they were written.
type remoteWorkerPastTicket struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Finished time.Time `json:"finished"`
	// Request is empty when the person the run is for sees only the title.
	Request string `json:"request,omitempty"`
	Answer  string `json:"answer,omitempty"`
}
type remoteWorkerAttemptRequest struct {
	Generation int64  `json:"generation"`
	OwnerToken string `json:"owner_token"`
	WorkerID   string `json:"worker_id"`
	BootID     string `json:"boot_id"`
}
type remoteWorkerEvidence struct {
	Failure          restjobs.Failure             `json:"failure,omitempty"`
	Isolation        string                       `json:"isolation,omitempty"`
	Usage            *restjobs.ModelUsage         `json:"usage,omitempty"`
	Reply            string                       `json:"reply,omitempty"`
	ReplyTruncated   bool                         `json:"reply_truncated,omitempty"`
	Checks           []restjobs.VerificationCheck `json:"checks"`
	Limitations      []string                     `json:"limitations"`
	Changes          []restjobs.ChangedFile       `json:"changes,omitempty"`
	ChangesTruncated bool                         `json:"changes_truncated,omitempty"`
	Notes            []restjobs.RunNote           `json:"notes,omitempty"`
	NotesLeftOut     map[string]int               `json:"notes_left_out,omitempty"`
	AwaitingAnswer   *restjobs.AwaitingAnswer     `json:"awaiting_answer,omitempty"`
	Report           *restjobs.AgentReport        `json:"report,omitempty"`
}
type remoteWorkerFinish struct {
	legacyNotSent bool
	remoteWorkerAttemptRequest
	Publication *restjobs.RemotePublicationResult `json:"publication,omitempty"`
	Status      restjobs.Status                   `json:"status"`
	Evidence    remoteWorkerEvidence              `json:"evidence"`
	HandIn      *restjobs.HandIn                  `json:"hand_in,omitempty"`
}

type remoteWorkerRetryableError struct{ err error }

type remoteWorkerCancellationPendingError struct{}

type remoteWorkerCancellationNotRequestedError struct{}

func (e remoteWorkerRetryableError) Error() string { return e.err.Error() }
func (e remoteWorkerRetryableError) Unwrap() error { return e.err }
func (remoteWorkerCancellationPendingError) Error() string {
	return "remote Worker success conflicts with a pending cancellation"
}
func (remoteWorkerCancellationNotRequestedError) Error() string {
	return "remote Worker cancellation was not requested"
}

var remoteWorkerTokenPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var remoteWorkerJobIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// remoteWorkerTransport shows the operator's certificate to a Controller entrance that asks for one, and trusts only the
// Controller's own certificate when the config names it. With neither it is nil, Go's shared default.
func remoteWorkerTransport(config restserver.RemoteWorkerConfig) (http.RoundTripper, error) {
	if config.ClientCertFile == "" && config.ServerCertificateFile == "" {
		return nil, nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if config.ServerCertificateFile != "" {
		certificate, err := restserver.LoadCertificate(config.ServerCertificateFile)
		if err != nil {
			return nil, fmt.Errorf("server_certificate_file: %w", err)
		}
		transport.TLSClientConfig = restserver.PinnedTLS(certificate)
	}
	if config.ClientCertFile != "" {
		certificate, err := restserver.LoadWorkerClientCertificate(config.ClientCertFile, config.ClientKeyFile)
		if err != nil {
			return nil, errors.New("client_cert_file and client_key_file must be a matching pair, and the key a private file of this account")
		}
		transport.TLSClientConfig.Certificates = []tls.Certificate{certificate}
	}
	return transport, nil
}

func newRemoteWorkerClient(config restserver.RemoteWorkerConfig, secret []byte) (*remoteWorkerClient, error) {
	if err := config.Validate(); err != nil {
		return nil, errors.New("remote Worker config is invalid")
	}
	if len(secret) < 32 {
		return nil, errors.New("remote Worker shared secret is unavailable")
	}
	parsed, err := url.Parse(config.ControllerBaseURL)
	if err != nil {
		return nil, errors.New("remote Worker Controller URL is invalid")
	}
	allowed := make(map[string]struct{})
	var threadSessions bool
	for _, profile := range config.HarnessProfiles {
		threadSessions = threadSessions || isNativeAdapter(profile.Adapter)
		for _, alias := range profile.Repositories {
			allowed[alias] = struct{}{}
		}
	}
	repositories := make([]string, 0, len(allowed))
	for alias := range allowed {
		repositories = append(repositories, alias)
	}
	sort.Strings(repositories)
	transport, err := remoteWorkerTransport(config)
	if err != nil {
		return nil, err
	}
	client := &remoteWorkerClient{baseURL: strings.TrimRight(parsed.String(), "/"), workerID: config.WorkerID, formerWorkerIDs: config.FormerWorkerIDs, repositories: repositories, threadSessions: threadSessions, harnessRuns: newHarnessRuns(configuredNativeHarnesses(config)), secret: string(secret), client: &http.Client{Transport: transport, Timeout: remoteWorkerHTTPTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	client.folderProjects = config.ProjectsFolder != ""
	if threadSessions && config.WebResearch.On() {
		researcher, err := webresearch.New(config.WebResearch, log.Default())
		if err != nil {
			return nil, err
		}
		client.research = researcher.Research
	}
	return client, nil
}

func (c *remoteWorkerClient) do(ctx context.Context, method, path string, body any, response any) (int, error) {
	if ctx == nil || c == nil || c.client == nil || c.secret == "" || !strings.HasPrefix(path, "/v1/worker/") || strings.Contains(path, "?") || strings.Contains(path, "#") {
		return 0, errors.New("remote Worker request is invalid")
	}
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			return 0, errors.New("encode remote Worker request")
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return 0, errors.New("build remote Worker request")
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	if path == "/v1/worker/harness" || path == "/v1/worker/claims" {
		req.Header.Set("Factory-Agent-Sessions", "1")
	}
	if path == "/v1/worker/claims" {
		req.Header.Set("Factory-No-Publish", "1")
		req.Header.Set("Factory-Agent-Prompt", "1")
		req.Header.Set("Factory-Return-Files", "1")
		req.Header.Set("Factory-Hand-In-Tasks", "1")
		req.Header.Set("Factory-Hand-In-Report", "1")
		req.Header.Set("Factory-Criteria", "2")
		req.Header.Set("Factory-Ticket-Tasks", "1")
		if c.offersTicketSteps() {
			req.Header.Set("Factory-Ticket-Steps", "1")
		}
		req.Header.Set("Factory-Delivery", "1")
		req.Header.Set("Factory-Continue-PR", "2")
		req.Header.Set("Factory-Move-PR", "1")
		req.Header.Set("Factory-Fresh-Copy", "1")
		req.Header.Set("Factory-Ticket-Start", "1")
		req.Header.Set("Factory-Ticket-Files", "1")
		req.Header.Set("Factory-Steps", "1")
		req.Header.Set("Factory-Secret-Check", "1")
		req.Header.Set("Factory-Database-Notes", "1")
		c.setRunFacts(req.Header)
		if c.offersWorkingNotes() {
			req.Header.Set("Factory-Working-Notes", "1")
			req.Header.Set("Factory-Notes-Hand-In", "1")
			req.Header.Set("Factory-Note-Sources", "1")
			if c.research != nil {
				req.Header.Set("Factory-Note-Research", "1")
			}
		} else if c.threadSessions {
			req.Header.Set("Factory-Working-Notes", "0")
		}
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.client.Do(req)
	if err != nil {
		return 0, remoteWorkerRetryableError{err: errors.New("remote Worker transport failed")}
	}
	defer res.Body.Close()
	if path == "/v1/worker/claims" && res.StatusCode < 300 {
		if claim, ok := response.(*remoteWorkerClaim); ok && res.Header.Get("Factory-Steps") == "1" {
			claim.Attempt.steps = &attemptSteps{changed: make(chan struct{}, 1)}
		}
		c.delivery.Store(res.Header.Get("Factory-Delivery") == "1")
		c.secretCheck.Store(c.delivery.Load() && res.Header.Get("Factory-Secret-Check") == "1")
	}
	limit := remoteWorkerResponseLimit
	if strings.HasSuffix(path, "/note-file") {
		// Base64 makes a piece a third longer.
		limit = max(limit, projectsfolder.SourceReadBytes/3*4+4<<10)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(limit)+1))
	if err != nil || len(data) > limit {
		return res.StatusCode, remoteWorkerRetryableError{err: errors.New("remote Worker response transport failed")}
	}
	if res.StatusCode >= 500 || res.StatusCode == http.StatusTooManyRequests {
		return res.StatusCode, remoteWorkerRetryableError{err: errors.New("remote Worker Controller is unavailable")}
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var responseError struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &responseError) == nil {
			switch responseError.Error.Code {
			case "cancellation_pending":
				return res.StatusCode, remoteWorkerCancellationPendingError{}
			case "cancellation_not_requested":
				return res.StatusCode, remoteWorkerCancellationNotRequestedError{}
			}
		}
		return res.StatusCode, errors.New("remote Worker Controller rejected request")
	}
	if response != nil && res.StatusCode != http.StatusNoContent {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if decoder.Decode(response) != nil || decoder.Decode(new(any)) != io.EOF {
			return res.StatusCode, errors.New("remote Worker response schema is invalid")
		}
	} else if response == nil && res.StatusCode != http.StatusNoContent && len(bytes.TrimSpace(data)) == 0 {
		return res.StatusCode, errors.New("remote Worker response schema is invalid")
	}
	return res.StatusCode, nil
}

// credentialReadiness reports whether any configured agent can run work. It
// is nil when this Worker does not require credential checks.
func (c *remoteWorkerClient) credentialReadiness() *bool {
	if !c.requireCredentials {
		return nil
	}
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	ready := false
	for _, run := range c.harnessRuns {
		ready = ready || (run.native.adapter == "" || run.native.programAvailable()) && c.runCredentialsReadyLocked(run)
	}
	return &ready
}

// executionReadiness is what the Worker tells the Controller with each claim
// and heartbeat: not ready while its sandbox is down, and otherwise its
// credential readiness.
func (c *remoteWorkerClient) executionReadiness() *bool {
	if c.sandbox != nil && !c.sandbox.healthy() {
		ready := false
		return &ready
	}
	return c.credentialReadiness()
}

// claimOffer is what a Worker says with a claim about its agents.
type claimOffer struct {
	ready                         *bool
	agents                        *[]string
	replies, projectReplies, live bool
}

func (c *remoteWorkerClient) newClaimOffer() claimOffer {
	return claimOffer{ready: c.executionReadiness(), agents: c.claimReadyAgents(), replies: c.offersReplies(), projectReplies: c.offersProjectReplies(), live: c.offersLiveNotes()}
}

// claimJob asks for a job. A retry of the same ID must carry the same offer: the Controller may have assigned a job
// already, and it hands that job out again only to a Worker that is ready.
func (c *remoteWorkerClient) claimJob(ctx context.Context, id string, offer claimOffer) (*remoteWorkerClaim, error) {
	var claim remoteWorkerClaim
	sendPresets := !c.checksPresetsRejected.Load()
	sendSources := c.folderProjects && !c.notebookSourcesRejected.Load()
	sendResearch := c.offersWebResearch()
	sendReplies := offer.replies
	liveSent := offer.live
	// Every agent of a Worker with the sandbox on runs in it; see useSandbox.
	sendSandboxed := c.sandbox != nil && !c.sandboxedRejected.Load()
	sendNotes := c.folderProjects && !c.projectNotesRejected.Load()
	sendProjectReplies := offer.projectReplies
	var former []string
	if !c.formerWorkerIDsRejected.Load() {
		former = c.formerWorkerIDs
	}
	// A Worker without named agents has no agent with a brief.
	sendBriefs := c.hasNativeRuns() && time.Since(time.Unix(c.agentBriefsRejected.Load(), 0)) >= createdAgentsPause
	sendHandIn := c.hasNativeRuns() && time.Since(time.Unix(c.handInRejected.Load(), 0)) >= createdAgentsPause
	// As for the briefs: such a Worker runs an agent that can read files.
	sendPast := c.hasNativeRuns() && time.Since(time.Unix(c.pastTicketsRejected.Load(), 0)) >= createdAgentsPause
	status, err := c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, liveSent, sendSandboxed, sendNotes, sendProjectReplies, former, sendBriefs, sendHandIn, sendPast, &claim)
	if err != nil && sendPast && status == http.StatusBadRequest {
		// The newest field goes first. A Controller that rejects an older one rejects this too, so no retry below
		// carries it.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, liveSent, sendSandboxed, sendNotes, sendProjectReplies, former, sendBriefs, sendHandIn, false, &claim)
		defer func() {
			if err == nil {
				c.pastTicketsRejected.Store(time.Now().Unix())
			}
		}()
	}
	if err != nil && sendHandIn && status == http.StatusBadRequest {
		// The next field, the same way.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, liveSent, sendSandboxed, sendNotes, sendProjectReplies, former, sendBriefs, false, false, &claim)
		defer func() {
			if err == nil {
				c.handInRejected.Store(time.Now().Unix())
			}
		}()
	}
	if err != nil && sendBriefs && status == http.StatusBadRequest {
		// The next field, the same way.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, liveSent, sendSandboxed, sendNotes, sendProjectReplies, former, false, false, false, &claim)
		defer func() {
			if err == nil {
				c.agentBriefsRejected.Store(time.Now().Unix())
			}
		}()
	}
	if err != nil && sendProjectReplies && status == http.StatusBadRequest {
		// The next field, the same way.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, liveSent, sendSandboxed, sendNotes, false, former, false, false, false, &claim)
		defer func() {
			if err == nil {
				c.projectRepliesRejected.Store(true)
			}
		}()
	}
	if err != nil && len(former) > 0 && status == http.StatusBadRequest {
		// The next field, the same way.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, liveSent, sendSandboxed, sendNotes, false, nil, false, false, false, &claim)
		defer func() {
			if err == nil {
				c.formerWorkerIDsRejected.Store(true)
			}
		}()
	}
	if err != nil && sendNotes && status == http.StatusBadRequest {
		// And the next.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, liveSent, sendSandboxed, false, false, nil, false, false, false, &claim)
		defer func() {
			if err == nil {
				c.projectNotesRejected.Store(true)
			}
		}()
	}
	if err != nil && sendSandboxed && status == http.StatusBadRequest {
		// And one more. Such a Controller cannot limit a project.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, liveSent, false, false, false, nil, false, false, false, &claim)
		defer func() {
			if err == nil {
				c.sandboxedRejected.Store(true)
			}
		}()
	}
	if err != nil && liveSent && status == http.StatusBadRequest {
		// An older Controller decodes claims strictly and rejects live_notes with a 400. Retry once
		// without it; only a successful retry shows that this field was the one rejected. liveSent stays
		// set, so a reply_jobs retry below still carries it: that is how a Controller refusing both is told apart.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, sendReplies, false, false, false, false, nil, false, false, false, &claim)
		if err == nil {
			c.liveNotesRejected.Store(true)
		}
	}
	if err != nil && sendReplies && status == http.StatusBadRequest {
		// Older Controllers reject unknown capability fields before claiming. Keep live notes in the
		// retry; if that is refused too, the Controller rejected live_notes and reply_jobs together, so
		// the retry without either field decides it and both refusals are remembered.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, false, liveSent, false, false, false, nil, false, false, false, &claim)
		if err == nil {
			c.replyJobsRejected.Store(true)
		} else if liveSent && status == http.StatusBadRequest {
			claim = remoteWorkerClaim{}
			status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, sendResearch, false, false, false, false, false, nil, false, false, false, &claim)
			if err == nil {
				c.replyJobsRejected.Store(true)
				c.liveNotesRejected.Store(true)
			}
		}
	}
	if err != nil && sendResearch && status == http.StatusBadRequest {
		// Keep sources available on Controllers that predate web research.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, sendSources, false, false, liveSent, false, false, false, nil, false, false, false, &claim)
		if err == nil {
			c.webResearchRejected.Store(true)
		}
	}
	if err != nil && sendSources && status == http.StatusBadRequest {
		// A Controller from before notebook sources rejects notebook_sources the same way. Retry once
		// without it; such a Controller never admits a hand-off with sources.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, sendPresets, false, false, false, liveSent, false, false, false, nil, false, false, false, &claim)
		if err == nil {
			c.notebookSourcesRejected.Store(true)
		}
	}
	if err != nil && sendPresets && status == http.StatusBadRequest {
		// An older Controller decodes claims strictly and rejects checks_presets with a 400 before
		// it makes any claim. Retry once without the field, and send no presets from now on.
		claim = remoteWorkerClaim{}
		status, err = c.postClaim(ctx, id, offer, false, false, false, false, false, false, false, false, nil, false, false, false, &claim)
		if err == nil {
			c.checksPresetsRejected.Store(true)
		}
	}
	if err != nil {
		return nil, err
	}
	if status == http.StatusNoContent {
		if claim.Job.ID != "" || claim.Attempt.OwnerToken != "" {
			return nil, errors.New("remote Worker empty claim response is invalid")
		}
		return nil, nil
	}
	claim.liveNotesOffered = offer.live && !c.liveNotesRejected.Load()
	return c.validateClaim(&claim)
}

func (c *remoteWorkerClient) offersWorkingNotes() bool {
	return c.threadSessions && (c.sandbox == nil || c.sandbox.workingNotes)
}

// offersTicketSteps reports whether this Worker can do both steps of a build and check. An older sandbox image cannot
// do the check, and a build without one would wait for ever.
func (c *remoteWorkerClient) offersTicketSteps() bool {
	return c.sandbox == nil || c.sandbox.ticketSteps
}

func (c *remoteWorkerClient) offersWebResearch() bool {
	return c.folderProjects && c.research != nil && !c.webResearchRejected.Load()
}

func (c *remoteWorkerClient) postClaim(ctx context.Context, id string, offer claimOffer, checksPresets, notebookSources, webResearch, replyJobs, liveNotes, sandboxed, projectNotes, projectReplies bool, former []string, agentBriefs, handIn, pastTickets bool, claim *remoteWorkerClaim) (int, error) {
	return c.do(ctx, http.MethodPost, "/v1/worker/claims", struct {
		ClaimID         string    `json:"claim_id"`
		WorkerID        string    `json:"worker_id"`
		BootID          string    `json:"boot_id"`
		Repositories    []string  `json:"repositories"`
		ThreadSessions  bool      `json:"thread_sessions,omitempty"`
		ExecutionReady  *bool     `json:"execution_ready,omitempty"`
		GitHubProjects  bool      `json:"github_projects,omitempty"`
		GitProjects     bool      `json:"git_projects,omitempty"`
		FolderProjects  bool      `json:"folder_projects,omitempty"`
		ReadyAgents     *[]string `json:"ready_agents,omitempty"`
		ChecksPresets   bool      `json:"checks_presets,omitempty"`
		NotebookSources bool      `json:"notebook_sources,omitempty"`
		WebResearch     bool      `json:"web_research,omitempty"`
		ReplyJobs       bool      `json:"reply_jobs,omitempty"`
		LiveNotes       bool      `json:"live_notes,omitempty"`
		Sandboxed       bool      `json:"sandboxed,omitempty"`
		ProjectNotes    bool      `json:"project_notes,omitempty"`
		ProjectReplies  bool      `json:"project_replies,omitempty"`
		FormerWorkerIDs []string  `json:"former_worker_ids,omitempty"`
		AgentBriefs     bool      `json:"agent_briefs,omitempty"`
		HandIn          bool      `json:"hand_in,omitempty"`
		PastTickets     bool      `json:"past_tickets,omitempty"`
	}{id, c.workerID, c.bootID, c.repositories, c.threadSessions, offer.ready, c.githubProjects, c.gitProjects, c.folderProjects, offer.agents, checksPresets, notebookSources, webResearch, replyJobs, liveNotes, sandboxed, projectNotes, projectReplies, former, agentBriefs, handIn, pastTickets}, claim)
}

// validateClaim checks a claim the Controller returned.
func (c *remoteWorkerClient) validateClaim(claim *remoteWorkerClaim) (*remoteWorkerClaim, error) {
	if !remoteWorkerJobIDPattern.MatchString(claim.Job.ID) || claim.Attempt.JobID != claim.Job.ID || claim.Attempt.Generation < 1 || claim.Attempt.WorkerID != c.workerID || claim.Attempt.BootID != c.bootID || !remoteWorkerTokenPattern.MatchString(claim.Attempt.OwnerToken) {
		return nil, errors.New("remote Worker claim is invalid")
	}
	if claim.WorkingNotes && (!c.offersWorkingNotes() || claim.FolderProject != nil || claim.GitHubProject != nil || claim.GitProject != nil || !projectsfolder.ValidName(claim.Job.Request.Repository)) {
		return nil, errors.New("invalid working notes claim")
	}
	if claim.FolderProject != nil {
		if !c.folderProjects || claim.GitHubProject != nil || claim.GitProject != nil || !projectsfolder.ValidName(claim.FolderProject.Alias) {
			return nil, errors.New("remote Worker folder claim is invalid")
		}
	}
	if combine := claim.NotebookCombine; combine != nil {
		if claim.FolderProject == nil || !remoteWorkerJobIDPattern.MatchString(combine.Result) || !validRemoteWorkerTask(combine.Request) {
			return nil, errors.New("remote Worker combine claim is invalid")
		}
	}
	if followup := claim.NotebookFollowup; followup != nil {
		if claim.FolderProject == nil && !claim.WorkingNotes || !remoteWorkerJobIDPattern.MatchString(followup.Previous) {
			return nil, errors.New("remote Worker follow-up claim is invalid")
		}
	}
	if slices.ContainsFunc(claim.ProjectNotes, func(notes remoteWorkerNotebook) bool {
		return !c.folderProjects || !projectsfolder.ValidName(notes.Alias)
	}) {
		return nil, errors.New("remote Worker project notes claim is invalid")
	}
	if len(claim.DatabaseNotes) > 0 {
		seen := map[string]bool{}
		for _, book := range claim.ProjectNotes {
			seen[book.Alias] = true
		}
		for _, book := range claim.DatabaseNotes {
			if !projectsfolder.ValidName(book.Alias) || seen[book.Alias] || book.Alias == claim.Job.Request.Repository {
				return nil, errors.New("invalid database notebook")
			}
			seen[book.Alias] = true
		}
		claim.noteClient = c
	}
	pastIDs := map[string]bool{}
	for _, ticket := range claim.PastTickets {
		if !pastTicketID.MatchString(ticket.ID) || pastIDs[ticket.ID] || len(pastIDs) == restjobs.MaxPastTickets {
			return nil, errors.New("remote Worker past tickets claim is invalid")
		}
		pastIDs[ticket.ID] = true
	}
	if reply := claim.ProjectReply; reply != nil {
		if !claim.Job.Request.Reply || reply.ThreadID != "" && !remoteWorkerJobIDPattern.MatchString(reply.ThreadID) {
			return nil, errors.New("remote Worker project reply claim is invalid")
		}
	}
	if p := claim.Publication; p != nil && *p != p.Destination() && (!p.ValidContinuation() || claim.Job.ThreadID == "" || claim.Job.ThreadPosition < 2) {
		return nil, errors.New("invalid pull request continuation")
	}
	if claim.Job.Request.NoPublish && (claim.Publication != nil || claim.Review != nil || claim.Job.Request.Reply || claim.WorkingNotes) {
		return nil, errors.New("invalid non-publishing claim")
	}
	if claim.Job.Request.Reply && claim.Publication != nil && claim.Publication.Provider != "" {
		return nil, errors.New("remote Worker reply claim must not publish")
	}
	start := claim.ticketStart(false)
	if claim.Review != nil && (start.Source() == restjobs.WaitForFiles || !c.offersTicketSteps() || claim.HandIn || claim.Publication != nil || claim.Job.Request.Reply || !remoteWorkerJobIDPattern.MatchString(claim.Job.ThreadID) || claim.Job.ThreadPosition < 1 || !start.PriorWork && *claim.Review != (restjobs.StepReview{})) {
		return nil, errors.New("invalid read-only check")
	}
	if p := claim.GitHubProject; claim.Job.Request.NoPublish && p != nil {
		if !c.githubProjects || p.Token != "" || p.Alias != claim.Job.Request.Repository || !remoteProjectAliasPattern.MatchString(p.Alias) || !restprovider.ValidRepository(p.Repository) || !validRemoteProjectBranch(p.BaseBranch) {
			return nil, errors.New("invalid read-only project")
		}
	} else if (claim.Job.Request.Reply || claim.Review != nil) && claim.GitHubProject != nil {
		// A reply reads the project with the claim's token and publishes nothing.
		if !c.githubProjects || !validRemoteWorkerGitHubProject(*claim.GitHubProject) || claim.GitHubProject.Alias != claim.Job.Request.Repository {
			return nil, errors.New("remote Worker project claim is invalid; attempt requires operator inspection")
		}
	} else if claim.GitHubProject != nil {
		// A connected project is cloned and published with the claim's own token,
		// so the startup provider and its policy do not apply.
		project, policy := claim.GitHubProject, claim.Publication
		if c.publicationConfig.Backend == restserver.ProviderBackendGitLab || !c.githubProjects || !validRemoteWorkerGitHubProject(*project) || project.Alias != claim.Job.Request.Repository || policy == nil || policy.Provider != "github" || policy.Repository != project.Repository || policy.BaseBranch != project.BaseBranch {
			return nil, errors.New("remote Worker project claim is invalid; attempt requires operator inspection")
		}
	} else if claim.GitProject != nil {
		// A link project is copied anonymously and never published, so the claim must carry no policy.
		if !c.gitProjects || !validRemoteWorkerGitLinkProject(*claim.GitProject) || claim.GitProject.Alias != claim.Job.Request.Repository || claim.Publication != nil && claim.Publication.Provider != "" {
			return nil, errors.New("remote Worker link project claim is invalid; attempt requires operator inspection")
		}
	} else if claim.Publication != nil && claim.Publication.Provider != "" && (c.publisher == nil || c.publicationConfig.RemotePublicationPolicy(claim.Job.Request.Repository) != claim.Publication.Destination()) {
		return nil, errors.New("remote Worker publication policy is unavailable or mismatched; attempt requires operator inspection")
	}
	return claim, nil
}

func remoteAttemptPath(jobID, action string) string {
	return "/v1/worker/attempts/" + jobID + "/" + action
}
func (c *remoteWorkerClient) heartbeat(ctx context.Context, attempt remoteWorkerAttempt) (bool, error) {
	var result struct {
		CancellationRequested *bool `json:"cancellation_requested"`
	}
	step := attempt.steps.take()
	status, err := c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "heartbeat"), struct {
		Step *heartbeatStep `json:"step,omitempty"`
		remoteWorkerAttemptRequest
		ExecutionReady *bool `json:"execution_ready,omitempty"`
	}{step, remoteWorkerAttemptRequest{attempt.Generation, attempt.OwnerToken, attempt.WorkerID, attempt.BootID}, c.executionReadiness()}, &result)
	if step != nil && status == http.StatusBadRequest {
		attempt.steps = nil
		return c.heartbeat(ctx, attempt)
	}
	if err != nil {
		return false, err
	}
	if result.CancellationRequested == nil {
		return false, errors.New("remote Worker heartbeat response is invalid")
	}
	return *result.CancellationRequested, nil
}
func (c *remoteWorkerClient) recordPublicationIntent(ctx context.Context, attempt remoteWorkerAttempt, commit string, change ...restprovider.Change) error {
	var text json.RawMessage
	if c.delivery.Load() && len(change) > 0 {
		text, _ = json.Marshal(change[0])
		if len(text) > 480<<10 {
			text = nil
		}
	}
	payload := struct {
		remoteWorkerAttemptRequest
		Commit      string          `json:"commit"`
		Description json.RawMessage `json:"description,omitempty"`
	}{remoteWorkerAttemptRequest{attempt.Generation, attempt.OwnerToken, attempt.WorkerID, attempt.BootID}, commit, text}
	for {
		requestCtx, cancel := context.WithTimeout(ctx, remoteWorkerHTTPTimeout)
		var response struct {
			Status string `json:"status"`
		}
		_, err := c.do(requestCtx, http.MethodPost, remoteAttemptPath(attempt.JobID, "provider-intent"), payload, &response)
		cancel()
		if err == nil {
			if response.Status != "recorded" {
				return errors.New("remote publication intent acknowledgement is invalid")
			}
			return nil
		}
		var retryable remoteWorkerRetryableError
		if !errors.As(err, &retryable) {
			return errors.New("remote publication intent was rejected")
		}
		if !waitRemoteWorkerRetry(ctx) {
			return ctx.Err()
		}
	}
}

// Retry once within the job deadline. Reuse the exact archive if only the upload failed.
func (c *remoteWorkerClient) saveDownload(ctx context.Context, attempt remoteWorkerAttempt, worktree, title string, info copyInfo) bool {
	var content []byte
	for range 2 {
		if ctx.Err() != nil {
			return false
		}
		if content == nil {
			var err error
			attemptInfo := info
			content, err = buildDownload(ctx, worktree, title, &attemptInfo)
			if err != nil {
				continue
			}
			info = attemptInfo
			if content == nil && !info.TooLarge && info.LeftOut == 0 {
				return false
			}
		}
		if c.recordDownload(ctx, attempt, content, info) == nil {
			return content != nil
		}
	}
	return false
}

// recordDownload sends the zip of the attempt's change to the Controller.
func (c *remoteWorkerClient) recordDownload(ctx context.Context, attempt remoteWorkerAttempt, content []byte, info copyInfo) error {
	payload := struct {
		remoteWorkerAttemptRequest
		Zip  []byte             `json:"zip,omitempty"`
		Copy *restjobs.WorkCopy `json:"copy,omitempty"`
	}{remoteWorkerAttemptRequest{attempt.Generation, attempt.OwnerToken, attempt.WorkerID, attempt.BootID}, content, nil}
	if c.delivery.Load() {
		payload.Copy = &restjobs.WorkCopy{LeftOut: info.LeftOut, TooLarge: info.TooLarge}
		if info.Commit != "" {
			payload.Copy.Base, payload.Copy.Commit = info.Base, info.Commit
		}
	} else if content == nil {
		return errDownloadTooLarge
	}
	// A zip of up to 8 MiB can take longer than an ordinary Worker call.
	requestCtx, cancel := context.WithTimeout(ctx, 4*remoteWorkerHTTPTimeout)
	defer cancel()
	var response struct {
		Status string `json:"status"`
	}
	if _, err := c.do(requestCtx, http.MethodPost, remoteAttemptPath(attempt.JobID, "download"), payload, &response); err != nil {
		return err
	}
	if response.Status != "recorded" {
		return errors.New("change download acknowledgement is invalid")
	}
	return nil
}

// Keep the negotiated shape for any retry after a lost response, even across Controller upgrades.
func (c *remoteWorkerClient) finish(ctx context.Context, attempt remoteWorkerAttempt, outcome *remoteWorkerFinish) error {
	status, err := c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	if err != nil && (status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge) && outcome.Evidence.Report != nil {
		// The Controller went back to a version without reports. The question stays.
		outcome.Evidence.Report = nil
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusBadRequest && outcome.Evidence.Failure == restjobs.FailureQuota {
		// An older Controller does not know this failure. It goes first, so everything it does know stays.
		outcome.Evidence.Failure = restjobs.FailureService
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && (status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge) && dropCheckSetup(&outcome.Evidence) {
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusBadRequest && slices.Contains(outcome.Evidence.Limitations, restjobs.LimitationNoProjectFilesChanged) {
		outcome.Evidence.Limitations = slices.DeleteFunc(slices.Clone(outcome.Evidence.Limitations), func(reason string) bool {
			return reason == restjobs.LimitationNoProjectFilesChanged
		})
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusBadRequest && outcome.Publication != nil && outcome.Publication.NotSent {
		// Without a saved intent, an older Controller accepts the original stop or failure.
		outcome.legacyNotSent = true
		outcome.Publication = &restjobs.RemotePublicationResult{}
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusConflict && outcome.legacyNotSent && outcome.Evidence.Failure != restjobs.FailurePushRefused {
		// With intent, the old protocol requires a failed refusal for a known non-write.
		outcome.Status = restjobs.StatusFailed
		outcome.Evidence.Failure = restjobs.FailurePushRefused
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && (status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge) && outcome.Evidence.Usage != nil {
		// Older Controllers reject unknown fields. Keep the rest of the result intact.
		outcome.Evidence.Usage = nil
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusBadRequest && (outcome.Evidence.Failure == restjobs.FailureNoFiles || outcome.Evidence.Failure == restjobs.FailureTicketIdentity) {
		outcome.Evidence.Failure = restjobs.FailureWorkspace
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusBadRequest && outcome.Evidence.Failure == restjobs.FailureWorkflowPermission {
		outcome.Evidence.Failure = restjobs.FailurePushRefused
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusBadRequest && !outcome.legacyNotSent && outcome.Evidence.Failure == restjobs.FailurePushRefused {
		// Older Controllers require uncertainty for every failed publication with intent.
		outcome.Evidence.Failure = restjobs.FailurePublish
		outcome.Publication = &restjobs.RemotePublicationResult{Uncertain: true}
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && (status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge) && outcome.HandIn != nil {
		// Only a Controller that went back to an older version since the claim rejects a hand-in. The run stands, and its
		// answer says what is missing. Drop it before older result fields.
		outcome.HandIn = nil
		outcome.Evidence.Reply = withHandInLost(outcome.Evidence.Reply)
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && (status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge) && len(outcome.Evidence.Notes) > 0 {
		// A Controller from before runs listed their notes rejects them. They go next.
		outcome.Evidence.Notes, outcome.Evidence.NotesLeftOut = nil, nil
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && (status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge) && dropCheckOutput(&outcome.Evidence) {
		// A Controller from before check output and times rejects them. They go before the older fields, so everything it does know stays.
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusBadRequest && outcome.Status == restjobs.StatusFailed && (outcome.Evidence.Failure != "" || outcome.Evidence.Reply != "") {
		// Older Controllers reject both failure codes and replies on failed runs.
		outcome.Evidence.Failure, outcome.Evidence.Reply, outcome.Evidence.ReplyTruncated = "", "", false
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if err != nil && status == http.StatusBadRequest && outcome.Evidence.Isolation != "" {
		// Older Controllers reject unknown evidence fields.
		outcome.Evidence.Isolation = ""
		status, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	if newer := []string{restjobs.LimitationSandboxUnavailable, restjobs.LimitationStoppedWorkNotKept, restjobs.LimitationWorkNotKept, restjobs.LimitationDownload, restjobs.LimitationNotePausedWorkNotKept}; err != nil && status == http.StatusBadRequest && slices.ContainsFunc(outcome.Evidence.Limitations, func(limitation string) bool { return slices.Contains(newer, limitation) }) {
		// A Controller from before these limitations rejects them. Retry once
		// without them: the job still ends the same, only the reason is lost.
		outcome.Evidence.Limitations = slices.DeleteFunc(slices.Clone(outcome.Evidence.Limitations), func(limitation string) bool {
			return slices.Contains(newer, limitation)
		})
		_, err = c.do(ctx, http.MethodPost, remoteAttemptPath(attempt.JobID, "finish"), outcome, nil)
	}
	return err
}

func dropCheckSetup(evidence *remoteWorkerEvidence) bool {
	if !slices.ContainsFunc(evidence.Checks, func(check restjobs.VerificationCheck) bool {
		return check.Setup != nil || check.Confirmed != nil
	}) {
		return false
	}
	evidence.Checks = slices.Clone(evidence.Checks)
	for index := range evidence.Checks {
		evidence.Checks[index].Setup, evidence.Checks[index].Confirmed = nil, nil
	}
	return true
}

// dropCheckOutput removes what the checks printed and how long they took. It reports whether there was any.
func dropCheckOutput(evidence *remoteWorkerEvidence) bool {
	checks := restjobs.ChecksWithoutOutput(evidence.Checks)
	for i := range checks {
		checks[i].DurationMS = 0
	}
	dropped := !slices.Equal(checks, evidence.Checks)
	evidence.Checks = checks
	return dropped
}

func retryRemoteFinish(ctx context.Context, client *remoteWorkerClient, attempt remoteWorkerAttempt, outcome remoteWorkerFinish) error {
	return retryRemoteFinishAfterStop(ctx, client, attempt, outcome, false)
}

var errRemoteFinishRejected = errors.New("remote Worker finish was rejected; assigned job remains inspectable")

func retryRemoteFinishAfterStop(ctx context.Context, client *remoteWorkerClient, attempt remoteWorkerAttempt, outcome remoteWorkerFinish, cooperativelyStopped bool) error {
	for {
		requestCtx, cancel := context.WithTimeout(ctx, remoteWorkerHTTPTimeout)
		err := client.finish(requestCtx, attempt, &outcome)
		cancel()
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var retryable remoteWorkerRetryableError
		if errors.As(err, &retryable) {
			if !waitRemoteWorkerRetry(ctx) {
				return ctx.Err()
			}
			continue
		}
		var cancellationNotRequested remoteWorkerCancellationNotRequestedError
		var cancellationPending remoteWorkerCancellationPendingError
		if errors.As(err, &cancellationPending) && cooperativelyStopped {
			requestCtx, cancel := context.WithTimeout(ctx, remoteWorkerHTTPTimeout)
			_, heartbeatErr := client.heartbeat(requestCtx, attempt)
			cancel()
			if heartbeatErr != nil {
				return errors.New("remote Worker heartbeat failed; assigned job remains inspectable")
			}
			// Keep the worker's original successful outcome. The Controller's
			// cancellation request does not authorize rewriting it as canceled.
			return errors.New("remote Worker success conflicts with cancellation; assigned job remains inspectable")
		}
		if errors.As(err, &cancellationNotRequested) && outcome.Status == restjobs.StatusCanceled && cooperativelyStopped {
			requestCtx, cancel := context.WithTimeout(ctx, remoteWorkerHTTPTimeout)
			requested, heartbeatErr := client.heartbeat(requestCtx, attempt)
			cancel()
			if heartbeatErr != nil {
				return errors.New("remote Worker heartbeat failed; assigned job remains inspectable")
			}
			if requested {
				continue
			}
		}
		return errRemoteFinishRejected
	}
}

// keyForNative returns the Controller's API key only for a provider the
// native agent's adapter can use; any other key is dropped.
func keyForNative(native nativeHarness, provider, apiKey string) string {
	if !native.takesKey(provider) {
		return ""
	}
	return apiKey
}

// claimReadyAgents lists the named native agents a claim may use. Workers
// without native agents send nothing, so Controllers keep the single-agent path.
// A native Worker with no ready agent sends an empty list, which the
// Controller reads as named agents, not as an old Worker.
func (c *remoteWorkerClient) claimReadyAgents() *[]string {
	if !c.hasNativeRuns() {
		return nil
	}
	ready := c.readyAgents()
	if ready == nil {
		ready = []string{}
	}
	return &ready
}

// selectClaimedHarness returns the profile a claim names, or the job's
// profile for a claim without a named agent. An agent an admin made runs one of
// the profiles under an ID of its own, so its claim names both.
func selectClaimedHarness(config restserver.RemoteWorkerConfig, claim remoteWorkerClaim, project bool) (string, restserver.RemoteHarnessConfig, error) {
	if claim.Harness != nil && claim.Harness.Agent != "" {
		// The ID names the agent's own folder on this computer, so it must not be a path.
		if !restjobs.ValidAgentName(claim.Harness.Agent) {
			return "", restserver.RemoteHarnessConfig{}, errors.New("claimed agent has an invalid ID")
		}
		name := cmp.Or(claim.Harness.Harness, claim.Harness.Agent)
		profile, ok := config.HarnessProfiles[name]
		if !ok || !isNativeAdapter(profile.Adapter) {
			return "", restserver.RemoteHarnessConfig{}, errors.New("claimed agent is not configured on this Worker")
		}
		if !project && !slices.Contains(profile.Repositories, claim.Job.Request.Repository) {
			return "", restserver.RemoteHarnessConfig{}, errors.New("claimed agent does not support the assigned repository")
		}
		return name, profile, nil
	}
	if project {
		return selectRemoteProjectHarness(config, claim.Job.ID)
	}
	return SelectRemoteHarness(config, claim.Job.ID, claim.Job.Request.Repository)
}

// SelectRemoteHarness maps a Job to one locally configured compatible profile.
func SelectRemoteHarness(config restserver.RemoteWorkerConfig, jobID, repository string) (string, restserver.RemoteHarnessConfig, error) {
	return selectRemoteHarness(config, jobID, "no local harness supports the assigned repository", func(profile restserver.RemoteHarnessConfig) bool {
		for _, alias := range profile.Repositories {
			if alias == repository {
				return true
			}
		}
		return false
	})
}

// selectRemoteProjectHarness chooses among the native harnesses for a connected
// project, which no static repository configuration names.
func selectRemoteProjectHarness(config restserver.RemoteWorkerConfig, jobID string) (string, restserver.RemoteHarnessConfig, error) {
	return selectRemoteHarness(config, jobID, "no local harness supports GitHub projects", func(profile restserver.RemoteHarnessConfig) bool {
		return isNativeAdapter(profile.Adapter)
	})
}

func selectRemoteHarness(config restserver.RemoteWorkerConfig, jobID, unavailable string, eligible func(restserver.RemoteHarnessConfig) bool) (string, restserver.RemoteHarnessConfig, error) {
	profiles := make([]string, 0, len(config.HarnessProfiles))
	for name, profile := range config.HarnessProfiles {
		if eligible(profile) {
			profiles = append(profiles, name)
		}
	}
	if len(profiles) == 0 {
		return "", restserver.RemoteHarnessConfig{}, errors.New(unavailable)
	}
	sort.Strings(profiles)
	digest := sha256.Sum256([]byte(jobID))
	var index uint64
	for _, value := range digest[:8] {
		index = index<<8 | uint64(value)
	}
	name := profiles[index%uint64(len(profiles))]
	return name, config.HarnessProfiles[name], nil
}

// RunRemoteWorker executes Controller-assigned jobs without local persistence.
// Each slot resolves its claim and finish retries before claiming more work.
func RunRemoteWorker(ctx context.Context, config restserver.RemoteWorkerConfig) error {
	return runRemoteWorker(ctx, config, false)
}

// CheckRemoteWorker checks startup without registering, syncing or claiming jobs.
func CheckRemoteWorker(ctx context.Context, config restserver.RemoteWorkerConfig) error {
	return runRemoteWorker(ctx, config, true)
}

func runRemoteWorker(ctx context.Context, config restserver.RemoteWorkerConfig, check bool) error {
	if ctx == nil {
		return errors.New("remote Worker context must not be nil")
	}
	if err := config.Validate(); err != nil {
		return fmt.Errorf("invalid remote Worker config: %w", err)
	}
	sandboxed := config.Sandbox != nil && config.Sandbox.Enabled
	var executor *sandboxExecutor
	var docker *sandbox.Docker
	if sandboxed {
		// The agents run in the sandbox image, so none is looked up here. The
		// Docker host and the gateway must be ready before any claim.
		var err error
		if executor, docker, err = startRemoteSandbox(ctx, config); err != nil {
			return fmt.Errorf("sandbox is not ready: %w", err)
		}
		warnSandboxSettings(config)
	}
	var host *hostsandbox.Sandbox
	if config.HostSandbox != nil && config.HostSandbox.Enabled {
		// Fail closed: if the confinement cannot start here, no agent or check runs.
		var err error
		if host, err = openHostSandbox(ctx, config); err != nil {
			return fmt.Errorf("host sandbox is not ready: %w", err)
		}
		if host.AbstractSocketsOpen() {
			log.Print("host sandbox: this Linux kernel cannot close abstract Unix sockets, so agents can reach the programs that listen on one; Linux 6.12 or later with Landlock closes them")
		}
	}
	if natives := configuredNativeHarnesses(config); len(natives) > 0 {
		if !sandboxed {
			var missing []string
			for _, name := range sortedNativeNames(natives) {
				native := natives[name]
				if !native.programAvailable() {
					missing = append(missing, fmt.Sprintf("%s (%s)", name, native.name()))
				}
			}
			if len(missing) == len(natives) {
				return fmt.Errorf("no agent program available: %s. %s", strings.Join(missing, ", "), installAgent)
			}
			for _, agent := range missing {
				log.Printf("agent %s is not ready: program not found. %s", agent, installAgent)
			}
		}
		lock, err := lockNativeWorker()
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	if docker != nil && !check {
		// After the lock, so a second Worker process on this host cannot
		// remove the containers of the one already running.
		if err := docker.Sweep(ctx); err != nil {
			return fmt.Errorf("sandbox is not ready: remove earlier sandboxes: %w", err)
		}
	}
	secret, err := restserver.LoadRemoteWorkerSecret(config.SharedSecretFile)
	if err != nil {
		return err
	}
	client, err := newRemoteWorkerClient(config, secret.Value())
	if err != nil {
		return err
	}
	defer func() {
		client.secret = ""
		if transport, ok := client.client.Transport.(*http.Transport); ok {
			transport.CloseIdleConnections()
		}
	}()
	client.requireCredentials = config.RequireHarnessCredentials()
	if executor != nil {
		client.useSandbox(executor)
	}
	if host != nil {
		client.useHostSandbox(host)
	}
	client.configureProjects(config)
	publisher, err := NewProviderPublisher(config.Provider)
	if err != nil {
		return err
	}
	client.publisher, client.providerToken = publisher, providerToken(config.Provider)
	if check {
		return nil
	}
	return runRemoteWorkerLoop(ctx, config, client)
}

// CheckHostSandbox runs the Worker startup probe without taking the running Worker's lock.
func CheckHostSandbox(ctx context.Context, config restserver.RemoteWorkerConfig) error {
	_, err := openHostSandbox(ctx, config)
	return err
}

// openHostSandbox opens the operator's host sandbox with everything of this Worker hidden.
func openHostSandbox(ctx context.Context, config restserver.RemoteWorkerConfig) (*hostsandbox.Sandbox, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	results, err := ServerResultsBase()
	if err != nil {
		return nil, err
	}
	var programs []string
	for _, profile := range config.HarnessProfiles {
		// A missing agent has no folder to probe. Each launch checks its mounts again.
		if _, err := agentPath(profile.Executable); err == nil {
			programs = append(programs, profile.Executable)
		}
	}
	return hostsandbox.Open(ctx, hostsandbox.Config{Home: home, ReadOnly: config.HostSandbox.ReadOnly, Protected: hostProtectedPaths(config, results), Programs: programs})
}

// hostProtectedPaths are the Worker's own files and folders that a host-sandboxed program must not see: its config, its
// secret files, its Claude and Pi folders, the projects folder, the repository checkouts, and the results folder that holds
// every job's worktree and Thread state. A job's own folders are mounted again inside the results folder,
// and Pi's sign-in file and list of AI servers inside its folder for a Pi agent.
func hostProtectedPaths(config restserver.RemoteWorkerConfig, results string) []string {
	paths := []string{config.SourcePath, config.SharedSecretFile, config.ClientKeyFile, config.Provider.TokenFile, config.ProjectsFolder, results, os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("PI_CODING_AGENT_DIR")}
	for _, root := range config.Repositories {
		paths = append(paths, root)
	}
	return slices.DeleteFunc(paths, func(path string) bool { return path == "" })
}

func runRemoteWorkerLoop(ctx context.Context, config restserver.RemoteWorkerConfig, client *remoteWorkerClient) error {
	bootID, err := ProcessBootIDWithReader(rand.Reader)
	if err != nil {
		return err
	}
	client.bootID = bootID
	controlCtx, stopControl := context.WithCancel(ctx)
	defer stopControl()
	if len(configuredNativeHarnesses(config)) > 0 {
		done := make(chan struct{})
		go func() { defer close(done); client.cleanTickets(controlCtx, config) }()
		defer func() { stopControl(); <-done }()
	}
	client.profile = workerProfile(config)
	if client.sandbox == nil && client.hasNativeRuns() {
		client.versions = newAgentVersions(client.agentPrograms(), func(ctx context.Context, path string) (string, error) {
			return programVersion(ctx, client.host, path)
		})
		done := make(chan struct{})
		go func() { defer close(done); client.versions.run(controlCtx) }()
		defer func() { stopControl(); <-done }()
	}
	if config.ProjectsFolder != "" {
		go runFolderSync(controlCtx, config, client)
		go runNotebookSync(controlCtx, config, client)
	}
	// A Worker with named agents always reports them, so the Controller can
	// offer them for @mentions and named Jobs; only credential checks are optional.
	if config.RequireHarnessCredentials() || client.hasNativeRuns() {
		go client.runHarnessControl(controlCtx)
	}
	if config.MaxConcurrentJobs <= 1 {
		return runRemoteWorkerSlot(ctx, ctx, config, client)
	}

	claimsCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var slots sync.WaitGroup
	for range config.MaxConcurrentJobs {
		slots.Go(func() {
			if err := runRemoteWorkerSlot(ctx, claimsCtx, config, client); err != nil {
				stop(err)
			}
		})
	}
	slots.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return context.Cause(claimsCtx)
}

func runRemoteWorkerSlot(ctx, claimsCtx context.Context, config restserver.RemoteWorkerConfig, client *remoteWorkerClient) error {
	for claimsCtx.Err() == nil {
		// Give one pending delivery a turn between ordinary jobs, even under load.
		if client.delivery.Load() {
			client.takeDelivery(ctx, config)
		}
		claimID, err := newRemoteClaimID(rand.Reader)
		if err != nil {
			return err
		}
		offer := client.newClaimOffer()
		var claim *remoteWorkerClaim
		for claimsCtx.Err() == nil {
			// Let a sent claim resolve: the Controller may already have assigned a job.
			requestCtx, cancel := context.WithTimeout(ctx, remoteWorkerHTTPTimeout)
			claim, err = client.claimJob(requestCtx, claimID, offer)
			cancel()
			if err == nil {
				break
			}
			var retryable remoteWorkerRetryableError
			if !errors.As(err, &retryable) {
				return err
			}
			if !waitRemoteWorkerRetry(claimsCtx) {
				return nil
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		if claim == nil {

			if !waitRemoteWorkerPoll(claimsCtx) {
				return nil
			}
			continue
		}
		if err := runRemoteWorkerAttempt(ctx, config, client, *claim); err != nil && ctx.Err() == nil {
			return err
		}
	}
	return nil
}

func finishRemoteWorkerFailure(ctx context.Context, cancel context.CancelFunc, heartbeat <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, failure restjobs.Failure) error {
	cancel()
	heartbeatResult := <-heartbeat
	if ctx.Err() != nil {
		return nil
	}
	if heartbeatResult.err != nil {
		return errors.New("remote Worker heartbeat failed; assigned job remains inspectable")
	}
	status := restjobs.StatusFailed
	if heartbeatResult.cancellationRequested {
		failure = ""
		status = restjobs.StatusCanceled
	}
	evidence := restjobs.VerificationEvidence{Checks: make([]restjobs.VerificationCheck, len(config.VerificationChecks)), Limitations: []string{restjobs.LimitationAgentNotVerdict}}
	if len(evidence.Checks) == 0 {
		evidence.Limitations = append(evidence.Limitations, restjobs.LimitationNoChecksConfigured)
	}
	for index := range evidence.Checks {
		evidence.Checks[index] = restjobs.VerificationCheck{Name: fmt.Sprintf("check-%02d", index+1), Outcome: restjobs.VerificationNotCompleted, Description: checkDescription(config.VerificationChecks[index])}
	}
	outcome := remoteWorkerFinish{remoteWorkerAttemptRequest: remoteWorkerAttemptRequest{claim.Attempt.Generation, claim.Attempt.OwnerToken, claim.Attempt.WorkerID, claim.Attempt.BootID}, Status: status, Evidence: remoteWorkerEvidence{Failure: failure, Checks: evidence.Checks, Limitations: evidence.Limitations}}
	if err := retryRemoteFinish(ctx, client, claim.Attempt, outcome); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

func validRemoteWorkerTask(task string) bool {
	if strings.TrimSpace(task) == "" || len(task) > 256<<10 || !utf8.ValidString(task) {
		return false
	}
	for _, r := range task {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

func cloneRemoteEvidence(value restjobs.VerificationEvidence) restjobs.VerificationEvidence {
	checks := make([]restjobs.VerificationCheck, len(value.Checks))
	copy(checks, value.Checks)
	limitations := make([]string, len(value.Limitations))
	copy(limitations, value.Limitations)
	value.Checks, value.Limitations = checks, limitations
	value.Notes = slices.Clone(value.Notes)
	value.NotesLeftOut = maps.Clone(value.NotesLeftOut)
	return value
}

func newRemoteClaimID(reader io.Reader) (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(reader, b[:]); err != nil {
		return "", errors.New("generate remote Worker claim ID")
	}
	return hex.EncodeToString(b[:]), nil
}
func waitRemoteWorkerRetry(ctx context.Context) bool {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func waitRemoteWorkerPoll(ctx context.Context) bool {
	timer := time.NewTimer(remoteWorkerPollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type remoteHeartbeatResult struct {
	cancellationRequested bool
	err                   error
}

// errStopRequested is why an attempt's context ends when the Controller asks
// for a stop. Every other end, such as a lost lease or a timeout, has another
// cause.
var errStopRequested = errors.New("stop requested")

// stopRequested reports whether ctx ended because the Controller asked for it.
func stopRequested(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), errStopRequested)
}

// monitorRemoteAttempt renews the attempt's lease until ctx ends. A Controller
// that cannot be reached is asked again until grace has passed since the last
// confirmed heartbeat; a refusal ends the attempt at once.
func monitorRemoteAttempt(ctx context.Context, cancel context.CancelCauseFunc, client *remoteWorkerClient, attempt remoteWorkerAttempt, interval, grace time.Duration) <-chan remoteHeartbeatResult {
	done := make(chan remoteHeartbeatResult, 1)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		deadline := time.Now().Add(grace)
		var lastExtra time.Time
		for {
			client.ownSignInValues() // an agent can renew its sign-in more than once in a run
			sent := time.Now()
			requestCtx, stopRequest := context.WithTimeout(ctx, min(remoteWorkerHTTPTimeout, time.Until(deadline)))
			requested, err := client.heartbeat(requestCtx, attempt)
			stopRequest()
			if err != nil {
				var retryable remoteWorkerRetryableError
				if errors.As(err, &retryable) && time.Until(deadline) > remoteWorkerPollInterval && waitRemoteWorkerRetry(ctx) {
					continue
				}
				if ctx.Err() != nil {
					done <- remoteHeartbeatResult{}
					return
				}
				cancel(err)
				done <- remoteHeartbeatResult{err: err}
				return
			}
			deadline = sent.Add(grace)
			if requested {
				cancel(errStopRequested)
				done <- remoteHeartbeatResult{cancellationRequested: true}
				return
			}
			var changed <-chan struct{}
			if attempt.steps != nil && time.Since(lastExtra) >= 5*time.Second {
				changed = attempt.steps.changed
			}
			select {
			case <-ctx.Done():
				done <- remoteHeartbeatResult{}
				return
			case <-ticker.C:
			case <-changed:
				lastExtra = time.Now()
			}
		}
	}()
	return done
}

func (c *remoteWorkerClient) claimRunner(profile restserver.RemoteHarnessConfig, claim remoteWorkerClaim) harness.Runner {
	settings, apiKey := restapi.HarnessSettings{}, ""
	if claim.Harness != nil {
		settings, apiKey = claim.Harness.HarnessSettings, claim.Harness.APIKey
	}
	native := nativeHarness{adapter: profile.Adapter, executable: profile.Executable, sandbox: c.sandbox, host: c.host}
	if claim.Review != nil && c.host != nil {
		native.host = c.host.ReadOnlyWorktree()
	}
	return native.runner(settings, keyForNative(native, settings.Provider, apiKey))
}

// bringsProject reports whether the claim names a project that this Worker does not have in its config.
func (claim remoteWorkerClaim) bringsProject() bool {
	return claim.WorkingNotes || claim.GitHubProject != nil || claim.GitProject != nil || claim.FolderProject != nil
}

func (claim remoteWorkerClaim) ticketStart(notebook bool) restjobs.TicketStart {
	prior := claim.PriorWork
	if prior == nil {
		// Older Controllers used thread_position as a checkout hint.
		prior = new(claim.Job.ThreadPosition > 1)
	}
	start := restjobs.TicketStart{PriorWork: *prior, Review: claim.Review, Fresh: claim.FreshCopy}
	switch {
	case notebook:
		start.Project = restjobs.NotesProject
	case claim.FolderProject != nil:
		start.Project = restjobs.FolderProject
	case claim.GitProject != nil:
		start.Project = restjobs.GitLinkProject
	case claim.GitHubProject != nil:
		start.Project = restjobs.GitHubProject
	}
	return start
}

// prepareClaimedProject returns the repository that the job's workspace is copied from, up to date.
func prepareClaimedProject(ctx context.Context, config restserver.RemoteWorkerConfig, claim remoteWorkerClaim) (string, error) {
	root, ok := config.Repositories[claim.Job.Request.Repository]
	var err error
	switch {
	case claim.GitHubProject != nil:
		root, err = prepareRemoteProject(ctx, *claim.GitHubProject)
	case claim.GitProject != nil:
		root, err = prepareGitLinkProject(ctx, *claim.GitProject)
	case claim.FolderProject != nil:
		root, err = prepareFolderProject(ctx, config.ProjectsFolder, claim.FolderProject.Alias)
	case !ok:
		err = errors.New("claimed project is not configured on this Worker")
	}
	if err != nil {
		return "", err
	}
	return root, (restserver.Config{Repositories: map[string]string{claim.Job.Request.Repository: root}}).ValidateRepositoryRoots()
}

func runRemoteWorkerAttempt(parent context.Context, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim) error {
	jobCtx, cancelCause := context.WithCancelCause(parent)
	cancel := func() { cancelCause(nil) }
	defer cancel()
	heartbeatDone := monitorRemoteAttempt(jobCtx, cancelCause, client, claim.Attempt, remoteWorkerHeartbeatInterval, remoteWorkerHeartbeatGrace)
	project := claim.GitHubProject
	if project != nil {
		// Drop the token from this attempt's claim once the attempt returns.
		defer func() { project.Token = "" }()
	}
	if claim.Review != nil {
		claim.ProjectReply = &remoteWorkerProjectReply{ThreadID: claim.Job.ThreadID}
	}
	if !claim.WorkingNotes && (claim.Job.Request.Reply || claim.Review != nil) {
		return runRemoteReplyAttempt(parent, jobCtx, cancel, heartbeatDone, config, client, claim)
	}
	folder := claim.FolderProject != nil
	profileName, profile, err := selectClaimedHarness(config, claim, claim.bringsProject())
	if err != nil || (claim.bringsProject() || client.sandbox != nil || client.host != nil) && !isNativeAdapter(profile.Adapter) {
		return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, restjobs.FailureStart)
	}
	var root string
	if claim.Publication != nil && claim.Publication.Moved && !isNativeAdapter(profile.Adapter) {
		return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, restjobs.FailureStart)
	}
	// Native continuations get their source from the review, not the base branch.
	if project != nil && claim.Job.Request.NoPublish {
		dir, err := os.MkdirTemp("", "factory-read-")
		if err != nil {
			return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, restjobs.FailureWorkspace)
		}
		defer os.RemoveAll(dir)
		root = filepath.Join(dir, "project")
		timeout, _ := time.ParseDuration(config.Limits.JobTimeout)
		checkout, stop := context.WithTimeout(jobCtx, timeout)
		err = client.cloneForReading(checkout, claim, root)
		stop()
		if err != nil {
			failure := restjobs.FailureWorkspace
			if errors.Is(err, context.DeadlineExceeded) {
				failure = restjobs.FailureCheckoutTimeout
			}
			return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, failure)
		}
	} else if !claim.WorkingNotes && (claim.Publication == nil || claim.Publication.PullNumber == 0 || !isNativeAdapter(profile.Adapter)) {
		if root, err = prepareClaimedProject(jobCtx, config, claim); err != nil {
			return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, restjobs.FailureWorkspace)
		}
	}
	publisher := client.publisher
	if claim.Job.Request.NoPublish {
		publisher = nil
	} else if project != nil {
		publisher = projectPublisher(*project)
	} else if claim.bringsProject() {
		// A link project's result is a download, and a folder project's is stored in the project itself.
		publisher = nil
	}
	if !validRemoteWorkerTask(claim.Job.Request.Task) {
		return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, restjobs.FailureUnknown)
	}
	resultsBase, err := ServerResultsBase()
	if err != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, restjobs.FailureWorkspace)
	}
	if isNativeAdapter(profile.Adapter) {
		if claim.WorkingNotes {
			return runWorkingNotes(parent, jobCtx, cancel, heartbeatDone, config, client, claim, client.claimRunner(profile, claim), resultsBase)
		}
		attemptConfig := config
		if project != nil {
			// Project commits belong to the person who connected GitHub, not to the Worker operator.
			attemptConfig.CommitName, attemptConfig.CommitEmail = project.CommitName, project.CommitEmail
		}
		if folder {
			// Result commits in a projects folder are Factory's, not a person's.
			attemptConfig.CommitName, attemptConfig.CommitEmail = folderCommitName, folderCommitEmail
		}
		// A Worker with one native agent keeps its state where it always was; with several, each agent gets its own
		// directory. An agent an admin made always does, because others can run the same profile.
		stateAgent := ""
		if len(configuredNativeHarnesses(config)) > 1 {
			stateAgent = profileName
		}
		if claim.Harness != nil && claim.Harness.Harness != "" {
			stateAgent = claim.Harness.Agent
			// Keep the original folder for existing tickets. Each move, even back to the same harness, starts fresh.
			if claim.Harness.SessionRevision != 0 {
				stateAgent = fmt.Sprintf("%s.%d", stateAgent, claim.Harness.SessionRevision)
			}
		}
		claim.liveNotesAdapter = harness.SupportsLiveNotes(profile.Adapter)
		return runRemoteHarnessAttempt(parent, jobCtx, cancel, heartbeatDone, attemptConfig, client, claim, client.claimRunner(profile, claim), root, resultsBase, publisher, stateAgent)
	}
	workspace, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: filepath.Join(resultsBase, AliasDirectory(claim.Job.Request.Repository), "results")})
	if err != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, restjobs.FailureWorkspace)
	}
	serverConfig := restserver.DefaultConfig()
	serverConfig.Repositories = map[string]string{claim.Job.Request.Repository: root}
	serverConfig.Harness = restserver.HarnessConfig{Executable: profile.Executable, Args: append([]string(nil), profile.Args...)}
	serverConfig.VerificationChecks = CloneVerificationChecks(config.VerificationChecks)
	serverConfig.Limits.JobTimeout = config.Limits.JobTimeout
	serverConfig.Limits.HarnessOutput = config.Limits.HarnessOutputBytes
	workflowConfig := restworkflow.DefaultConfig()
	workflowConfig.AutoPublish = false
	workflowConfig.WorktreeParent = ""
	workflowConfig.PipelineChecks = CloneVerificationChecks(config.VerificationChecks)
	redact := func(text string) string { return redactAttemptSecrets(text, client, claim) }
	var evidenceMu sync.Mutex
	evidence := restjobs.VerificationEvidence{}
	executor, err := restworker.NewFactoryExecutorContext(jobCtx, restworker.FactoryExecutorConfig{Server: serverConfig, Workflow: workflowConfig, Workspaces: map[string]restworker.WorkspaceManager{claim.Job.Request.Repository: workspace}, RecordVerificationEvidence: func(_ restjobs.AttemptHandle, value restjobs.VerificationEvidence) error {
		evidenceMu.Lock()
		defer evidenceMu.Unlock()
		evidence = cloneRemoteEvidence(value)
		return nil
	}, RedactCheckOutput: redact, ProjectChecks: projectChecks(config.AutoChecksEnabled(), func(string) (string, error) { return claim.ChecksPreset, nil }, filepath.Join(resultsBase, "check-cache"), redact)})
	if err != nil {
		return finishRemoteWorkerFailure(parent, cancel, heartbeatDone, config, client, claim, restjobs.FailureStart)
	}
	jobRequest := restjobs.Request{Repository: claim.Job.Request.Repository, Task: claim.Job.Request.Task, Issue: claim.Job.Request.Issue}
	if provenance := claim.Job.Request.IssueProvenance; provenance != nil {
		jobRequest.IssueProvenance = &restjobs.IssueProvenance{Tracker: provenance.Tracker, SourceRepository: provenance.SourceRepository, IssueNumber: provenance.IssueNumber, Version: provenance.Version, URL: provenance.URL, Title: provenance.Title}
	}
	job := restjobs.Snapshot{ID: claim.Job.ID, Request: jobRequest, Comments: claim.Job.Comments, AgentPrompt: claim.AgentPrompt}
	attemptHandle := restjobs.AttemptHandle{JobID: claim.Attempt.JobID, Generation: claim.Attempt.Generation, OwnerToken: claim.Attempt.OwnerToken, WorkerID: claim.Attempt.WorkerID, BootID: claim.Attempt.BootID}
	result := executor.Execute(jobCtx, job, attemptHandle)
	if result.Err == nil && executor.Complete(jobCtx, job, attemptHandle, result) != nil {
		result.Err = errors.New("remote Worker completion failed")
	}
	evidenceMu.Lock()
	observed := cloneRemoteEvidence(evidence)
	evidenceMu.Unlock()
	return finishRemoteExecution(parent, cancel, heartbeatDone, config, client, claim, observed, result.Err)
}

func finishRemoteExecution(parent context.Context, cancel context.CancelFunc, heartbeatDone <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, evidence restjobs.VerificationEvidence, executionErr error) error {
	return finishRemoteExecutionWithPublication(parent, cancel, heartbeatDone, config, client, claim, evidence, executionErr, nil, nil)
}

func finishRemoteExecutionWithPublication(parent context.Context, cancel context.CancelFunc, heartbeatDone <-chan remoteHeartbeatResult, config restserver.RemoteWorkerConfig, client *remoteWorkerClient, claim remoteWorkerClaim, evidence restjobs.VerificationEvidence, executionErr error, publication *restjobs.RemotePublicationResult, handIn *restjobs.HandIn) error {
	cancel()
	heartbeatResult := <-heartbeatDone
	if parent.Err() != nil {
		return nil
	}
	if heartbeatResult.err != nil {
		log.Printf("job %s: lost Controller connection or attempt lease; stopped before finish", claim.Job.ID)
		return errors.New("remote Worker heartbeat failed; assigned job remains inspectable")
	}
	status := restjobs.StatusSucceeded
	if executionErr != nil {
		status = restjobs.StatusFailed
	}
	failedPublication := publication != nil && (publication.Uncertain || evidence.Failure.PublicationRefused() || evidence.Failure == restjobs.FailureSecret)
	if heartbeatResult.cancellationRequested && errors.Is(executionErr, context.Canceled) && !failedPublication {
		status = restjobs.StatusCanceled
	}
	if heartbeatResult.cancellationRequested && status != restjobs.StatusCanceled && !failedPublication {
		return errors.New("remote Worker execution did not confirm cooperative cancellation; assigned job remains inspectable")
	}
	if claim.Job.Request.Reply || claim.Review != nil {
		// Neither comments nor check reports run the project's verification plan.
		evidence = restjobs.VerificationEvidence{Failure: evidence.Failure, Checks: []restjobs.VerificationCheck{}, Limitations: []string{}, Reply: evidence.Reply, ReplyTruncated: evidence.ReplyTruncated, AwaitingAnswer: evidence.AwaitingAnswer, Report: evidence.Report}
	} else if len(evidence.Limitations) == 0 {
		evidence = restjobs.VerificationEvidence{Checks: make([]restjobs.VerificationCheck, len(config.VerificationChecks)), Limitations: []string{restjobs.LimitationAgentNotVerdict}, Notes: evidence.Notes, NotesLeftOut: evidence.NotesLeftOut, AwaitingAnswer: evidence.AwaitingAnswer, Report: evidence.Report}
		if len(evidence.Checks) == 0 {
			evidence.Limitations = append(evidence.Limitations, restjobs.LimitationNoChecksConfigured)
		}
		for i := range evidence.Checks {
			evidence.Checks[i] = restjobs.VerificationCheck{Name: fmt.Sprintf("check-%02d", i+1), Outcome: restjobs.VerificationNotCompleted, Description: checkDescription(config.VerificationChecks[i])}
		}
	}
	for i := range evidence.Checks {
		check := &evidence.Checks[i]
		if check.Outcome != restjobs.VerificationNotCompleted && check.Outcome != restjobs.VerificationCanceled {
			continue
		}
		switch {
		case check.Detail != "":
			// A later stop does not change why this check ended.
		case status == restjobs.StatusCanceled:
			check.Outcome, check.Detail = restjobs.VerificationCanceled, "Run stopped by request."
		case evidence.Failure == restjobs.FailureTimeout && errors.Is(executionErr, sandbox.ErrTimeout):
			check.Detail = "Sandbox run time limit reached."
		case evidence.Failure == restjobs.FailureTimeout:
			check.Detail = "Job time limit reached."
		case evidence.Failure == restjobs.FailureChecks:
			check.Detail = "An earlier check stopped the run."
		case status == restjobs.StatusFailed:
			check.Detail = "Run stopped before this check finished."
		default:
			check.Detail = "Could not prepare the check."
		}
		// Website findings may contain private project paths.
		if check.Name != restjobs.VerificationCheckWebsite {
			log.Printf("job %s: %s: %s", claim.Job.ID, check.Name, check.Detail)
		}
	}
	if publication != nil && executionErr != nil {
		log.Printf("job %s: delivery: %s (not sent=%t, uncertain=%t)", claim.Job.ID, evidence.Failure, publication.NotSent, publication.Uncertain)
	}
	if status == restjobs.StatusCanceled {
		evidence.Failure, evidence.Reply, evidence.ReplyTruncated, evidence.Report = "", "", false, nil
	}
	outcome := remoteWorkerFinish{remoteWorkerAttemptRequest: remoteWorkerAttemptRequest{claim.Attempt.Generation, claim.Attempt.OwnerToken, claim.Attempt.WorkerID, claim.Attempt.BootID}, Status: status, Publication: publication, Evidence: remoteWorkerEvidence{Failure: evidence.Failure, Checks: evidence.Checks, Limitations: evidence.Limitations, Reply: evidence.Reply, ReplyTruncated: evidence.ReplyTruncated, Changes: hideAttemptChanges(evidence.Changes, client, claim), ChangesTruncated: evidence.ChangesTruncated, Notes: evidence.Notes, NotesLeftOut: evidence.NotesLeftOut, AwaitingAnswer: evidence.AwaitingAnswer, Report: evidence.Report}}
	if status == restjobs.StatusSucceeded {
		// It goes with the result, so the run is not over before the Controller has decided about each file.
		outcome.HandIn = handIn
	}
	if evidence.Run != nil {
		outcome.Evidence.Isolation = evidence.Run.Isolation
		outcome.Evidence.Usage = evidence.Run.Usage
	}
	err := retryRemoteFinishAfterStop(parent, client, claim.Attempt, outcome, true)
	if errors.Is(err, errRemoteFinishRejected) && status == restjobs.StatusSucceeded && publication == nil && evidence.AwaitingAnswer == nil && !handedInFiles(handIn) && claim.Publication != nil && claim.Publication.Provider != "" {
		// An older Controller takes no answer in place of a pull request, and none does while an earlier push is uncertain. The failure it knows ends the run with the answer kept.
		outcome.Status, outcome.HandIn, outcome.Evidence.Failure = restjobs.StatusFailed, nil, restjobs.FailureNoChanges
		err = retryRemoteFinishAfterStop(parent, client, claim.Attempt, outcome, true)
	}
	if err != nil && parent.Err() == nil {
		return err
	}
	return nil
}

func sortedNativeNames(natives map[string]nativeHarness) []string {
	names := make([]string, 0, len(natives))
	for name := range natives {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
