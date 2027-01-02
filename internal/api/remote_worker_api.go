package restapi

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const maxRemoteWorkerRequestBytes = 512 << 10

// JSON can use twelve bytes per rune of a note's title and six per byte of its file name, which has at most 256.
// Each note that is left out can be of another notebook.
const maxRemoteRunNotesBytes = restjobs.MaxRunNotes*(12*restjobs.MaxRunNoteTitleRunes+6*256+256) + 64*(restjobs.MaxRunNotesTotal-restjobs.MaxRunNotes)

// JSON can use six bytes per byte of a reply, a preview or a check's output, plus the attempt and evidence metadata.
const maxRemoteFinishRequestBytes = maxRemoteRunNotesBytes + 6*restjobs.MaxTaskReplyBytes + restjobs.MaxChangedFiles*(2*restjobs.MaxChangedFilePathBytes+256) + 6*restjobs.MaxChangesPreviewBytes + 6*restjobs.MaxVerificationChecks*restjobs.MaxVerificationOutputBytes + maxHandInRequestBytes + restjobs.MaxAgentReportBytes + (4 << 10)

// maxHandInRequestBytes is what the files of a hand-in and their names add to a finish.
const maxHandInRequestBytes = 6*restjobs.MaxHandInBytes + restjobs.MaxHandInFiles*(6*restjobs.MaxHandInNameBytes+64)

var remoteWorkerIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
var remoteRepositoryAliasPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

const maxRemoteWorkerRepositories = 16

// RemoteWorkerStore is the PostgreSQL-backed protocol surface required by these routes.
type RemoteWorkerStore interface {
	ClaimRemoteAttempt(context.Context, string, string, string, []string, bool) (restjobs.AttemptClaim, error)
	HeartbeatRemoteAttempt(restjobs.AttemptHandle) (bool, error)
	RecordStepForAttempt(restjobs.AttemptHandle, restjobs.Step) error
	FinishRemoteAttempt(restjobs.AttemptHandle, restjobs.Status, restjobs.VerificationEvidence) error
}

type remoteClaimRequest struct {
	ClaimID        string   `json:"claim_id"`
	WorkerID       string   `json:"worker_id"`
	BootID         string   `json:"boot_id"`
	Repositories   []string `json:"repositories"`
	ThreadSessions bool     `json:"thread_sessions"`
	ExecutionReady *bool    `json:"execution_ready,omitempty"`
	// GitHubProjects is set by a Worker that can clone connected GitHub projects.
	// Only such a Worker may claim a project job, and it receives the token.
	GitHubProjects bool `json:"github_projects,omitempty"`
	// GitProjects is set by a Worker that can copy public link projects. Such a
	// Worker receives the link and no credential, and returns a download.
	GitProjects bool `json:"git_projects,omitempty"`
	// FolderProjects is set by a Worker that has the projects folder mounted. Only such a Worker may claim a folder job.
	FolderProjects bool `json:"folder_projects,omitempty"`
	// ChecksPresets is set by a Worker that understands checks_preset. Only then does the claim carry one, so older Workers never see the field they reject.
	ChecksPresets bool `json:"checks_presets,omitempty"`
	ReplyJobs     bool `json:"reply_jobs,omitempty"`
	// NotebookSources is set by a Worker that copies a hand-off's sources for the agent. A hand-off with
	// sources is never handed to a Worker without it, which would run the agent without them.
	NotebookSources bool `json:"notebook_sources,omitempty"`
	WebResearch     bool `json:"web_research,omitempty"`
	// ReadyAgents lists the named agents this Worker can run now. Only a
	// Worker that sends it may claim with an agent selection.
	ReadyAgents []string `json:"ready_agents,omitempty"`
	// LiveNotes is set by a Worker that can take steer notes into a running attempt. Only then does
	// the store wait for live delivery. Other Workers keep notes for the next claim.
	LiveNotes bool `json:"live_notes,omitempty"`
	// Sandboxed is set by a Worker whose agents run in the sandbox, where one run cannot read the project of another.
	// A run of a limited project goes only to such a Worker. Factory trusts the report and has no proof of it. An
	// older Worker sends nothing, which counts as not sandboxed.
	Sandboxed bool `json:"sandboxed,omitempty"`
	// ProjectNotes is set by a Worker that gives the agent the notes of the job's project. Only then does the claim name
	// them, so older Workers never see the field they reject.
	ProjectNotes bool `json:"project_notes,omitempty"`
	// FormerWorkerIDs are the IDs this Worker had before, oldest first. It still has the files of the tickets it worked
	// on under them, so it gets their next runs. Factory trusts them as it trusts WorkerID.
	FormerWorkerIDs []string `json:"former_worker_ids,omitempty"`
	// ProjectReplies is set by a Worker that gives a mentioned agent its own copy of the project. Any other Worker gets
	// a reply without the project, and its prompt says so.
	ProjectReplies bool `json:"project_replies,omitempty"`
	// AgentBriefs is set by a Worker that tells the agent its responsibility and instructions. Only then does the claim
	// carry them, so older Workers never see the field they reject.
	AgentBriefs bool `json:"agent_briefs,omitempty"`
	// HandIn is set by a Worker that gives the agent a folder for new notes and tickets and sends what it left. Only
	// then does the claim allow it, so older Workers never see the field they reject.
	HandIn bool `json:"hand_in,omitempty"`
	// PastTickets is set by a Worker that gives the agent the project's finished tickets. Only then does the claim carry
	// them, so older Workers never see the field they reject.
	PastTickets bool `json:"past_tickets,omitempty"`
}

// liveNotesStore is optional: a store without it keeps every steer note for the next claim.
type liveNotesStore interface {
	AnnounceLiveNotes(restjobs.AttemptHandle) error
	TakeLiveNotes(restjobs.AttemptHandle, bool) (restjobs.LiveNoteBatch, error)
	AckLiveNotes(restjobs.AttemptHandle, int64, bool) error
	CloseLiveNotes(restjobs.AttemptHandle) error
}

// liveNotesEligible excludes notebook and read-only reply jobs, which never take live notes.
// A notebook is recognised by its sources, its combine or reply shape, or the server's own folder classification.
func (h *Handler) liveNotesEligible(job restjobs.Snapshot) bool {
	request := job.Request
	return request.Reply == nil && request.Combine == nil && len(request.Sources) == 0 && !h.notebookResult(job)
}

type remoteAttemptRequest struct {
	Generation int64  `json:"generation"`
	OwnerToken string `json:"owner_token"`
	WorkerID   string `json:"worker_id"`
	BootID     string `json:"boot_id"`
}

type remoteClaimResponse struct {
	WorkingNotes  bool                              `json:"working_notes,omitempty"`
	PriorWork     *bool                             `json:"prior_work,omitempty"`
	Review        *restjobs.StepReview              `json:"review,omitempty"`
	Published     string                            `json:"published,omitempty"`
	AgentPrompt   string                            `json:"agent_prompt,omitempty"`
	TicketHistory string                            `json:"ticket_history,omitempty"`
	FreshCopy     bool                              `json:"fresh_copy,omitempty"`
	TicketStart   int                               `json:"ticket_start,omitempty"`
	Harness       *WorkerHarnessReply               `json:"harness,omitempty"`
	Publication   *restjobs.RemotePublicationPolicy `json:"publication,omitempty"`
	GitHubProject *remoteGitHubProjectDTO           `json:"github_project,omitempty"`
	GitProject    *remoteGitLinkProjectDTO          `json:"git_project,omitempty"`
	FolderProject *remoteFolderProjectDTO           `json:"folder_project,omitempty"`
	// NotebookCombine is set only for a combine job, and names the result the job combines.
	NotebookCombine *remoteNotebookCombineDTO `json:"notebook_combine,omitempty"`
	// NotebookFollowup is set only for a follow-up in a notebook thread whose earlier job made changes.
	NotebookFollowup *remoteNotebookFollowupDTO `json:"notebook_followup,omitempty"`
	// ChecksPreset is the project's check preset, sent with the job. A Worker that does not know the field runs automatic checks.
	ChecksPreset string `json:"checks_preset,omitempty"`
	// ProjectNotes are the other notebooks of the job's project that the agent may read.
	ProjectNotes  []remoteProjectNotesDTO `json:"project_notes,omitempty"`
	DatabaseNotes []remoteProjectNotesDTO `json:"database_notes,omitempty"`
	// PastTickets are the project's finished tickets that the agent may read, the newest first.
	PastTickets []remotePastTicketDTO `json:"past_tickets,omitempty"`
	// ProjectReply is set only for a reply whose agent gets its own copy of the project.
	ProjectReply *remoteProjectReplyDTO `json:"project_reply,omitempty"`
	// HandIn allows the run to leave new notes and tickets. takeHandIn decides about each of them.
	ReturnFiles bool `json:"return_files,omitempty"`
	HandInTasks bool `json:"hand_in_tasks,omitempty"`
	// HandInReport asks a run or a check of a ticket for the agent's report on its turn.
	HandInReport bool             `json:"hand_in_report,omitempty"`
	HandIn       bool             `json:"hand_in,omitempty"`
	Job          remoteJobDTO     `json:"job"`
	Attempt      remoteAttemptDTO `json:"attempt"`
}

// remoteProjectReplyDTO names the ticket whose earlier work the agent's copy may start from.
type remoteProjectReplyDTO struct {
	ThreadID string `json:"thread_id,omitempty"`
}

// remoteProjectNotesDTO names one notebook in the folder or database list.
type remoteProjectNotesDTO struct {
	Alias string `json:"alias"`
	Title string `json:"title"`
}

// remoteGitHubProjectDTO carries a connected project's clone target and the
// one token the Worker needs to clone, fetch, and push it. The token is sent
// only in this authenticated claim response and is never part of the job.
type remoteGitHubProjectDTO struct {
	Alias       string `json:"alias"`
	Repository  string `json:"repository"`
	BaseBranch  string `json:"base_branch"`
	Token       string `json:"token,omitempty"`
	CommitName  string `json:"commit_name"`
	CommitEmail string `json:"commit_email"`
}

// remoteFolderProjectDTO names a projects folder project. The Worker reads the
// folder itself, so the claim carries only the alias and no credential.
type remoteFolderProjectDTO struct {
	Alias string `json:"alias"`
}

// remoteNotebookCombineDTO tells a Worker that a folder job combines a result. The Controller
// sets it from the job's own admitted request, never from the claim request, so a Worker cannot
// ask for a combine that the Controller did not admit.
type remoteNotebookCombineDTO struct {
	Result  string `json:"result"`
	Request string `json:"request"`
}

// remoteNotebookFollowupDTO identifies the result a Check reads or an ordinary follow-up
// builds on. The Controller reads it from the Thread, never from the claim request.
type remoteNotebookFollowupDTO struct {
	Previous string `json:"previous"`
}

// notebookFollowupFor names the job a notebook follow-up builds on: the most recent job before it in
// the Thread for the same notebook that succeeded with changes. Earlier jobs with no changes, and jobs
// for another notebook, are passed over, so a quiet hand-off does not hide an earlier pending change.
// Nothing is named when no such job exists, so the Worker starts the follow-up from the notebook's
// current version alone.
func (h *Handler) notebookFollowupFor(claim restjobs.AttemptClaim) (*remoteNotebookFollowupDTO, error) {
	threads, ok := h.manager.(restjobs.ThreadStore)
	if !ok {
		return nil, errors.New("thread store unavailable")
	}
	snapshot, err := threads.GetThread(claim.ThreadID)
	if err != nil {
		return nil, err
	}
	position := claim.ThreadPosition
	if position < 2 || len(snapshot.Jobs) < position || snapshot.Jobs[position-1].ID != claim.Job.ID {
		return nil, errors.New("thread position does not match the claim")
	}
	for i := position - 2; i >= 0; i-- {
		earlier := snapshot.Jobs[i]
		if earlier.Request.Repository != claim.Job.Request.Repository || earlier.Status != restjobs.StatusSucceeded {
			continue
		}
		if earlier.Verification != nil && (len(earlier.Verification.Changes) > 0 || earlier.Verification.ChangesTruncated) {
			return &remoteNotebookFollowupDTO{Previous: earlier.ID}, nil
		}
	}
	return nil, nil
}

// remoteGitLinkProjectDTO carries a public link project's alias and URL. It has
// no credential: the Worker copies the link anonymously and returns a download.
type remoteGitLinkProjectDTO struct {
	Alias string `json:"alias"`
	URL   string `json:"url"`
}

type remoteJobDTO struct {
	Update         bool                     `json:"update,omitempty"`
	Comments       *restjobs.TicketComments `json:"ticket_comments,omitempty"`
	ThreadID       string                   `json:"thread_id,omitempty"`
	ThreadPosition int                      `json:"thread_position,omitempty"`
	ID             string                   `json:"id"`
	Request        remoteRequestDTO         `json:"request"`
}

type remoteRequestDTO struct {
	NoPublish       bool                      `json:"no_publish,omitempty"`
	Reply           bool                      `json:"reply,omitempty"`
	Repository      string                    `json:"repository"`
	Task            string                    `json:"task"`
	Issue           *int                      `json:"issue,omitempty"`
	IssueProvenance *remoteIssueProvenanceDTO `json:"issue_provenance,omitempty"`
	Sources         []string                  `json:"sources,omitempty"`
	WebResearch     bool                      `json:"web_research,omitempty"`
}

type remoteIssueProvenanceDTO struct {
	Tracker          string `json:"tracker"`
	SourceRepository string `json:"source_repository"`
	IssueNumber      int    `json:"issue_number"`
	Version          string `json:"version"`
	URL              string `json:"url"`
	Title            string `json:"title"`
}

type remoteAttemptDTO struct {
	JobID      string `json:"job_id"`
	Generation int64  `json:"generation"`
	OwnerToken string `json:"owner_token"`
	WorkerID   string `json:"worker_id"`
	BootID     string `json:"boot_id"`
}

type remoteHeartbeatResponse struct {
	CancellationRequested bool `json:"cancellation_requested"`
}

type remoteFinishRequest struct {
	remoteAttemptRequest
	Publication *restjobs.RemotePublicationResult `json:"publication,omitempty"`
	Status      restjobs.Status                   `json:"status"`
	Evidence    *remoteEvidenceDTO                `json:"evidence"`
	// HandIn is what a run that succeeded left for its project.
	HandIn *restjobs.HandIn `json:"hand_in,omitempty"`
}

type remoteEvidenceDTO struct {
	Isolation        string                       `json:"isolation,omitempty"`
	Usage            *restjobs.ModelUsage         `json:"usage,omitempty"`
	Failure          restjobs.Failure             `json:"failure,omitempty"`
	Reply            string                       `json:"reply,omitempty"`
	ReplyTruncated   bool                         `json:"reply_truncated,omitempty"`
	Checks           []remoteVerificationCheckDTO `json:"checks"`
	Limitations      []string                     `json:"limitations"`
	Changes          []restjobs.ChangedFile       `json:"changes,omitempty"`
	ChangesTruncated bool                         `json:"changes_truncated,omitempty"`
	Notes            []restjobs.RunNote           `json:"notes,omitempty"`
	NotesLeftOut     map[string]int               `json:"notes_left_out,omitempty"`
	AwaitingAnswer   *restjobs.AwaitingAnswer     `json:"awaiting_answer,omitempty"`
	// Report is read apart, so that an unreadable one never costs the run its result.
	Report json.RawMessage `json:"report,omitempty"`
}

type remoteVerificationCheckDTO struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
	// Description is optional; Workers that predate it omit it.
	Description string `json:"description,omitempty"`
	// Output and DurationMS are optional; Workers that predate them omit them.
	Output          string                 `json:"output,omitempty"`
	OutputTruncated bool                   `json:"output_truncated,omitempty"`
	DurationMS      int64                  `json:"duration_ms,omitempty"`
	Setup           *restjobs.CheckSetup   `json:"setup,omitempty"`
	Confirmed       *[]restjobs.CheckSetup `json:"confirmed,omitempty"`
}

func isRemoteWorkerPath(path string) bool {
	return strings.HasPrefix(path, "/v1/worker/")
}

func (h *Handler) serveRemoteWorkerHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != workerJoinPath {
		known, ok := h.authenticateWorker(w, r)
		if !ok {
			return
		}
		r = known
	}
	if r.URL.EscapedPath() != r.URL.Path || r.URL.RawQuery != "" {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if h.refuseNotReady(w, r) {
		return
	}
	route, params, ok := findRoute(r.URL.Path)
	if !ok || route.callers&workerToken == 0 && route.path != workerJoinPath {
		writeNotFound(w)
		return
	}
	if !route.takes(r.Method) {
		methodNotAllowed(w, route.methods)
		return
	}
	route.handle(h, routeCall{w: w, r: r, params: params})
}

func authenticateRemoteWorker(r *http.Request, secret []byte, authenticate func(string) bool) bool {
	values := r.Header.Values("Authorization")
	if len(values) != 1 || len(secret) == 0 && authenticate == nil {
		return false
	}
	parts := strings.Split(values[0], " ")
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" || len(parts[1]) > 4096 || strings.TrimSpace(parts[1]) != parts[1] {
		return false
	}
	if authenticate != nil {
		return authenticate(parts[1])
	}
	provided := sha256.Sum256([]byte(parts[1]))
	configured := sha256.Sum256(secret)
	return subtle.ConstantTimeCompare(provided[:], configured[:]) == 1
}

func decodeRemoteWorkerJSON(w http.ResponseWriter, r *http.Request, destination any, limit int) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(limit)))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large.")
		} else {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
		}
		return false
	}
	if len(bytes.TrimSpace(body)) == 0 || !utf8.Valid(body) || validateJSONShape(body) != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
		return false
	}
	contentTypes := r.Header.Values("Content-Type")
	if len(contentTypes) != 1 || contentTypes[0] != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return false
	}
	if !workerMaySay(w, r, body) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(destination) != nil || decoder.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
		return false
	}
	return true
}

func (h *Handler) remoteClaim(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore) {
	version := r.Header.Get("Factory-Continue-PR")
	canUpdate := version == "2"
	canContinue := version == "1" || canUpdate
	canMoveReview := canContinue && r.Header.Get("Factory-Move-PR") == "1"
	var request remoteClaimRequest
	if !decodeRemoteWorkerJSON(w, r, &request, min(h.config.MaxRequestBodyBytes, maxRemoteWorkerRequestBytes)) {
		return
	}
	if !remoteWorkerIDPattern.MatchString(request.ClaimID) || !remoteWorkerIDPattern.MatchString(request.WorkerID) || !remoteWorkerIDPattern.MatchString(request.BootID) || !validRemoteWorkerRepositories(request.Repositories) ||
		restserver.ValidateFormerWorkerIDs(request.WorkerID, request.FormerWorkerIDs) != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	for _, alias := range request.Repositories {
		if _, configured := h.config.RepositoryAliases[alias]; !configured {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	if request.ReadyAgents != nil && !validRemoteReadyAgents(request.ReadyAgents) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	// A Worker that takes such work but not what the agent hands in would lose its notes, tickets and proof.
	oldNotes := request.ThreadSessions && r.Header.Get("Factory-Working-Notes") == "1" && h.notes != nil
	workingNotes := oldNotes && r.Header.Get("Factory-Notes-Hand-In") == "1"
	noteSources := workingNotes && r.Header.Get("Factory-Note-Sources") == "1"
	noteResearch := workingNotes && r.Header.Get("Factory-Note-Research") == "1"
	// A Worker that cannot run anything yet is connected too, and limiting a project asks what every one of them says.
	h.harness.mu.Lock()
	kept := h.recordSandboxedLocked(request.WorkerID, request.Sandboxed, request.FolderProjects, request.ReadyAgents, request.FormerWorkerIDs...)
	if kept {
		// A Worker reports no agent while it checks one, which can take minutes. When that is a new choice, the one in use
		// goes on meanwhile: the same process passed it, and its asking for work shows that it is there.
		testing := h.testsNewChoiceLocked(request.WorkerID)
		h.keepWorkerLocked(request.WorkerID, func(worker *workerIsolation) {
			worker.replyJobs, worker.projectReplies = request.ReplyJobs, request.ProjectReplies
			worker.briefs = request.AgentBriefs
			worker.handIn = request.HandIn && request.ThreadSessions
			worker.noPublish = r.Header.Get("Factory-No-Publish") == "1"
			worker.ticketTasks = request.ThreadSessions && r.Header.Get("Factory-Ticket-Tasks") == "1"
			worker.ticketSteps = request.ThreadSessions && r.Header.Get("Factory-Ticket-Steps") == "1"
			worker.deliveryBoot = ""
			worker.secretCheck = false
			worker.continuePR = canContinue
			worker.updatePR = canUpdate && request.ThreadSessions
			worker.movePR = canMoveReview
			worker.workingNotes, worker.noteSources, worker.noteResearch = workingNotes, noteSources, noteResearch
			worker.oldNotes = oldNotes && !workingNotes
			worker.oldNotesImage = r.Header.Get("Factory-Working-Notes") == "0"
			worker.ticketStart = r.Header.Get("Factory-Ticket-Start") == "1"
			if r.Header.Get("Factory-Steps") == "1" {
				w.Header().Set("Factory-Steps", "1")
			}
			if r.Header.Get("Factory-Delivery") == "1" {
				worker.deliveryBoot = request.BootID
				w.Header().Set("Factory-Delivery", "1")
				if r.Header.Get("Factory-Secret-Check") == "1" {
					worker.secretCheck = true
					w.Header().Set("Factory-Secret-Check", "1")
				}
			}
			if testing && worker.boot == request.BootID {
				worker.agreed = h.now()
			}
		})
	}
	h.harness.mu.Unlock()
	if !kept || h.config.RequireWorkerReadiness && request.ExecutionReady == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if request.ExecutionReady != nil {
		h.recordWorkerReadiness(request.WorkerID, *request.ExecutionReady)
		if !*request.ExecutionReady {
			h.harness.mu.Lock()
			h.recordOfferLocked(request.WorkerID, nil, nil)
			h.harness.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	if h.config.ExecutionReady != nil && !h.config.ExecutionReady() {
		w.Header().Set("Factory-Worker-Wait", "account-setup")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	sort.Strings(request.Repositories)
	projectsClaimable := request.GitHubProjects && h.config.GitHubProjectsRemote
	gitProjectsClaimable := request.GitProjects && h.gitLinkOffered()
	// A Worker that sends no ready_agents predates named agents and runs the agent "".
	workerReady := func(name string) bool { return name == "" && request.ReadyAgents == nil }
	if request.ReadyAgents != nil {
		workerReady = func(name string) bool { return slices.Contains(request.ReadyAgents, name) }
	}
	// Folder names are read before any lock: they consult the GitHub and link registries.
	var folders restjobs.FolderEligibility
	if request.FolderProjects && h.folders != nil {
		inDatabase, err := h.blockedFolders(r.Context())
		if err != nil {
			writePageAnswer(w, nil, err)
			return
		}
		inUse := h.folderTaken()
		taken := func(name string) bool { return inUse(name) || inDatabase(name) }
		folders = h.folders.workerFolders(request.WorkerID, request.BootID)
		folders.Names = slices.DeleteFunc(folders.Names, taken)
		folders.Notebooks = slices.DeleteFunc(folders.Notebooks, taken)
		if request.WebResearch {
			folders.ResearchNotebooks = slices.DeleteFunc(folders.ResearchNotebooks, taken)
		} else {
			folders.ResearchNotebooks = nil
		}
	}
	folders.WorkingNotes, folders.NoteSources, folders.NoteResearch = workingNotes, noteSources, noteResearch
	folders.Sandboxed = request.Sandboxed
	folders.HandIn = request.HandIn && request.ThreadSessions
	folders.TicketFiles = request.ThreadSessions && r.Header.Get("Factory-Ticket-Files") == "1"
	folders.TicketTasks = request.ThreadSessions && r.Header.Get("Factory-Ticket-Tasks") == "1"
	folders.TicketSteps = request.ThreadSessions && r.Header.Get("Factory-Ticket-Steps") == "1"
	h.harness.mu.Lock()
	folders.NoPublish = r.Header.Get("Factory-No-Publish") == "1"
	folders.TicketStart = r.Header.Get("Factory-Ticket-Start") == "1"
	// A Worker that is connected under one of these IDs now has the files itself.
	folders.FormerWorkerIDs = slices.DeleteFunc(slices.Clone(request.FormerWorkerIDs), h.workerThereLocked)
	selections := h.claimableHarnessSelectionsLocked(request.WorkerID, workerReady)
	if r.Header.Get("Factory-Agent-Sessions") != "1" {
		selections = slices.DeleteFunc(selections, func(s restjobs.HarnessSelection) bool { return s.SessionRevision != 0 })
	}
	// With no agent configured at all, the claim keeps the legacy agent "" selection.
	legacy := len(selections) == 0 && len(h.visibleAgentsLocked()) == 0 && h.config.HarnessSettingsFile == ""
	if legacy {
		selections = []restjobs.HarnessSelection{{}}
	}
	AddRunFacts(selections, r.Header)
	// Use one cutoff at PostgreSQL timestamp precision for selection and expiry.
	folders.ReplyCutoff = h.now().Add(-restjobs.ReplyQueueLimit).Truncate(time.Microsecond)
	// A text-only Worker can offer several agents but answer mentions with only some of them.
	for _, selection := range selections {
		if !h.canReplyLocked(request.WorkerID, selection.Agent, request.ReplyJobs, request.ProjectReplies) {
			folders.SkipReplies = append(folders.SkipReplies, selection.Agent)
		}
	}
	if request.AgentBriefs {
		for i := range selections {
			selections[i].Brief = h.agentBriefLocked(selections[i].Agent)
		}
	}
	// The connection stays read-locked from the capability list through the
	// claim and the token lookup, so a token disconnected meanwhile is never
	// handed out with a job.
	releaseGitHub := h.github.lockForClaim()
	repositories := request.Repositories
	if projectsClaimable {
		repositories = append(append([]string(nil), request.Repositories...), h.github.projectAliasesLocked()...)
	}
	if gitProjectsClaimable {
		repositories = append(append([]string(nil), repositories...), h.gitLinks.aliases()...)
	}
	folders.ContinuePR = canUpdate
	h.recordOfferLocked(request.WorkerID, selections, slices.Concat(repositories, folders.Names))
	if request.ThreadSessions && canMoveReview {
		for _, candidate := range selections {
			if candidate.SessionRevision != 0 {
				folders.MovedAgents = append(folders.MovedAgents, candidate.Agent)
			}
		}
		folders.ReviewDestinations = make(map[string]restjobs.RemotePublicationPolicy)
		for _, alias := range repositories {
			if dest := h.reviewDestinationLocked(alias); dest.Provider == restjobs.ProviderGitHub {
				folders.ReviewDestinations[alias] = dest
			}
		}
	}
	if h.harness.compute[request.WorkerID].paused {
		// Without a selection the store hands out nothing new. It still repeats a run that this same claim got before the
		// pause, so an answer that was lost on the way is not a lost run.
		selections, legacy = nil, false
	}
	var claim restjobs.AttemptClaim
	var err error
	if capable, ok := store.(interface {
		ClaimRemoteAttemptWithFolders(context.Context, string, string, string, []string, restjobs.FolderEligibility, bool, []string, []restjobs.HarnessSelection) (restjobs.AttemptClaim, error)
	}); ok && (folders.NoPublish || folders.WorkingNotes || folders.TicketFiles || folders.TicketSteps || folders.ContinuePR || len(folders.ReviewDestinations) > 0 || folders.HandIn || request.FolderProjects || request.Sandboxed || len(request.FormerWorkerIDs) > 0 || len(folders.SkipReplies) > 0) {
		claim, err = capable.ClaimRemoteAttemptWithFolders(r.Context(), request.ClaimID, request.WorkerID, request.BootID, repositories, folders, request.ThreadSessions, request.ReadyAgents, selections)
	} else if bound, ok := store.(interface {
		ClaimRemoteAttemptWithHarness(context.Context, string, string, string, []string, bool, []string, []restjobs.HarnessSelection) (restjobs.AttemptClaim, error)
	}); ok {
		claim, err = bound.ClaimRemoteAttemptWithHarness(r.Context(), request.ClaimID, request.WorkerID, request.BootID, repositories, request.ThreadSessions, request.ReadyAgents, selections)
	} else if legacy {
		claim, err = store.ClaimRemoteAttempt(r.Context(), request.ClaimID, request.WorkerID, request.BootID, repositories, request.ThreadSessions)
	} else {
		err = restjobs.ErrNoQueuedJobs
	}
	// A Worker without live notes cannot decode the uncertain marker, so it is left out for that Worker.
	if err == nil && !request.LiveNotes && claim.Job.Comments != nil {
		for i := range claim.Job.Comments.Notes {
			claim.Job.Comments.Notes[i].Uncertain = false
		}
	}
	if err == nil && !claim.WorkingNotes && request.LiveNotes && h.liveNotesEligible(claim.Job) {
		if live, ok := store.(liveNotesStore); ok {
			// Best effort: when the announcement fails, the notes wait for the next claim.
			_ = live.AnnounceLiveNotes(claim.Attempt)
		}
	}
	reply := claim.Job.Request.Reply != nil
	inProject := !reply || request.ProjectReplies
	var project *GitHubProject
	var projectToken string
	var projectIdentity gitHubIdentity
	if err == nil && !claim.WorkingNotes && inProject && projectsClaimable {
		if found, token, ok := h.github.projectLocked(claim.Job.Request.Repository); ok {
			project, projectToken, projectIdentity = &found, token, h.github.identityLocked()
		}
	}
	var gitProject *GitLinkProject
	if err == nil && !claim.WorkingNotes && inProject && gitProjectsClaimable {
		if found, ok := h.gitLinks.project(claim.Job.Request.Repository); ok {
			gitProject = &found
		}
	}
	var folderProject *remoteFolderProjectDTO
	var notebookCombine *remoteNotebookCombineDTO
	// Only folder jobs can be assigned outside the repository set. The report
	// that made the job eligible may have expired before this retry.
	if err == nil && !claim.WorkingNotes && inProject && request.FolderProjects && !slices.Contains(repositories, claim.Job.Request.Repository) {
		folderProject = &remoteFolderProjectDTO{Alias: claim.Job.Request.Repository}
		if combine := claim.Job.Request.Combine; combine != nil {
			notebookCombine = &remoteNotebookCombineDTO{Result: combine.Result, Request: combine.Request}
		}
	}
	releaseGitHub()
	h.harness.mu.Unlock()
	if err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	if !remoteJobIDPattern.MatchString(claim.Job.ID) || claim.Job.Request.Repository == "" || len(claim.Job.Request.Task) > h.config.MaxTaskBytes || claim.Attempt.JobID != claim.Job.ID || claim.Attempt.Generation < 1 || !remoteWorkerTokenPattern.MatchString(claim.Attempt.OwnerToken) || claim.Attempt.WorkerID != request.WorkerID || claim.Attempt.BootID != request.BootID {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
		return
	}
	if claim.Review != nil && claim.Review.PendingBuild != "" {
		pg, ok := store.(*restjobs.PostgresStore)
		if !ok || pg.PinCheck(r.Context(), &claim, h.checkHead) != nil {
			writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Cannot save the commit to check.")
			return
		}
	}
	if review := claim.Review; review != nil && review.Branch != "" && review.Commit == "" {
		if err := store.FinishRemoteAttempt(claim.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureCheckCommit}); err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	_, configured := h.config.RepositoryAliases[claim.Job.Request.Repository]
	sources := 0
	for _, present := range []bool{claim.WorkingNotes, configured && !claim.WorkingNotes, project != nil, gitProject != nil, folderProject != nil} {
		if present {
			sources++
		}
	}
	// A project that went away since the comment fails the reply too, instead of asking for it again and again.
	noPublish := claim.Job.Request.NoPublish
	if noPublish && (!folders.NoPublish || claim.WorkingNotes || claim.Review != nil || reply) {
		writeError(w, 409, "invalid_claim", "This run needs a computer that can work without publishing.")
		return
	}
	if reply && (!request.ReplyJobs && !request.ProjectReplies || inProject && sources != 1 || claim.Job.CreatedAt.Before(folders.ReplyCutoff)) {
		if err := store.FinishRemoteAttempt(claim.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}); err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !reply && sources != 1 {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
		return
	}
	// The claim itself never gives a Worker a run on database notes with documents or web research that it cannot use.
	if !claim.WorkingNotes && (len(claim.Job.Request.Sources) > 0 && !request.NotebookSources || claim.Job.Request.WebResearch && (!request.WebResearch || folderProject == nil)) {
		// An older Worker would run the hand-off without its sources, so the job fails here instead.
		evidence := restjobs.VerificationEvidence{Failure: restjobs.FailureStart, Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationNotebookChecksSkipped}}
		if err := store.FinishRemoteAttempt(claim.Attempt, restjobs.StatusFailed, evidence); err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	task := claim.Job.Request.WorkerTask()
	if claim.WorkingNotes {
		h.saveOpenNotes(r.Context(), claim.Job.Request.Repository)
	}
	if s, ok := store.(workingStore); ok && claim.WorkingNotes && claim.Job.Request.Note != "" {
		path, err := s.WorkingNote(r.Context(), claim.Attempt, claim.Job.Request.Note)
		switch {
		case err == nil:
			task = nameNote(task, path)
		case errors.Is(err, projectsfolder.ErrResultMissing), errors.Is(err, projectsfolder.ErrNotebookFull), errors.Is(err, restjobs.ErrStaleAttempt):
			// The name in the task can be another note's by now, so nobody starts.
			evidence := restjobs.VerificationEvidence{Failure: restjobs.FailureStart, Checks: []restjobs.VerificationCheck{}, Limitations: []string{}}
			if err := store.FinishRemoteAttempt(claim.Attempt, restjobs.StatusFailed, evidence); err != nil {
				writeRemoteWorkerStoreError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		case errors.Is(err, sql.ErrNoRows):
			// Stopped meanwhile: the Worker gets no notes for it, and ends it.
		default:
			writeRemoteWorkerStoreError(w, err)
			return
		}
	}
	var projectReply *remoteProjectReplyDTO
	_, handIn := store.(handInStore)
	handIn = claim.Review == nil && handIn && request.HandIn && inProject && mayHandIn(claim.Job, request.ThreadSessions && claim.ThreadID != "")
	thread := claim.ThreadID
	if reply {
		thread = claim.Job.Request.Reply.ThreadID
	}
	planning := false
	if plans, ok := h.manager.(proposalStore); handIn && ok {
		goal, err := plans.PlanningGoal(thread)
		if err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		planning = goal != ""
	}
	if reply {
		handIn = handIn && !planning
		var earlier string
		if task, earlier, err = h.replyPrompt(r.Context(), claim.Job.Request, inProject, handIn); errors.Is(err, restjobs.ErrNotFound) {
			err = store.FinishRemoteAttempt(claim.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureAccess, Checks: []restjobs.VerificationCheck{}, Limitations: []string{}})
			if err == nil {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		if err != nil {
			// The Worker asks again with the same claim ID and gets the same job.
			writeRemoteWorkerStoreError(w, err)
			return
		}
		if inProject {
			projectReply = &remoteProjectReplyDTO{ThreadID: earlier}
		}
	}
	var agentPrompt string
	if handIn && r.Header.Get("Factory-Agent-Prompt") == "1" {
		agentPrompt = h.handInPrompt(claim.Job.Request.Repository, thread, planning, reply)
	}
	job := remoteJobDTO{ID: claim.Job.ID, Request: remoteRequestDTO{Repository: claim.Job.Request.Repository, Task: task, Reply: reply, NoPublish: noPublish}}
	if !reply {
		job.Request.Issue = claim.Job.Request.Issue
		job.Request.Sources = claim.Job.Request.Sources
		job.Request.WebResearch = claim.Job.Request.WebResearch
		if provenance := claim.Job.Request.IssueProvenance; provenance != nil {
			job.Request.IssueProvenance = &remoteIssueProvenanceDTO{Tracker: provenance.Tracker, SourceRepository: provenance.SourceRepository, IssueNumber: provenance.IssueNumber, Version: provenance.Version, URL: provenance.URL, Title: provenance.Title}
		}
		job.Comments = claim.Job.Comments
		if job.Comments != nil {
			for i, note := range job.Comments.Notes {
				job.Comments.Notes[i] = note.Named(h.PersonName(note.Author))
			}
		}

		if request.ThreadSessions {
			job.ThreadID, job.ThreadPosition = claim.ThreadID, claim.ThreadPosition
		}
	}
	var publication *restjobs.RemotePublicationPolicy
	policyStore, bindable := store.(interface {
		BindRemotePublicationPolicy(restjobs.AttemptHandle, restjobs.RemotePublicationPolicy) (restjobs.RemotePublicationPolicy, error)
	})
	if noPublish {
		// A personal token cannot be narrowed. The Controller serves Git reads instead.
		projectToken = ""
	} else if project != nil && !reply && claim.Review == nil {
		if !bindable {
			writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
			return
		}
		policy, err := policyStore.BindRemotePublicationPolicy(claim.Attempt, restjobs.RemotePublicationPolicy{Provider: "github", Repository: project.Repository, BaseBranch: project.BaseBranch})
		if err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		publication = &policy
	} else if bindable {
		// A reply never inherits the repository's publication policy.
		var desired restjobs.RemotePublicationPolicy
		if !reply && claim.Review == nil && !claim.WorkingNotes {
			desired = h.config.RemoteWorkerAPI.PublicationPolicies[claim.Job.Request.Repository]
		}
		policy, err := policyStore.BindRemotePublicationPolicy(claim.Attempt, desired)
		if err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		if !reply && claim.Review == nil {
			publication = &policy
		}
	} else if len(h.config.RemoteWorkerAPI.PublicationPolicies) != 0 {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
		return
	}
	var harnessSettings *WorkerHarnessReply
	job.Update = claim.Job.Request.UpdateOf != ""
	continuing := publication != nil && publication.PullNumber != 0
	if job.Update && (!canUpdate || !continuing) || continuing && (!canContinue || publication.Moved && !canMoveReview || job.ThreadID == "") {
		if err := store.FinishRemoteAttempt(claim.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailureUpdateWorker}); err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if claim.Harness.Revision != 0 || claim.Harness.Agent != "" {
		// A key goes only to an agent that reported it can use the key's provider.
		h.harness.mu.Lock()
		apiKey, setup := "", claim.Harness.Setup
		// The store binds retries to the original Worker and boot. The agent may have moved since then.
		if claim.Harness.KeyProvider != "" {
			apiKey = h.harness.keys[claim.Harness.KeyProvider].value
		} else if agent := h.harness.agents[claim.Harness.Agent]; agent != nil && (agent.created.worker == "" || agent.created.worker == request.WorkerID && agent.settings.Revision == claim.Harness.Revision) {
			apiKey = h.workerKeyLocked(request.WorkerID, agent, HarnessSettings{Revision: claim.Harness.Revision, Provider: claim.Harness.Provider, Model: claim.Harness.Model})
			if setup == "" {
				setup = agent.created.harness
			}
		}
		h.harness.mu.Unlock()
		harnessSettings = &WorkerHarnessReply{HarnessSettings: HarnessSettings{Revision: claim.Harness.Revision, Provider: claim.Harness.Provider, Model: claim.Harness.Model, Validation: claim.Harness.Validation}, APIKey: apiKey, Agent: claim.Harness.Agent, Harness: setup, SessionRevision: claim.Harness.SessionRevision}
		if request.AgentBriefs {
			harnessSettings.Brief = claim.Harness.Brief
		}
	}
	var githubProject *remoteGitHubProjectDTO
	if project != nil {
		githubProject = &remoteGitHubProjectDTO{Alias: project.Alias, Repository: project.Repository, BaseBranch: project.BaseBranch, Token: projectToken, CommitName: projectIdentity.Name, CommitEmail: projectIdentity.Email}
	}
	var checksPreset string
	if !reply && request.ChecksPresets {
		checksPreset = restjobs.ProjectChecksAutomatic
	}
	if presetStore, ok := store.(restjobs.ProjectCheckPresetStore); ok && !reply && request.ChecksPresets {
		preset, err := presetStore.ProjectCheckPreset(claim.Job.Request.Repository)
		if err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		checksPreset = preset
	}
	var projectNotes []remoteProjectNotesDTO
	if inProject && request.ProjectNotes {
		var err error
		if projectNotes, err = h.projectNotes(r.Context(), claim.Job.Request.Repository, request.WorkerID, folders.Notebooks); err != nil {
			// The Worker asks again with the same claim ID and gets the same job. A run without the notes would look
			// like any other, so nobody would know that the agent missed them.
			writeRemoteWorkerStoreError(w, err)
			return
		}
	}
	var databaseNotes []remoteProjectNotesDTO
	if inProject && r.Header.Get("Factory-Database-Notes") == "1" {
		databaseNotes, err = h.readingNotebooks(r.Context(), claim.Job.Request.Repository)
		if err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
	}
	var pastTickets []remotePastTicketDTO
	if inProject && request.PastTickets {
		var err error
		if pastTickets, err = h.pastTickets(r.Context(), claim.Job); err != nil {
			// As for the notes.
			writeRemoteWorkerStoreError(w, err)
			return
		}
	}
	start := restjobs.TicketStart{PriorWork: claim.PriorWork, Review: claim.Review, Fresh: claim.FreshCopy, Published: publication != nil && publication.PullNumber > 0}
	switch {
	case claim.WorkingNotes, folderProject != nil && slices.Contains(folders.Notebooks, folderProject.Alias):
		start.Project = restjobs.NotesProject
	case folderProject != nil:
		start.Project = restjobs.FolderProject
	case gitProject != nil:
		start.Project = restjobs.GitLinkProject
	case githubProject != nil:
		start.Project = restjobs.GitHubProject
	}
	source := start.Source()
	var notebookFollowup *remoteNotebookFollowupDTO
	if source == restjobs.NotebookFollowupFiles || source == restjobs.NotebookResultFiles {
		followup, followupErr := h.notebookFollowupFor(claim)
		if followupErr != nil {
			writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
			return
		}
		notebookFollowup = followup
	}
	var gitLinkProject *remoteGitLinkProjectDTO
	if gitProject != nil {
		gitLinkProject = &remoteGitLinkProjectDTO{Alias: gitProject.Alias, URL: gitProject.URL}
	}
	var published string
	if s, ok := store.(*restjobs.PostgresStore); ok && publication != nil && publication.Provider != "" && claim.ThreadID != "" && w.Header().Get("Factory-Secret-Check") == "1" {
		base, hint, err := s.PublicationContext(r.Context(), claim.Job.ID, *publication)
		if err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		published = base
		agentPrompt += hint
	}
	agentPrompt += claim.StepPrompt
	if claim.Review == nil && r.Header.Get("Factory-Criteria") == "2" {
		agentPrompt += claim.Attempt.CriteriaPrompt()
	}
	var history string
	if !reply && job.ThreadPosition > 1 && (folders.TicketFiles || claim.Harness.SessionRevision != 0 || claim.StepPrompt != "" || claim.TicketStart != 0) {
		history, err = h.movedAgentHistory(r.Context(), claim)
		if err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
	}
	var prior *bool
	if folders.TicketFiles && job.ThreadID != "" {
		prior = &claim.PriorWork
	} else if job.ThreadPosition > 1 && source == restjobs.ProjectFiles {
		// Legacy Workers only understand the original checkout hint.
		job.ThreadPosition = 1
	}
	writeJSON(w, http.StatusOK, remoteClaimResponse{
		WorkingNotes:     claim.WorkingNotes,
		Review:           claim.Review,
		TicketHistory:    history,
		PriorWork:        prior,
		FreshCopy:        claim.FreshCopy && r.Header.Get("Factory-Fresh-Copy") == "1",
		TicketStart:      claim.TicketStart,
		Published:        published,
		Harness:          harnessSettings,
		Publication:      publication,
		GitHubProject:    githubProject,
		GitProject:       gitLinkProject,
		FolderProject:    folderProject,
		NotebookCombine:  notebookCombine,
		NotebookFollowup: notebookFollowup,
		ChecksPreset:     checksPreset,
		ProjectNotes:     projectNotes,
		DatabaseNotes:    databaseNotes,
		PastTickets:      pastTickets,
		ProjectReply:     projectReply,
		HandIn:           handIn,
		HandInTasks:      handIn && !planning && r.Header.Get("Factory-Hand-In-Tasks") == "1",
		HandInReport:     !reply && request.ThreadSessions && claim.ThreadID != "" && claim.Job.Request.Combine == nil && r.Header.Get("Factory-Hand-In-Report") == "1",
		ReturnFiles:      handIn && !planning && h.config.FileStore != nil && r.Header.Get("Factory-Return-Files") == "1",
		AgentPrompt:      agentPrompt,
		Job:              job,
		Attempt:          remoteAttemptDTO{JobID: claim.Attempt.JobID, Generation: claim.Attempt.Generation, OwnerToken: claim.Attempt.OwnerToken, WorkerID: claim.Attempt.WorkerID, BootID: claim.Attempt.BootID},
	})
}

// sharedFolders are folder itself and those in the same project that everyone who may open folder may open too, so a run
// in folder may use what they hold. It is decided for each claim, so a change of access counts from the next run.
func (h *Handler) sharedFolders(ctx context.Context, folder string) ([]string, error) {
	shared := []string{folder}
	store, ok := h.manager.(restjobs.ProjectGroupStore)
	if !ok {
		return shared, nil
	}
	access, groups, err := store.StoredProjectGroups(ctx)
	if errors.Is(err, restjobs.ErrProjectGroupsUnsupported) {
		return shared, nil
	} else if err != nil {
		return nil, err
	}
	index := slices.IndexFunc(groups, func(group restjobs.ProjectGroup) bool { return slices.Contains(group.Folders, folder) })
	if index < 0 {
		return shared, nil
	}
	for _, alias := range groups[index].Folders {
		if alias != folder && access.OpenToAllOf(alias, folder) {
			shared = append(shared, alias)
		}
	}
	return shared, nil
}

// projectNotes are the notebooks whose pages a run in folder may read: the sharedFolders that the Worker holds.
func (h *Handler) projectNotes(ctx context.Context, folder, workerID string, held []string) ([]remoteProjectNotesDTO, error) {
	if len(held) == 0 {
		return nil, nil
	}
	shared, err := h.sharedFolders(ctx, folder)
	if err != nil {
		return nil, err
	}
	titles := map[string]string{}
	h.folders.mu.Lock()
	for _, reported := range h.folders.lastKnown[workerID].projects {
		titles[reported.Name] = reported.Title
	}
	h.folders.mu.Unlock()
	var notes []remoteProjectNotesDTO
	for _, alias := range shared[1:] {
		if slices.Contains(held, alias) {
			notes = append(notes, remoteProjectNotesDTO{Alias: alias, Title: cmp.Or(titles[alias], alias)})
		}
	}
	return notes, nil
}

func validRemoteWorkerRepositories(repositories []string) bool {
	if len(repositories) == 0 || len(repositories) > maxRemoteWorkerRepositories {
		return false
	}
	seen := make(map[string]struct{}, len(repositories))
	for _, alias := range repositories {
		if !remoteRepositoryAliasPattern.MatchString(alias) {
			return false
		}
		if _, ok := seen[alias]; ok {
			return false
		}
		seen[alias] = struct{}{}
	}
	return true
}

func (h *Handler) remoteProviderIntent(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID string) {
	var request struct {
		remoteAttemptRequest
		Commit      string          `json:"commit"`
		Description json.RawMessage `json:"description,omitempty"`
	}
	if !decodeRemoteWorkerJSON(w, r, &request, maxRemoteWorkerRequestBytes) {
		return
	}
	attempt, ok := remoteAttemptHandle(jobID, request.remoteAttemptRequest)
	if !ok || len(request.Commit) < 7 || len(request.Commit) > 64 || strings.Trim(request.Commit, "0123456789abcdefABCDEF") != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	publisherStore, ok := store.(interface {
		RecordRemotePublicationCommit(restjobs.AttemptHandle, string) error
	})
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
		return
	}
	var err error
	if s, ok := store.(*restjobs.PostgresStore); ok && len(request.Description) > 0 {
		err = s.RecordDeliveryIntent(attempt, request.Commit, request.Description)
	} else {
		err = publisherStore.RecordRemotePublicationCommit(attempt, request.Commit)
	}
	if err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "recorded"})
}

func (h *Handler) remoteHeartbeat(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID string) {
	var request struct {
		remoteAttemptRequest
		Step *struct {
			Code  string `json:"code"`
			AgeMS *int64 `json:"age_ms"`
		} `json:"step,omitempty"`
		ExecutionReady *bool `json:"execution_ready,omitempty"`
	}
	if !decodeRemoteWorkerJSON(w, r, &request, min(h.config.MaxRequestBodyBytes, maxRemoteWorkerRequestBytes)) {
		return
	}
	attempt, ok := remoteAttemptHandle(jobID, request.remoteAttemptRequest)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	var step restjobs.Step
	if report := request.Step; report != nil {
		step = restjobs.Step{Code: report.Code, At: h.now().UTC()}
		if !step.Valid() || report.AgeMS == nil || *report.AgeMS < 0 || *report.AgeMS > int64((1<<63-1)/time.Millisecond) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		step.At = step.At.Add(-time.Duration(*report.AgeMS) * time.Millisecond)
	}
	cancellationRequested, err := store.HeartbeatRemoteAttempt(attempt)
	if err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	if request.Step != nil {
		_ = store.RecordStepForAttempt(attempt, step)
	}
	h.recordBusy(attempt.WorkerID)
	if request.ExecutionReady != nil {
		h.recordWorkerReadiness(attempt.WorkerID, *request.ExecutionReady)
	}
	writeJSON(w, http.StatusOK, remoteHeartbeatResponse{CancellationRequested: cancellationRequested})
}

type remoteLiveNoteDTO struct {
	Author string    `json:"author"`
	Role   string    `json:"role"`
	At     time.Time `json:"at"`
	Body   string    `json:"body"`
}

type remoteLiveBatchResponse struct {
	Batch int64               `json:"batch"`
	Notes []remoteLiveNoteDTO `json:"notes"`
}

// remoteLiveNotes serves take, ack and close for steer notes. Each call is fenced by the attempt handle.
func (h *Handler) remoteLiveNotes(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID, action string) {
	live, ok := store.(liveNotesStore)
	if !ok {
		writeError(w, http.StatusNotImplemented, "not_supported", "Live steer notes are not supported by this server.")
		return
	}
	switch action {
	case "take", "close":
		var request struct {
			remoteAttemptRequest
			// Final is set when the agent's turn has ended, so waiting notes are taken without the settle time.
			Final bool `json:"final,omitempty"`
		}
		if !decodeRemoteWorkerJSON(w, r, &request, maxRemoteWorkerRequestBytes) {
			return
		}
		attempt, ok := remoteAttemptHandle(jobID, request.remoteAttemptRequest)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		if action == "close" {
			if err := live.CloseLiveNotes(attempt); err != nil {
				writeRemoteWorkerStoreError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		batch, err := live.TakeLiveNotes(attempt, request.Final)
		if err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		response := remoteLiveBatchResponse{Batch: batch.Batch, Notes: make([]remoteLiveNoteDTO, 0, len(batch.Notes))}
		for _, note := range batch.Notes {
			response.Notes = append(response.Notes, remoteLiveNoteDTO{Author: note.Author, Role: note.Role, At: note.At, Body: note.Body})
		}
		writeJSON(w, http.StatusOK, response)
	case "ack":
		var request struct {
			remoteAttemptRequest
			Batch     int64 `json:"batch"`
			Delivered bool  `json:"delivered"`
		}
		if !decodeRemoteWorkerJSON(w, r, &request, maxRemoteWorkerRequestBytes) {
			return
		}
		attempt, ok := remoteAttemptHandle(jobID, request.remoteAttemptRequest)
		if !ok || request.Batch < 1 {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		if err := live.AckLiveNotes(attempt, request.Batch, request.Delivered); err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	}
}

func (h *Handler) remoteFinish(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, jobID string) {
	var request remoteFinishRequest
	if !decodeRemoteWorkerJSON(w, r, &request, maxRemoteFinishRequestBytes) {
		return
	}
	attempt, ok := remoteAttemptHandle(jobID, request.remoteAttemptRequest)
	if !ok || !request.Status.Terminal() {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if request.Evidence == nil || request.Evidence.Checks == nil || request.Evidence.Limitations == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	evidence := restjobs.VerificationEvidence{Failure: request.Evidence.Failure, Reply: request.Evidence.Reply, ReplyTruncated: request.Evidence.ReplyTruncated, Limitations: request.Evidence.Limitations, Checks: make([]restjobs.VerificationCheck, len(request.Evidence.Checks)), Changes: request.Evidence.Changes, ChangesTruncated: request.Evidence.ChangesTruncated, Notes: request.Evidence.Notes, NotesLeftOut: request.Evidence.NotesLeftOut, AwaitingAnswer: request.Evidence.AwaitingAnswer}
	if !request.Evidence.Usage.Valid() || request.Evidence.Usage != nil && request.Evidence.Isolation == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if mode := request.Evidence.Isolation; mode != "" {
		if mode != restjobs.IsolationProcess && mode != restjobs.IsolationSandbox {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		evidence.Run = &restjobs.RunSummary{Isolation: mode, Usage: request.Evidence.Usage}
	}
	for index, check := range request.Evidence.Checks {
		evidence.Checks[index] = restjobs.VerificationCheck(check)
	}
	evidence.Report = restjobs.ParseAgentReport(request.Evidence.Report, func(text string) string { return text })
	evidence.SettleReport(request.Status)
	if !validRemoteEvidence(evidence) || evidence.Reply != "" && request.Status == restjobs.StatusCanceled || evidence.AwaitingAnswer != nil && request.Status != restjobs.StatusSucceeded ||
		evidence.Failure != "" && (evidence.Failure.Reason() == "" || request.Status != restjobs.StatusFailed) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	var err error
	if request.HandIn != nil {
		records, ok := store.(handInStore)
		if !ok || request.Status != restjobs.StatusSucceeded || !validHandIn(*request.HandIn) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		var plan restjobs.HandInPlan
		if err := h.takeHandIn(r.Context(), records, attempt, *request.HandIn, &evidence, &plan); err != nil {
			writeRemoteWorkerStoreError(w, err)
			return
		}
		err = records.FinishHandInAttempt(attempt, evidence, request.Publication, plan)
	} else if request.Publication != nil {
		publicationStore, ok := store.(interface {
			FinishRemotePublicationAttempt(restjobs.AttemptHandle, restjobs.Status, restjobs.VerificationEvidence, restjobs.RemotePublicationResult) error
		})
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
			return
		}
		err = publicationStore.FinishRemotePublicationAttempt(attempt, request.Status, evidence, *request.Publication)
	} else {
		err = store.FinishRemoteAttempt(attempt, request.Status, evidence)
	}
	if err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	if s, ok := store.(*restjobs.PostgresStore); ok && request.Status == restjobs.StatusSucceeded && evidence.AwaitingAnswer == nil {
		if id, err := s.LastTaskThread(r.Context(), jobID); err == nil && id != "" {
			select {
			case h.reviewWake <- id:
			default:
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "finished"})
}

func remoteAttemptHandle(jobID string, request remoteAttemptRequest) (restjobs.AttemptHandle, bool) {
	attempt := restjobs.AttemptHandle{JobID: jobID, Generation: request.Generation, OwnerToken: request.OwnerToken, WorkerID: request.WorkerID, BootID: request.BootID}
	if !remoteJobIDPattern.MatchString(jobID) || request.Generation < 1 || len(request.OwnerToken) != 64 || !remoteWorkerTokenPattern.MatchString(request.OwnerToken) || !remoteWorkerIDPattern.MatchString(request.WorkerID) || !remoteWorkerIDPattern.MatchString(request.BootID) {
		return restjobs.AttemptHandle{}, false
	}
	return attempt, true
}

var remoteJobIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
var remoteWorkerTokenPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func validRemoteEvidence(evidence restjobs.VerificationEvidence) bool {
	return restjobs.ValidTaskReply(evidence.Reply, evidence.ReplyTruncated) && restjobs.ValidAwaitingAnswer(evidence.AwaitingAnswer) && (evidence.AwaitingAnswer == nil || evidence.AwaitingAnswer.Factory == nil) && restjobs.ValidChangedFiles(evidence.Changes, evidence.ChangesTruncated) && restjobs.ValidRunNotes(evidence.Notes, evidence.NotesLeftOut) && evidence.Checks != nil && evidence.Limitations != nil && restjobs.ValidVerificationChecks(evidence.Checks) && restjobs.ValidVerificationLimitations(evidence.Limitations)
}

func writeRemoteWorkerStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, restjobs.ErrNoQueuedJobs), errors.Is(err, restjobs.ErrNoWorkerSlots):
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, restjobs.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
	case errors.Is(err, restjobs.ErrCancellationPending):
		writeError(w, http.StatusConflict, "cancellation_pending", "A cancellation request must be observed before this result can be accepted.")
	case errors.Is(err, restjobs.ErrCancellationNotRequested):
		writeError(w, http.StatusConflict, "cancellation_not_requested", "A cancellation result requires an explicit cancellation request.")
	case errors.Is(err, restjobs.ErrStaleAttempt), errors.Is(err, restjobs.ErrRemoteClaimConflict), errors.Is(err, restjobs.ErrInvalidTransition):
		writeError(w, http.StatusConflict, "attempt_conflict", "Worker attempt is no longer valid.")
	default:
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Worker operation is unavailable.")
	}
}

// validRemoteReadyAgents accepts a bounded list of distinct named agents.
func validRemoteReadyAgents(names []string) bool {
	if len(names) > maxHarnessAgents+maxCreatedAgents {
		return false
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || !agentNamePattern.MatchString(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}
