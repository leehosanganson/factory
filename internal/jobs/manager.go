// Package restjobs contains the process-local REST job admission and inspection
// model. It does not execute jobs or persist records.
package restjobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/modelusage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

var (
	ErrInvalidInput                = errors.New("invalid job input")
	ErrIdempotencyConflict         = errors.New("idempotency key conflicts with an existing request")
	ErrProvenanceConflict          = errors.New("issue provenance conflicts with an existing request")
	ErrQueueFull                   = errors.New("job queue is full")
	ErrRegistryFull                = errors.New("job registry is full")
	ErrNotFound                    = errors.New("job not found")
	ErrInvalidTransition           = errors.New("invalid job status transition")
	ErrThreadClosed                = errors.New("Thread is completed")
	ErrNoQueuedJobs                = errors.New("no queued jobs")
	ErrNoWorkerSlots               = errors.New("no worker slots available")
	ErrManagerClosed               = errors.New("job manager is closed")
	ErrStaleAttempt                = errors.New("stale worker attempt")
	ErrRemoteClaimConflict         = errors.New("remote claim ID conflicts with another worker, boot, or repository capability set")
	ErrCancellationPending         = errors.New("job cancellation is pending")
	ErrCancellationNotRequested    = errors.New("job cancellation was not requested")
	ErrInvalidProviderRecovery     = errors.New("invalid provider recovery data")
	ErrProviderRecoveryUnavailable = errors.New("provider recovery data is unavailable")
)

var ErrGitHubWebhookUnavailable = errors.New("GitHub issue webhook admission is unavailable for this store")

func validateProviderOutcome(outcome ProviderOutcome) error {
	if !ValidProviderRepository(outcome.Provider, outcome.Repository) || outcome.Number <= 0 || outcome.Branch == "" || outcome.Commit == "" || outcome.State != "open" || !ProviderOutcomeURLMatches(outcome.Provider, outcome.Repository, outcome.Number, outcome.URL) {
		return ErrInvalidInput
	}
	if len(outcome.Additional) > 9 {
		return ErrInvalidInput
	}
	seen := map[int]bool{outcome.Number: true}
	for _, request := range outcome.Additional {
		if request.Number <= 0 || seen[request.Number] || request.Commit == "" || request.Branch == "" || !ProviderOutcomeURLMatches(outcome.Provider, outcome.Repository, request.Number, request.URL) {
			return ErrInvalidInput
		}
		seen[request.Number] = true
	}
	return nil
}

func validRemoteRepositoryAliases(aliases []string) bool {
	if len(aliases) == 0 || len(aliases) > maxRemoteClaimRepositories {
		return false
	}
	seen := make(map[string]struct{}, len(aliases))
	for _, alias := range aliases {
		if len(alias) == 0 || len(alias) > maxRemoteRepositoryAliasBytes || !isASCIIAlphaNumeric(alias[0]) {
			return false
		}
		for i := 1; i < len(alias); i++ {
			char := alias[i]
			if !isASCIIAlphaNumeric(char) && char != '_' && char != '-' {
				return false
			}
		}
		if _, exists := seen[alias]; exists {
			return false
		}
		seen[alias] = struct{}{}
	}
	return true
}

func isASCIIAlphaNumeric(char byte) bool {
	return char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z' || char >= '0' && char <= '9'
}

func validRepositoryName(value string) bool {
	parts := strings.Split(value, "/")
	return len(parts) == 2 && parts[0] != "" && parts[1] != "" && !strings.Contains(value, "..")
}

const attemptLeaseDuration = time.Minute

const (
	// A claim's capability set is the Worker's static aliases plus connected
	// GitHub projects, which the Controller bounds separately.
	maxRemoteClaimRepositories    = 80
	maxRemoteRepositoryAliasBytes = 64
	maxRecordsLimit               = 1000
	maxConcurrentLimit            = 100_000
	maxQueueLimit                 = 100_000
	maxEventsLimit                = 200
	maxKeyBytes                   = 256
	maxAliasBytes                 = 256
	maxTaskBytes                  = 256 << 10
	maxIssueTitleBytes            = 4 << 10
	maxEventBytes                 = 4_096
	MaxVerificationChecks         = 16
	maxVerificationLimitations    = 4
	maxVerificationTextBytes      = 128

	defaultRegistryBytes = 256 << 20
	recordOverheadBytes  = 256
	eventOverheadBytes   = 64
)

// Status is a stable lifecycle value suitable for JSON serialization.
type Status string

const (
	StatusQueued    Status = "queued"
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCanceled  Status = "canceled"
)

// Terminal reports whether a status represents completed work.
func (s Status) Terminal() bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCanceled
}

// Request is the only job payload accepted by the manager. It deliberately
// contains no command, executable, or execution-mode field.
type Request struct {
	// AgentOmitted distinguishes an inherited agent from an explicit choice on answer retries.
	AgentOmitted bool `json:"-"`
	// InitialCriteria belongs only to thread creation, never to the job.
	InitialCriteria []string         `json:"-"`
	Repository      string           `json:"repository"`
	Task            string           `json:"task"`
	Issue           *int             `json:"issue,omitempty"`
	IssueProvenance *IssueProvenance `json:"issue_provenance,omitempty"`
	// ReviewedTask and ReviewedTitle are set only by ticket admission. The task includes the issue version and quoted report.
	reviewedIssue `json:"-"`
	// IssueVersion is the person's review for this admission, never a Worker input.
	IssueVersion string `json:"-"`
	// UpdateOf pins an explicit pull request update to the reviewed job.
	UpdateOf string `json:"update_of,omitempty"`
	// line is the line of work the run joins; see Snapshot.Line.
	line string
	// Agent names the Worker agent that must run the Job. Empty means the
	// Controller picks the first ready agent in its default order.
	Agent string `json:"agent,omitempty"`
	// Combine marks a notebook job that combines clashing changes. Only the
	// Controller's combine route sets it; public admission refuses the field.
	Combine *Combine `json:"combine,omitempty"`
	// Reply marks a controller-created, read-only ticket response.
	Reply *ReplyRef `json:"reply,omitempty"`
	// Sources names files in a notebook's sources folder that the agent is given to read and cite.
	// The Controller checks each name when a notebook hand-off is admitted, and the Worker checks
	// each file again before the agent starts.
	Sources     []string `json:"sources,omitempty"`
	WebResearch bool     `json:"web_research,omitempty"`
	NoPublish   bool     `json:"no_publish,omitempty"`
	// Note is the ID of the note in the database that the task names, for when it gets another name before the work
	// starts. Only the Controller sets it; public admission refuses the field.
	Note string `json:"note,omitempty"`
}

// Combine describes a combine job. Result is the job whose changes the job combines,
// Original is the first result of that chain, which the combine limit counts, and
// Request is the request text of the original result, kept for the agent's helper files.
type Combine struct {
	Result   string `json:"result"`
	Original string `json:"original"`
	Request  string `json:"request"`
}

var combineJobIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

var agentNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// ValidAgentName reports whether name is a bounded agent name. An empty name means automatic.
func ValidAgentName(name string) bool {
	return name == "" || agentNamePattern.MatchString(name)
}

// IssueProvenance identifies one explicitly dispatched GitHub issue snapshot.
// It contains bounded identity metadata only; the task remains the request body.
type IssueProvenance struct {
	Tracker          string `json:"tracker"`
	SourceRepository string `json:"source_repository"`
	IssueNumber      int    `json:"issue_number"`
	Version          string `json:"version"`
	URL              string `json:"url"`
	Title            string `json:"title"`
}

var (
	githubIssueOwnerPattern = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	githubIssueRepoPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// Config contains the process-local harness selection, capacity and payload bounds.
// Zero MaxRecords, MaxEventsPerJob, MaxTaskBytes, and RegistryBytes use bounded defaults.
// MaxRecords bounds only the memory store. SQLite and PostgreSQL keep every
// finished record and limit new work by QueueCapacity and MaxConcurrentJobs.
type Config struct {
	JobTimeout        time.Duration
	LocalHarness      HarnessSelection
	QueueCapacity     int
	MaxConcurrentJobs int
	MaxRecords        int
	MaxEventsPerJob   int
	MaxTaskBytes      int
	RegistryBytes     int64
}

// ProviderAttempt is durable identity captured immediately before the provider write.
type ProviderAttempt struct {
	Generation int64  `json:"generation,omitempty"`
	Provider   string `json:"provider"`
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit"`
	Uncertain  bool   `json:"uncertain"`
}

// ProviderObservation is a read-only provider result that does not establish
// whether an earlier write is complete or permanently stopped.
type ProviderObservation struct {
	Outcome    ProviderOutcome `json:"outcome"`
	ObservedAt time.Time       `json:"observed_at"`
}

// ProviderRecoveryRead is one consistent view of a job and its provider write
// evidence. Observation is nil when no read-only provider observation exists.
type ProviderRecoveryRead struct {
	Snapshot    Snapshot
	Attempt     ProviderAttempt
	Observation *ProviderObservation
}

// ProviderRecoveryReader is an optional store capability for consistent
// provider recovery reads. Stores that cannot provide an atomic view must not
// implement it.
type ProviderRecoveryReader interface {
	ReadProviderRecovery(string) (ProviderRecoveryRead, error)
}

// ProviderOutcome is a validated provider-side PR result.
type ProviderOutcome struct {
	Additional []DeliveredRequest `json:"additional,omitempty"`
	Provider   string             `json:"provider"`
	Repository string             `json:"repository"`
	Number     int                `json:"number"`
	URL        string             `json:"url"`
	Branch     string             `json:"branch"`
	Commit     string             `json:"commit"`
	State      string             `json:"state"`
}

type DeliveredRequest struct {
	Branch string `json:"branch"`
	Number int    `json:"number"`
	URL    string `json:"url"`
	Commit string `json:"commit"`
}

func (outcome ProviderOutcome) Equal(other ProviderOutcome) bool {
	return outcome.Provider == other.Provider && outcome.Repository == other.Repository && outcome.Number == other.Number && outcome.URL == other.URL && outcome.Branch == other.Branch && outcome.Commit == other.Commit && outcome.State == other.State && slices.Equal(outcome.Additional, other.Additional)
}

type VerificationCheck struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
	// Detail gives a short explanation of a failed, incomplete or skipped check.
	Detail string `json:"detail,omitempty"`
	// Description says what an operator-configured command check ran, such as its command line.
	// Only operators see it; the API removes it from every other view.
	Description string `json:"description,omitempty"`
	// Output is the end of what the check printed. Only a person who may read the run's
	// changed lines sees it; the API removes it from every other view.
	Output string `json:"output,omitempty"`
	// OutputTruncated reports that the check printed more than Output holds.
	OutputTruncated bool `json:"output_truncated,omitempty"`
	// DurationMS is how long the check ran. A check that did not run has none.
	DurationMS int64         `json:"duration_ms,omitempty"`
	Setup      *CheckSetup   `json:"setup,omitempty"`
	Confirmed  *[]CheckSetup `json:"confirmed,omitempty"`
}

// MaxVerificationDetailBytes bounds one check's plain detail sentence.
const MaxVerificationDetailBytes = 240

const (
	// MaxVerificationOutputBytes and MaxVerificationOutputLines bound what is kept of one check's output.
	MaxVerificationOutputBytes = 4 << 10
	MaxVerificationOutputLines = 60
	// MaxPassedOutputBytes and MaxPassedOutputLines bound it for a check that passed.
	MaxPassedOutputBytes = 1 << 10
	MaxPassedOutputLines = 15
	// MaxVerificationDurationMS is far longer than any job may run.
	MaxVerificationDurationMS = 30 * 24 * 60 * 60 * 1000
)

// MaxVerificationDescriptionBytes bounds one check's description of what it ran.
const MaxVerificationDescriptionBytes = 200

// VerificationSkippedDetail distinguishes a deliberate skip from a timeout
// without changing the outcomes accepted by older Controllers.
const VerificationSkippedDetail = "Check skipped."

const (
	VerificationNotCompleted = "not_completed"
	VerificationPassed       = "passed"
	VerificationFailed       = "failed"
	VerificationCanceled     = "canceled"

	// Named checks are project checks the Worker detected when the operator configured none.
	// They are reported as plain IDs, not check-NN labels.
	VerificationCheckTests = "tests"
	VerificationCheckLint  = "lint"
	VerificationCheckVet   = "vet"
	VerificationCheckBuild = "build"
	// VerificationCheckWebsite is the built-in check of a website's pages and local links.
	VerificationCheckWebsite = "website"

	LimitationNoChecksConfigured    = "No operator-configured verification checks were run."
	LimitationNoProjectChecksFound  = "Factory found no tests or checks to run in this project."
	LimitationNoProjectFilesChanged = "No project files changed. Checks skipped."
	LimitationAgentNotVerdict       = "Agent-reported completion is not an independent correctness verdict."
	// LimitationChecksChosenNone means the project's owner chose to check it themselves.
	LimitationChecksChosenNone = "You chose to check this project yourself."
	// LimitationNoWebPagesFound means the website check found no .html or .htm files.
	LimitationNoWebPagesFound = "Factory found no web pages (.html files) in this project."
	// LimitationNotebookChecksSkipped means the job worked in a notebook, where no project checks apply.
	LimitationNotebookChecksSkipped = "Factory did not run checks because this is a notebook."
	LimitationWebResearchEmpty      = "web research found no pages"
	// LimitationSandboxUnavailable means a sandboxed Worker's Docker host or model gateway failed the job, not the agent.
	LimitationSandboxUnavailable = "The sandbox or model gateway on the Worker failed, not the agent."
	LimitationDownload           = "Factory could not save the download."
	LimitationWorkNotKept        = "Factory could not keep the unfinished work."
	// LimitationStoppedWorkNotKept means a person stopped a sandboxed run and its changes could not be kept for the next run.
	LimitationStoppedWorkNotKept = "The run was stopped, and its changes could not be kept."
	// LimitationNotePausedWorkNotKept means a steer note paused a sandboxed run and its work could not be kept, so the agent started again.
	LimitationNotePausedWorkNotKept = "A note paused the agent, but Factory could not keep its work so far. It started again with your note."
)

const MaxTaskReplyBytes = 8 << 10

// MaxChangedFiles bounds the changed-file list recorded for one attempt.
const MaxChangedFiles = 50

// MaxChangedFilePathBytes bounds one repository-relative changed path.
const MaxChangedFilePathBytes = 512

// MaxChangedFilePreviewBytes bounds the diff text kept for one changed file.
const MaxChangedFilePreviewBytes = 4 << 10

// MaxChangesPreviewBytes bounds the diff text kept for all changed files together.
const MaxChangesPreviewBytes = 32 << 10

// ChangedFile describes one path the attempt changed relative to its base commit.
// Preview holds the start of its unified diff hunks so the owner can read the change.
type ChangedFile struct {
	Path             string `json:"path"`
	Added            int    `json:"added"`
	Deleted          int    `json:"deleted"`
	Binary           bool   `json:"binary,omitempty"`
	Preview          string `json:"preview,omitempty"`
	PreviewTruncated bool   `json:"preview_truncated,omitempty"`
}

const (
	// MaxRunNotes bounds the notes listed for one run, and MaxRunNotesTotal how many a run is given.
	MaxRunNotes      = 200
	MaxRunNotesTotal = 500
	// MaxRunNoteTitleRunes bounds the title of one listed note.
	MaxRunNoteTitleRunes = 200
)

// RunNote is a page of a notebook the run got a copy of, with the title it had then.
type RunNote struct {
	Folder string `json:"folder"` // Folder is the alias of the notebook.
	File   string `json:"file"`   // File is the page's file in that notebook, as the notebook API names it.
	Title  string `json:"title"`
	Kind   string `json:"kind,omitempty"` // Kind is one of projectsfolder.PageTypes, or empty for a plain note.
}

type ModelUsage = modelusage.Report

// RunSummary keeps the harness report separate from the Controller's choice of service and model.
type RunSummary struct {
	Usage     *ModelUsage `json:"usage,omitempty"`
	Service   string      `json:"service"`
	Isolation string      `json:"isolation"`
	// Model is the one the run was claimed with. Runs from before it was recorded have none.
	Model string `json:"model,omitempty"`
	RunFacts
}

// RunFacts say what did a run, as its Worker said it at the claim. They never change later. An empty one is not known.
type RunFacts struct {
	WorkerProfile        string `json:"worker_profile,omitempty"`
	WorkerProfileVersion string `json:"worker_profile_version,omitempty"`
	// Program is the public name of the coding agent, such as Claude Code.
	Program        string `json:"program,omitempty"`
	ProgramVersion string `json:"program_version,omitempty"`
}

const (
	IsolationSandbox = "sandbox"
	IsolationProcess = "process"
)

// VerificationEvidence carries check results and private run, reply and changed-file details.
type VerificationEvidence struct {
	Failure          Failure             `json:"failure,omitempty"`
	Run              *RunSummary         `json:"run,omitempty"`
	Checks           []VerificationCheck `json:"checks"`
	Limitations      []string            `json:"limitations"`
	Reply            string              `json:"reply,omitempty"`
	ReplyTruncated   bool                `json:"reply_truncated,omitempty"`
	Changes          []ChangedFile       `json:"changes,omitempty"`
	ChangesTruncated bool                `json:"changes_truncated,omitempty"`
	// Notes are the project's notes the run was given, the newest change first. NotesLeftOut counts, by notebook, the
	// ones a full list has no room for, so that a person is told only of those in notebooks they may open.
	Notes          []RunNote       `json:"notes,omitempty"`
	NotesLeftOut   map[string]int  `json:"notes_left_out,omitempty"`
	AwaitingAnswer *AwaitingAnswer `json:"awaiting_answer,omitempty"`
	// Report is what the agent handed in about its turn. It decides nothing but the question, and who may read it
	// follows Reply.
	Report *AgentReport `json:"report,omitempty"`
}

// MaxAwaitingQuestionRunes bounds the question an agent asks the person.
const MaxAwaitingQuestionRunes = 500

// AwaitingAnswer records that a finished attempt needs a decision from the
// person. Its presence is the flag; the Question is private to the owner.
type AwaitingAnswer struct {
	Question string `json:"question"`
	// Factory is set when Factory itself asks. A Worker never sends it.
	Factory *FactoryQuestion `json:"factory,omitempty"`
}

// ValidAwaitingAnswer reports whether an optional question is a bounded,
// single-line text with no control characters.
func ValidAwaitingAnswer(answer *AwaitingAnswer) bool {
	if answer == nil {
		return true
	}
	return utf8.RuneCountInString(answer.Question) >= 1 && utf8.RuneCountInString(answer.Question) <= MaxAwaitingQuestionRunes && validText(answer.Question, 1, 4*MaxAwaitingQuestionRunes, false)
}

// AnswerOnly reports a public reply without a question or file changes.
func (e VerificationEvidence) AnswerOnly() bool {
	return e.AwaitingAnswer == nil && strings.TrimSpace(e.Reply) != "" && len(e.Changes) == 0 && !e.ChangesTruncated
}

func ValidTaskReply(reply string, truncated bool) bool {
	return (reply != "" || !truncated) && validText(reply, 0, MaxTaskReplyBytes, true)
}

// ValidChangedFiles reports whether changes is a bounded, repository-relative list
// with non-negative counts and a truncation flag that only a full list can carry.
func ValidChangedFiles(changes []ChangedFile, truncated bool) bool {
	if len(changes) > MaxChangedFiles || truncated && len(changes) != MaxChangedFiles {
		return false
	}
	previewBytes := 0
	for _, change := range changes {
		if !ValidChangedFile(change) {
			return false
		}
		previewBytes += len(change.Preview)
	}
	return previewBytes <= MaxChangesPreviewBytes
}

// ValidChangedFile reports whether one entry has a safe relative path and valid counts.
func ValidChangedFile(change ChangedFile) bool {
	if !validChangedFilePath(change.Path) || change.Added < 0 || change.Deleted < 0 || change.Binary && (change.Added != 0 || change.Deleted != 0) {
		return false
	}
	if change.Binary && change.Preview != "" || change.PreviewTruncated && change.Preview == "" {
		return false
	}
	return validText(change.Preview, 0, MaxChangedFilePreviewBytes, true)
}

func validChangedFilePath(path string) bool {
	if !validText(path, 1, MaxChangedFilePathBytes, false) || strings.HasPrefix(path, "/") {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			return false
		}
	}
	return true
}

// ListRunNotes splits what a run was given into the notes its evidence lists and the numbers of the others by notebook.
func ListRunNotes(given []RunNote) (notes []RunNote, leftOut map[string]int) {
	if len(given) <= MaxRunNotes {
		return given, nil
	}
	leftOut = map[string]int{}
	for _, note := range given[MaxRunNotes:] {
		leftOut[note.Folder]++
	}
	return given[:MaxRunNotes], leftOut
}

// NotesTotal is how many notes the run was given, as far as this evidence tells.
func (e VerificationEvidence) NotesTotal() int {
	total := len(e.Notes)
	for _, count := range e.NotesLeftOut {
		total += count
	}
	return total
}

// ValidRunNotes reports whether notes lists distinct pages of notebooks, and leftOut others only when that list is full.
func ValidRunNotes(notes []RunNote, leftOut map[string]int) bool {
	if len(notes) > MaxRunNotes || len(leftOut) > 0 && len(notes) < MaxRunNotes {
		return false
	}
	room := MaxRunNotesTotal - len(notes)
	for folder, count := range leftOut {
		if !projectsfolder.ValidName(folder) || count < 1 || count > room {
			return false
		}
		room -= count
	}
	type page struct{ folder, file string }
	seen := make(map[page]bool, len(notes))
	for _, note := range notes {
		key := page{note.Folder, note.File}
		if seen[key] || !projectsfolder.ValidName(note.Folder) || !projectsfolder.ValidPagePath("pages/"+note.File) || !validRunNoteTitle(note.Title) ||
			note.Kind != "" && !slices.Contains(projectsfolder.PageTypes, note.Kind) {
			return false
		}
		seen[key] = true
	}
	return true
}

func validRunNoteTitle(title string) bool {
	return validText(title, 1, 4*MaxRunNoteTitleRunes, false) && utf8.RuneCountInString(title) <= MaxRunNoteTitleRunes && !strings.ContainsAny(title, "\u2028\u2029")
}

func validateVerificationEvidence(evidence VerificationEvidence) error {
	if evidence.Failure != "" && evidence.Failure.Reason() == "" {
		return ErrInvalidInput
	}
	if run := evidence.Run; run != nil && (!run.Usage.Valid() || run.Isolation != IsolationSandbox && run.Isolation != IsolationProcess) {
		return ErrInvalidInput
	}
	if !ValidTaskReply(evidence.Reply, evidence.ReplyTruncated) || !ValidChangedFiles(evidence.Changes, evidence.ChangesTruncated) || !ValidRunNotes(evidence.Notes, evidence.NotesLeftOut) {
		return ErrInvalidInput
	}
	if !ValidVerificationChecks(evidence.Checks) || !ValidVerificationLimitations(evidence.Limitations) || !ValidAwaitingAnswer(evidence.AwaitingAnswer) || !evidence.Report.valid() {
		return ErrInvalidInput
	}
	return nil
}

// ValidVerificationChecks reports whether checks is one of two forms, never mixed: ordered
// generated labels check-01, check-02, and so on from the start, or named IDs (tests, lint,
// vet, build) that each appear at most once, in any order. Both forms share the check cap.
func ValidVerificationChecks(checks []VerificationCheck) bool {
	if len(checks) > MaxVerificationChecks {
		return false
	}
	named := len(checks) > 0 && namedVerificationCheck(checks[0].Name)
	seen := make(map[string]bool, len(checks))
	for index, check := range checks {
		if !check.validSetup() {
			return false
		}
		if !validVerificationOutcome(check.Outcome) || !validText(check.Detail, 0, MaxVerificationDetailBytes, false) || !validText(check.Description, 0, MaxVerificationDescriptionBytes, false) || !ValidCheckOutput(check.Outcome, check.Output, check.DurationMS) {
			return false
		}
		if named {
			if !namedVerificationCheck(check.Name) || seen[check.Name] {
				return false
			}
			seen[check.Name] = true
		} else if check.Name != fmt.Sprintf("check-%02d", index+1) {
			return false
		}
	}
	return true
}

// CheckOutputLimits is how much of the output of a check with this outcome is kept.
func CheckOutputLimits(outcome string) (maxBytes, maxLines int) {
	if outcome == VerificationPassed {
		return MaxPassedOutputBytes, MaxPassedOutputLines
	}
	return MaxVerificationOutputBytes, MaxVerificationOutputLines
}

// ValidCheckOutput reports whether one check's kept output and duration are safe to store and show.
// Output that was cut may have nothing left that can be shown.
func ValidCheckOutput(outcome, output string, durationMS int64) bool {
	maxBytes, maxLines := CheckOutputLimits(outcome)
	return validText(output, 0, maxBytes, true) && strings.Count(output, "\n") < maxLines &&
		durationMS >= 0 && durationMS <= MaxVerificationDurationMS
}

// ChecksWithoutOutput copies checks without what they printed, for a view that does not show the changed lines.
func ChecksWithoutOutput(checks []VerificationCheck) []VerificationCheck {
	checks = slices.Clone(checks)
	for index := range checks {
		checks[index].Output, checks[index].OutputTruncated = "", false
		checks[index].Setup, checks[index].Confirmed = nil, nil
	}
	return checks
}

// ValidVerificationLimitations reports whether every limitation is from the closed set and fits its byte bound.
func ValidVerificationLimitations(limitations []string) bool {
	if len(limitations) > maxVerificationLimitations {
		return false
	}
	for _, limitation := range limitations {
		if len(limitation) > maxVerificationTextBytes || !knownVerificationLimitation(limitation) {
			return false
		}
	}
	return true
}

func namedVerificationCheck(name string) bool {
	switch name {
	case VerificationCheckTests, VerificationCheckLint, VerificationCheckVet, VerificationCheckBuild, VerificationCheckWebsite:
		return true
	}
	return false
}

func knownVerificationLimitation(limitation string) bool {
	switch limitation {
	case LimitationNoChecksConfigured, LimitationNoProjectChecksFound, LimitationNoProjectFilesChanged, LimitationAgentNotVerdict, LimitationChecksChosenNone, LimitationNoWebPagesFound, LimitationNotebookChecksSkipped, LimitationWebResearchEmpty, LimitationSandboxUnavailable, LimitationStoppedWorkNotKept, LimitationWorkNotKept, LimitationDownload, LimitationNotePausedWorkNotKept:
		return true
	}
	return false
}

func validVerificationOutcome(outcome string) bool {
	switch outcome {
	case VerificationNotCompleted, VerificationPassed, VerificationFailed, VerificationCanceled:
		return true
	}
	return false
}

// AttemptHandle is the immutable fencing identity issued for one worker claim.
// Its owner token is opaque and must not be exposed to job clients.
type ProgressEventStore interface {
	RecordProgressForAttempt(AttemptHandle, ProgressSummary) error
}

type AttemptIdentityStore interface{ SetAttemptIdentity(AttemptHandle) error }

type AttemptHandle struct {
	criteria   *criteriaRun
	service    string
	model      string
	JobID      string `json:"-"`
	Generation int64  `json:"-"`
	OwnerToken string `json:"-"`
	WorkerID   string `json:"-"`
	BootID     string `json:"-"`
}

// WorkerSummary is safe attribution metadata for the currently or most recently
// persisted attempt. It contains no lease token or host-specific path.
type WorkerSummary struct {
	WorkerID string `json:"worker_id"`
	BootID   string `json:"boot_id"`
}

// ProgressSummary is a bounded allowlisted workflow stage and state.
type ProgressSummary struct {
	Stage string `json:"stage"`
	State string `json:"state"`
}

// HarnessSelection records the server-selected settings for one claim.
type HarnessSelection struct {
	// Agent is the named agent a claim runs on; empty means the single legacy agent.
	Agent string `json:"agent,omitempty"`
	// Setup stays with a repeated claim even if the agent has since moved.
	Setup string `json:"setup,omitempty"`
	// KeyProvider records eligibility for the claim's Worker, never the key itself.
	KeyProvider     string `json:"key_provider,omitempty"`
	SessionRevision uint64 `json:"session_revision,omitempty"`
	Validation      uint64 `json:"validation"`
	Revision        uint64 `json:"revision"`
	Provider        string `json:"provider"`
	Model           string `json:"model"`
	// Brief is kept with the claim, so a run keeps the one it started with.
	Brief AgentBrief `json:"brief,omitzero"`
	RunFacts
}

// AttemptClaim pairs a claimed job snapshot with its fencing identity.
type AttemptClaim struct {
	WorkingNotes bool
	Review       *StepReview
	StepPrompt   string
	// History is separate from the current run's comments and only for a fresh session.
	HistoryComments []ThreadEntry
	HistoryReplies  []ThreadReply
	Harness         HarnessSelection
	Job             Snapshot
	Attempt         AttemptHandle
	ThreadID        string
	ThreadPosition  int
	PriorWork       bool
	FreshCopy       bool
	TicketStart     int
}

// ProcessAttempt passes the claim's provider and model to the in-process executor
// without exposing the full harness settings to it.
func (c AttemptClaim) ProcessAttempt() AttemptHandle {
	c.Attempt.service, c.Attempt.model = c.Harness.Provider, c.Harness.Model
	return c.Attempt
}

// ProcessRun carries only the provider and model frozen at claim time, not live settings.
func (a AttemptHandle) ProcessRun() *RunSummary {
	return &RunSummary{Service: a.service, Model: a.model, Isolation: IsolationProcess}
}

// Snapshot holds job state. Its JSON form omits private task replies.
type Snapshot struct {
	ID                    string                `json:"id"`
	Submitter             string                `json:"submitted_by"`
	Request               Request               `json:"request"`
	Status                Status                `json:"status"`
	CancellationRequested bool                  `json:"cancellation_requested,omitempty"`
	CreatedAt             time.Time             `json:"created_at"`
	UpdatedAt             time.Time             `json:"updated_at"`
	Provider              *ProviderOutcome      `json:"provider,omitempty"`
	Verification          *VerificationEvidence `json:"verification,omitempty"`
	Worker                *WorkerSummary        `json:"worker,omitempty"`
	Steps                 []Step                `json:"-"`
	// Line is the line of work in its ticket, empty for the runs of the ticket itself; see ThreadSnapshot.decide.
	Line                   string `json:"-"`
	taskRun, staleQuestion bool
	Progress               *ProgressSummary `json:"progress,omitempty"`
	// ClaimedAgent is the agent the latest claim ran the Job on. It is set only
	// from remote claim records and is never part of the public JSON form.
	ClaimedAgent string `json:"-"`
	// Comments exist only on the claim, never on the stored Job or its public JSON.
	Comments    *TicketComments `json:"-"`
	AgentPrompt string          `json:"-"`
	// statusChangedAt is when Status got its value. UpdatedAt also moves with every progress line.
	statusChangedAt time.Time
}

// TaskRun reports whether Factory started the run for a task of its ticket. Factory wrote its Request.Task, not a person.
func (s Snapshot) TaskRun() bool { return s.taskRun }

func (s Snapshot) MarshalJSON() ([]byte, error) {
	type publicSnapshot Snapshot
	if s.Verification != nil {
		evidence := *s.Verification
		evidence.Reply, evidence.ReplyTruncated, evidence.Report = "", false, nil
		evidence.Changes, evidence.ChangesTruncated = nil, false
		evidence.Notes, evidence.NotesLeftOut = nil, nil
		evidence.Failure = ""
		evidence.Run = nil
		evidence.AwaitingAnswer = nil
		// Check descriptions are operator-only, and check output belongs with the changed lines;
		// the dashboard projects both from stored evidence itself.
		evidence.Checks = ChecksWithoutOutput(evidence.Checks)
		for index := range evidence.Checks {
			evidence.Checks[index].Description = ""
		}
		s.Verification = &evidence
	}
	return json.Marshal(publicSnapshot(s))
}

// Event is one bounded history entry.
type Event struct {
	At       time.Time `json:"at"`
	Type     string    `json:"type"`
	Message  string    `json:"message,omitempty"`
	Stage    string    `json:"stage,omitempty"`
	State    string    `json:"state,omitempty"`
	Sequence uint64    `json:"-"`
}

// History is a bounded copy of one job's retained event stream.
type History struct {
	JobID          string           `json:"job_id"`
	Events         []Event          `json:"events"`
	Truncated      bool             `json:"truncated"`
	Worker         *WorkerSummary   `json:"worker,omitempty"`
	Progress       *ProgressSummary `json:"progress,omitempty"`
	LatestSequence uint64           `json:"-"`
}

// JobSummary is the safe, compact representation returned by collection listing.
// Submitter and Title are owner-scoped projection inputs: they are never
// serialized here, and the API layer exposes Title only to the submitter.
type JobSummary struct {
	ID        string    `json:"id"`
	Status    Status    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Submitter string    `json:"-"`
	// Title is the task's first line; see TaskTitle.
	Title string `json:"-"`
	// RequestStatus is the Thread's status, set only on the newest Job of a Thread. It is empty on an
	// older Job and on a Job outside a Thread. RequestClosed is true when that Thread is completed.
	RequestStatus ThreadStatus `json:"-"`
	RequestClosed bool         `json:"-"`
}

// JobPage is an admission-ordered page bounded by SnapshotSequence. NextSequence
// is a continuation cursor for a subsequent request.
type JobPage struct {
	Jobs             []JobSummary `json:"jobs"`
	SnapshotSequence uint64       `json:"snapshot_sequence"`
	NextSequence     uint64       `json:"next_sequence,omitempty"`
	HasMore          bool         `json:"has_more"`
}

const (
	DefaultJobListLimit = 50
	MaxJobListLimit     = 100
)

// OperationalSummary reports bounded aggregate job state without job payloads.
type OperationalSummary struct {
	RetainedRecords int `json:"retained_records"`
	// RecordLimit is zero when finished records have no limit, as on SQLite and PostgreSQL.
	RecordLimit               int        `json:"record_limit"`
	QueueCapacity             int        `json:"queue_capacity"`
	Queued                    int        `json:"queued"`
	Running                   int        `json:"running"`
	Succeeded                 int        `json:"succeeded"`
	Failed                    int        `json:"failed"`
	Canceled                  int        `json:"canceled"`
	QueueSaturated            bool       `json:"queue_saturated"`
	RecoveryNeeded            int        `json:"recovery_needed"`
	WorkerMappingGeneration   *uint64    `json:"worker_mapping_generation,omitempty"`
	WorkerMappingCount        *int       `json:"worker_mapping_count,omitempty"`
	WorkerMappingReloadResult *string    `json:"worker_mapping_reload_result,omitempty"`
	WorkerMappingReloadAt     *time.Time `json:"worker_mapping_reload_at,omitempty"`
}

// RecoveryReport classifies retained work after opening a store. Only queued
// work is safe to resume automatically; running work may have performed
// external side effects and requires reconciliation.
type RecoveryReport struct {
	Resume        []Snapshot
	NeedsOperator []Snapshot
	Terminal      []Snapshot
}

// Store is the persistence contract shared by all store implementations. Implementations must make Admit atomic with respect to
// idempotency, preserve lifecycle/history consistency, and honor cancellation
// for context-bearing operations.
//
// ClaimNext and WaitClaim are unfenced single-process/admin compatibility APIs;
// they must never be used by distributed workers. Attempt-aware workers use
// ClaimNextAttempt and WaitClaimAttempt, then only the corresponding fenced
// mutation methods. Finish provides explicit synchronous compatibility control;
// no goroutines or workers are started by this package. Close stops admission,
// cancels queued jobs, and leaves running jobs for workers to finish.
type Store interface {
	Admit(idempotencyKey string, request Request) (Snapshot, bool, error)
	AdmitAs(idempotencyKey, principalID string, request Request) (Snapshot, bool, error)
	ResolveInterrupted(id string, disposition InterruptedDisposition) error
	ClaimNext() (Snapshot, error)
	WaitClaim(ctx context.Context) (Snapshot, error)
	ClaimNextAttempt() (AttemptClaim, error)
	WaitClaimAttempt(ctx context.Context) (AttemptClaim, error)
	HeartbeatAttempt(AttemptHandle) error
	AddEventForAttempt(AttemptHandle, string, string) error
	RecordStepForAttempt(AttemptHandle, Step) error
	RecordProgressForAttempt(AttemptHandle, ProgressSummary) error
	RecordProviderAttemptForAttempt(AttemptHandle, ProviderAttempt) error
	MarkProviderAttemptUncertainForAttempt(AttemptHandle) error
	RecordProviderOutcomeForAttempt(AttemptHandle, ProviderOutcome) error
	RecordVerificationEvidenceForAttempt(AttemptHandle, VerificationEvidence) error
	FinishAttempt(AttemptHandle, Status) error
	Close()
	Get(id string) (Snapshot, error)
	GetForPrincipal(id, principalID string) (Snapshot, error)
	Usage(ctx context.Context, open OpenProjects, from, to time.Time) (UsageTotals, error)
	ListJobs(ctx context.Context, afterSequence, snapshotSequence uint64, limit int) (JobPage, error)
	ListForPrincipal(ctx context.Context, principalID string, open OpenProjects, afterSequence, snapshotSequence uint64, limit int) (JobPage, error)
	RecentJobs(ctx context.Context, limit int) (JobPage, error)
	UnfinishedJobs(ctx context.Context) ([]Snapshot, error)
	CombineRuns(ctx context.Context, repository, original string) (int, error)
	History(id string) (History, error)
	EventStreamState(ctx context.Context, id string) (Snapshot, History, error)
	AddEvent(id, eventType, message string) error
	RecordProviderOutcome(id string, outcome ProviderOutcome) error
	RecordVerificationEvidence(id string, evidence VerificationEvidence) error
	Finish(id string, terminalStatus Status) error
	Cancel(id string) (Snapshot, error)
	Recover(ctx context.Context) (RecoveryReport, error)
	OperationalSummary(ctx context.Context) (OperationalSummary, error)
}

// Manager is retained as the executor-facing name for the Store contract.
type Manager interface {
	Store
}

// RecoveryClassifier reports whether a retained Job requires operator recovery
// before it can be treated as ordinary in-progress work.
type RecoveryClassifier interface {
	RecoveryNeeded(id string) bool
}

// RecoveryReader classifies a retained Job without changing recovery state.
// It returns the status used for the classification so callers can detect a
// transition since an earlier read. A read failure is not a negative result.
type RecoveryReader interface {
	ReadRecoveryNeeded(ctx context.Context, id string) (status Status, needed bool, err error)
}

// InterruptedDisposition is the bounded non-success outcome an operator may
// record for SQLite work found running at startup, only when no provider side
// effect was recorded.
type InterruptedDisposition string

const (
	InterruptedDispositionFailed   InterruptedDisposition = "failed"
	InterruptedDispositionCanceled InterruptedDisposition = "canceled"
)

// RecoveryDisposition describes what is safe to do with a persisted job after
// process restart. Running work must never be replayed automatically because
// it may have performed external side effects before interruption.
type RecoveryDisposition string

const (
	RecoveryResume         RecoveryDisposition = "resume"
	RecoveryNeedsOperator  RecoveryDisposition = "needs_operator"
	RecoveryRetainTerminal RecoveryDisposition = "retain_terminal"
)

// RecoveryDispositionFor classifies persisted statuses conservatively. Queued
// work has not been claimed and may be resumed; terminal work is retained;
// running or unknown states require operator reconciliation.
func RecoveryDispositionFor(status Status) RecoveryDisposition {
	switch status {
	case StatusQueued:
		return RecoveryResume
	case StatusSucceeded, StatusFailed, StatusCanceled:
		return RecoveryRetainTerminal
	default:
		return RecoveryNeedsOperator
	}
}

type issueProvenanceKey struct {
	tracker          string
	sourceRepository string
	issueNumber      int
	version          string
}

type idempotencyIdentity struct {
	principalID string
	key         string
}

type job struct {
	snapshot        Snapshot
	threadID        string
	providerAttempt *ProviderAttempt
	generation      int64
	ownerToken      string
	leaseUntil      time.Time
	// liveNotesGeneration is the claim generation whose Worker can take live steer notes.
	liveNotesGeneration int64
	sequence            uint64
	nextEvent           uint64
	events              []Event
	truncated           bool
	accountedBytes      uint64
	reviews             map[int]ReviewRecord
}

const legacySharedPrincipalID = "legacy-shared"

// LocalManager is an in-memory bounded registry and pending queue.
type LocalManager struct {
	reviewClaims map[string]time.Time
	projectAdmin
	files  map[string]JobFile
	proofs map[string][]ProofFile
	// assetRefs holds the asset numbered n at n-1; assetNumbers is the way back.
	assetRefs    []AssetRef
	assetNumbers map[AssetRef]int64
	stopPolicy
	mu                  sync.Mutex
	config              Config
	jobs                map[string]*job
	idempotency         map[idempotencyIdentity]string
	provenance          map[issueProvenanceKey]string
	threads             map[string]*threadRecord
	threadIdempotency   map[idempotencyIdentity]string
	threadJobKeys       map[threadJobIdentity]string
	threadAgentKeys     map[threadJobIdentity]agentKeyRecord
	requestTemplates    map[string]RequestTemplate
	projectCheckPresets map[string]string
	goals               map[string]Goal
	events              map[string]CalendarEvent
	goalThreads         map[string]string
	livePages           map[livePageKey]*memoryLivePage
	livePageComments    map[livePageKey]map[string]json.RawMessage
	liveDelegations     map[string]LiveDelegation
	notifications       []memoryNotification
	comments            []memoryComment
	replies             map[string]ReplyRef
	nextNotificationID  int64
	queue               []string
	running             int
	nextSequence        uint64
	registryBytes       uint64
	notify              chan struct{}
	threadWatchers      map[*threadWatcher]struct{}
	closed              bool
}

var _ Manager = (*LocalManager)(nil)

var errCapacityBounds = fmt.Errorf("%w: capacity bounds are outside supported limits", ErrInvalidInput)

// validateStoreConfig fills in the defaults and checks the bounds every store shares.
func validateStoreConfig(config Config) (Config, error) {
	if config.MaxRecords == 0 {
		config.MaxRecords = maxRecordsLimit
	}
	if config.MaxEventsPerJob == 0 {
		config.MaxEventsPerJob = maxEventsLimit
	}
	if config.JobTimeout == 0 {
		config.JobTimeout = 30 * time.Minute
	}
	if config.MaxTaskBytes == 0 {
		config.MaxTaskBytes = maxTaskBytes
	}
	if config.RegistryBytes == 0 {
		config.RegistryBytes = defaultRegistryBytes
	}
	if config.QueueCapacity < 1 || config.QueueCapacity > maxQueueLimit ||
		config.MaxConcurrentJobs < 1 || config.MaxConcurrentJobs > maxConcurrentLimit ||
		config.MaxRecords < 1 || config.MaxRecords > maxRecordsLimit ||
		config.MaxEventsPerJob < 1 || config.MaxEventsPerJob > maxEventsLimit ||
		config.MaxTaskBytes < 1 || config.MaxTaskBytes > maxTaskBytes ||
		config.RegistryBytes < 1 || config.RegistryBytes > defaultRegistryBytes {
		return Config{}, errCapacityBounds
	}
	return config, nil
}

// NewManager creates a process-local manager with validated positive capacity
// bounds. Queue capacity and concurrency may not exceed the record cap.
func NewManager(config Config) (*LocalManager, error) {
	config, err := validateStoreConfig(config)
	if err != nil {
		return nil, err
	}
	if config.QueueCapacity > config.MaxRecords || config.MaxConcurrentJobs > config.MaxRecords {
		return nil, errCapacityBounds
	}
	return &LocalManager{
		config:              config,
		jobs:                make(map[string]*job),
		idempotency:         make(map[idempotencyIdentity]string),
		provenance:          make(map[issueProvenanceKey]string),
		threads:             make(map[string]*threadRecord),
		replies:             make(map[string]ReplyRef),
		threadIdempotency:   make(map[idempotencyIdentity]string),
		threadJobKeys:       make(map[threadJobIdentity]string),
		threadAgentKeys:     make(map[threadJobIdentity]agentKeyRecord),
		requestTemplates:    make(map[string]RequestTemplate),
		projectCheckPresets: make(map[string]string),
		goals:               make(map[string]Goal),
		events:              make(map[string]CalendarEvent),
		goalThreads:         make(map[string]string),
		livePages:           make(map[livePageKey]*memoryLivePage),
		livePageComments:    make(map[livePageKey]map[string]json.RawMessage),
		liveDelegations:     make(map[string]LiveDelegation),
		notify:              make(chan struct{}),
	}, nil
}

// Admit validates and normalizes the key and payload before atomically checking
// replay/capacity rules and enqueuing a new record. replay is true when an
// identical retained request already exists for the key.
func (m *LocalManager) Admit(idempotencyKey string, request Request) (Snapshot, bool, error) {
	return m.AdmitAs(idempotencyKey, legacySharedPrincipalID, request)
}

// AdmitAs atomically admits a job attributed to principalID. Idempotency keys
// are scoped to that principal, while issue provenance remains globally unique.
func (m *LocalManager) AdmitAs(idempotencyKey, principalID string, request Request) (snapshot Snapshot, replay bool, err error) {
	key, normalized, err := normalizeAdmission(idempotencyKey, request, m.config.MaxTaskBytes)
	if err != nil {
		return Snapshot{}, false, err
	}
	if err := validatePublicAdmissionKey(key); err != nil {
		return Snapshot{}, false, err
	}
	principalID, err = normalizePrincipalID(principalID)
	if err != nil {
		return Snapshot{}, false, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Snapshot{}, false, ErrManagerClosed
	}
	var provenanceEntry *job
	if normalized.IssueProvenance != nil {
		provenanceKey := keyForIssueProvenance(*normalized.IssueProvenance)
		if id, ok := m.provenance[provenanceKey]; ok {
			provenanceEntry = m.jobs[id]
			if provenanceEntry == nil {
				delete(m.provenance, provenanceKey)
			} else if provenanceEntry.snapshot.Submitter != principalID {
				return Snapshot{}, false, ErrProvenanceConflict
			}
		}
	}
	identity := idempotencyIdentity{principalID: principalID, key: key}
	if id, ok := m.idempotency[identity]; ok {
		existing := m.jobs[id]
		if existing == nil {
			delete(m.idempotency, identity)
		} else if !sameRequest(existing.snapshot.Request, normalized) {
			return Snapshot{}, false, ErrIdempotencyConflict
		} else {
			return cloneSnapshot(existing.snapshot), true, nil
		}
	}
	if provenanceEntry != nil {
		if !sameRequest(provenanceEntry.snapshot.Request, normalized) {
			return Snapshot{}, false, ErrProvenanceConflict
		}
		keyBytes := uint64(recordOverheadBytes + len(key))
		if !m.makeByteRoomLocked(keyBytes, provenanceEntry) {
			return Snapshot{}, false, ErrRegistryFull
		}
		provenanceEntry.accountedBytes += keyBytes
		m.registryBytes += keyBytes
		m.idempotency[identity] = provenanceEntry.snapshot.ID
		return cloneSnapshot(provenanceEntry.snapshot), true, nil
	}
	if p := normalized.IssueProvenance; p != nil && m.githubTicketLocked(p.issueKey()) != "" {
		return Snapshot{}, false, ErrProvenanceConflict
	}
	if len(m.queue) >= m.config.QueueCapacity {
		return Snapshot{}, false, ErrQueueFull
	}
	id, err := newJobID()
	if err != nil {
		return Snapshot{}, false, fmt.Errorf("create job ID: %w", err)
	}
	now := time.Now().UTC()
	m.nextSequence++
	created := Snapshot{ID: id, Submitter: principalID, Request: normalized, Status: StatusQueued, CreatedAt: now, UpdatedAt: now}
	entry := &job{snapshot: created, sequence: m.nextSequence}
	initialEvent := Event{Type: "queued", Message: "Job admitted"}
	recordCharge := recordBytes(normalized, key, principalID)
	initialCharge := eventBytes(initialEvent)
	if !m.makeRoomLocked(recordCharge + initialCharge) {
		return Snapshot{}, false, ErrRegistryFull
	}
	entry.accountedBytes = recordCharge
	m.registryBytes += recordCharge
	m.jobs[id] = entry
	if !m.appendEventLocked(entry, initialEvent.Type, initialEvent.Message) {
		delete(m.jobs, id)
		m.registryBytes -= recordCharge
		return Snapshot{}, false, ErrRegistryFull
	}
	m.idempotency[identity] = id
	if normalized.IssueProvenance != nil {
		m.provenance[keyForIssueProvenance(*normalized.IssueProvenance)] = id
	}
	m.queue = append(m.queue, id)
	m.signalLocked()
	return cloneSnapshot(created), false, nil
}

// ClaimNext is an unfenced single-process/admin compatibility claim. It does
// not create AttemptHandle ownership state and must never be used by distributed
// workers. Use ClaimNextAttempt for worker execution.
func (m *LocalManager) ClaimNext() (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Snapshot{}, ErrManagerClosed
	}
	return m.claimLegacyLocked()
}

func (m *LocalManager) ClaimNextAttempt() (AttemptClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return AttemptClaim{}, ErrManagerClosed
	}
	return m.claimLocked()
}

// ClaimNextAttemptForWorker atomically claims a queued Job and binds its
// fencing identity to the authenticated remote Worker before it is returned.
func (m *LocalManager) ClaimNextAttemptForWorker(workerID, bootID string) (AttemptClaim, error) {
	if !WorkerIdentityValid(workerID) || !WorkerIdentityValid(bootID) {
		return AttemptClaim{}, ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return AttemptClaim{}, ErrManagerClosed
	}
	claim, err := m.claimLocked()
	if err != nil {
		return AttemptClaim{}, err
	}
	claim.Attempt.WorkerID = workerID
	claim.Attempt.BootID = bootID
	entry := m.jobs[claim.Attempt.JobID]
	if entry == nil || entry.snapshot.Status != StatusRunning || entry.generation != claim.Attempt.Generation || entry.ownerToken != claim.Attempt.OwnerToken {
		return AttemptClaim{}, ErrStaleAttempt
	}
	entry.snapshot.Worker = &WorkerSummary{WorkerID: workerID, BootID: bootID}
	claim.Job.Worker = &WorkerSummary{WorkerID: workerID, BootID: bootID}
	return claim, nil
}

// WaitClaim blocks without polling until a queued job and worker slot are
// available. This is an unfenced single-process/admin compatibility API; it
// must never be used by distributed workers. Use WaitClaimAttempt instead.
func (m *LocalManager) WaitClaim(ctx context.Context) (Snapshot, error) {
	claim, err := m.waitClaim(ctx, false)
	return claim.Job, err
}

func (m *LocalManager) WaitClaimAttempt(ctx context.Context) (AttemptClaim, error) {
	claim, err := m.waitClaim(ctx, true)
	return claim, err
}

func (m *LocalManager) waitClaim(ctx context.Context, attemptAware bool) (AttemptClaim, error) {
	if ctx == nil {
		return AttemptClaim{}, ErrInvalidInput
	}
	for {
		if err := ctx.Err(); err != nil {
			return AttemptClaim{}, err
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return AttemptClaim{}, ErrManagerClosed
		}
		if err := ctx.Err(); err != nil {
			m.mu.Unlock()
			return AttemptClaim{}, err
		}
		if len(m.queue) > 0 && m.running < m.config.MaxConcurrentJobs {
			var claim AttemptClaim
			var err error
			if attemptAware {
				claim, err = m.claimLocked()
			} else {
				var snapshot Snapshot
				snapshot, err = m.claimLegacyLocked()
				claim.Job = snapshot
			}
			m.mu.Unlock()
			return claim, err
		}
		changed := m.notify
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return AttemptClaim{}, ctx.Err()
		case <-changed:
		}
	}
}

// Close is idempotent. It atomically stops admission and claims, marks all
// queued jobs canceled with history events, and leaves running jobs unchanged
// so their workers can finish them.
func (m *LocalManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return
	}
	m.closed = true
	now := time.Now().UTC()
	for _, id := range m.queue {
		entry := m.jobs[id]
		if entry == nil || entry.snapshot.Status != StatusQueued {
			continue
		}
		if !m.appendEventLocked(entry, string(StatusCanceled), "Manager closed before job started") {
			entry.truncated = true
		}
		m.finishThreadTransitionLocked(entry, StatusCanceled, now)
	}
	m.queue = nil
	m.signalLocked()
}

func (m *LocalManager) claimLegacyLocked() (Snapshot, error) {
	if len(m.queue) == 0 {
		return Snapshot{}, ErrNoQueuedJobs
	}
	if m.running >= m.config.MaxConcurrentJobs {
		return Snapshot{}, ErrNoWorkerSlots
	}
	id := m.queue[0]
	entry := m.jobs[id]
	if entry == nil || entry.snapshot.Status != StatusQueued {
		return Snapshot{}, fmt.Errorf("queued job invariant violated")
	}
	if !m.appendEventLocked(entry, "running", "Job started") {
		entry.truncated = true
	}
	m.queue[0] = ""
	m.queue = m.queue[1:]
	entry.snapshot.Status = StatusRunning
	m.touchJobLocked(entry)
	entry.snapshot.UpdatedAt = time.Now().UTC()
	entry.snapshot.statusChangedAt = entry.snapshot.UpdatedAt
	m.running++
	return m.claimSnapshotLocked(entry), nil
}

func (m *LocalManager) claimLocked() (AttemptClaim, error) {
	if len(m.queue) == 0 {
		return AttemptClaim{}, ErrNoQueuedJobs
	}
	if m.running >= m.config.MaxConcurrentJobs {
		return AttemptClaim{}, ErrNoWorkerSlots
	}
	id := m.queue[0]
	entry := m.jobs[id]
	if entry == nil || entry.snapshot.Status != StatusQueued {
		return AttemptClaim{}, fmt.Errorf("queued job invariant violated")
	}
	token, err := newOwnerToken()
	if err != nil {
		return AttemptClaim{}, err
	}
	if entry.generation == int64(^uint64(0)>>1) {
		return AttemptClaim{}, ErrInvalidTransition
	}
	entry.generation++
	delete(m.proofs, id)
	entry.ownerToken = token
	entry.leaseUntil = time.Now().UTC().Add(attemptLeaseDuration)
	if !m.appendEventLocked(entry, "running", "Job started") {
		entry.truncated = true
	}
	m.queue[0] = ""
	m.queue = m.queue[1:]
	entry.snapshot.Status = StatusRunning
	m.touchJobLocked(entry)
	entry.snapshot.UpdatedAt = time.Now().UTC()
	entry.snapshot.statusChangedAt = entry.snapshot.UpdatedAt
	m.running++
	a := AttemptHandle{JobID: id, Generation: entry.generation, OwnerToken: entry.ownerToken}
	if t := m.threads[entry.threadID]; t != nil {
		a.criteria = newCriteriaRun(entry.threadID, t.criteria, m.config.LocalHarness.Agent)
	}
	return AttemptClaim{
		Job: m.claimSnapshotLocked(entry), Harness: m.config.LocalHarness, Attempt: a,
	}, nil
}

func newOwnerToken() (string, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", errors.New("generate worker owner token")
	}
	return hex.EncodeToString(token[:]), nil
}

func validAttemptHandle(attempt AttemptHandle) bool {
	if !validJobID(attempt.JobID) || attempt.Generation <= 0 || len(attempt.OwnerToken) != 64 || (attempt.WorkerID == "") != (attempt.BootID == "") {
		return false
	}
	for _, char := range attempt.OwnerToken {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') {
			return false
		}
	}
	if attempt.WorkerID != "" && (!validWorkerIdentity(attempt.WorkerID) || !validWorkerIdentity(attempt.BootID)) {
		return false
	}
	return true
}

func WorkerIdentityValid(value string) bool { return validWorkerIdentity(value) }

func defaultWorkerLabel(value string) string {
	if value == "" {
		return "worker-local"
	}
	return value
}

func validWorkerIdentity(value string) bool {
	if len(value) < 1 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if !(char >= 'a' && char <= 'z') && !(char >= 'A' && char <= 'Z') && !(char >= '0' && char <= '9') && char != '.' && char != '_' && char != ':' && char != '-' {
			return false
		}
	}
	return true
}

func validProgress(progress ProgressSummary) bool {
	stage := progress.Stage == "requirements" || progress.Stage == "implement" || progress.Stage == "review" || progress.Stage == "document"
	state := progress.State == "started" || progress.State == "completed" || progress.State == "failed"
	return stage && state
}

func ParseProgressEvent(message string) (*ProgressSummary, bool) {
	fields := strings.Split(message, " ")
	if len(fields) != 2 || !strings.HasPrefix(fields[0], "stage=") || !strings.HasPrefix(fields[1], "state=") {
		return nil, false
	}
	stage, state := strings.TrimPrefix(fields[0], "stage="), strings.TrimPrefix(fields[1], "state=")
	validStage := stage == "requirements" || stage == "implement" || stage == "review" || stage == "document"
	validState := state == "started" || state == "completed" || state == "failed"
	if !validStage || !validState {
		return nil, false
	}
	return &ProgressSummary{Stage: stage, State: state}, true
}

func (m *LocalManager) ownsAttemptLocked(attempt AttemptHandle) (*job, error) {
	if !validAttemptHandle(attempt) {
		return nil, ErrInvalidInput
	}
	entry := m.jobs[attempt.JobID]
	if entry == nil {
		return nil, ErrNotFound
	}
	if entry.snapshot.Status != StatusRunning || entry.generation != attempt.Generation || entry.ownerToken != attempt.OwnerToken || (attempt.WorkerID != "" && entry.snapshot.Worker != nil && (entry.snapshot.Worker.WorkerID != attempt.WorkerID || entry.snapshot.Worker.BootID != attempt.BootID)) || !time.Now().UTC().Before(entry.leaseUntil) {
		return nil, ErrStaleAttempt
	}
	return entry, nil
}

func (m *LocalManager) ReadRecoveryNeeded(ctx context.Context, id string) (status Status, needed bool, err error) {
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	// The volatile store cannot retain interrupted Jobs across a restart.
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return "", false, ErrNotFound
	}
	return entry.snapshot.Status, false, nil
}

// Get returns a defensive copy of a retained job snapshot.
func (m *LocalManager) Get(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return Snapshot{}, ErrNotFound
	}
	return cloneSnapshot(entry.snapshot), nil
}

// ReadProviderRecovery returns the snapshot and provider attempt under one
// lock. The memory store does not retain provider observations.
func (m *LocalManager) ReadProviderRecovery(id string) (ProviderRecoveryRead, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return ProviderRecoveryRead{}, ErrNotFound
	}
	if entry.providerAttempt == nil {
		return ProviderRecoveryRead{}, ErrProviderRecoveryUnavailable
	}
	return ProviderRecoveryRead{Snapshot: cloneSnapshot(entry.snapshot), Attempt: *entry.providerAttempt}, nil
}

func (m *LocalManager) readsJobLocked(entry *job, principal string) bool {
	if reply := entry.snapshot.Request.Reply; reply != nil {
		thread := m.threads[reply.ThreadID]
		return entry.snapshot.Submitter == principal && thread != nil && HoldsThread(principal, thread.submitter, thread.owner)
	}
	if entry.threadID == "" {
		return entry.snapshot.Submitter == principal
	}
	thread := m.threads[entry.threadID]
	return thread != nil && ReadsThreadJob(principal, thread.submitter, thread.owner, entry.snapshot.Submitter)
}

// GetForPrincipal hides inaccessible Jobs as missing.
func (m *LocalManager) GetForPrincipal(id, principalID string) (Snapshot, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return Snapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return Snapshot{}, ErrNotFound
	}
	if !m.readsJobLocked(entry, principalID) {
		return Snapshot{}, ErrNotFound
	}
	return cloneSnapshot(entry.snapshot), nil
}

// ListJobs returns summaries in immutable admission order. The first page captures
// a ceiling so subsequent admissions cannot shift a client's traversal.
func (m *LocalManager) ListJobs(ctx context.Context, afterSequence, snapshotSequence uint64, limit int) (JobPage, error) {
	return m.listJobs(ctx, "", OpenProjects{All: true}, afterSequence, snapshotSequence, limit)
}

// ListForPrincipal filters by submitter and open project before pagination is applied. A Job is as open as its Thread.
func (m *LocalManager) ListForPrincipal(ctx context.Context, principalID string, open OpenProjects, afterSequence, snapshotSequence uint64, limit int) (JobPage, error) {
	principalID, err := normalizePrincipalID(principalID)
	if err != nil {
		return JobPage{}, err
	}
	return m.listJobs(ctx, principalID, open, afterSequence, snapshotSequence, limit)
}

func (m *LocalManager) listJobs(ctx context.Context, principalID string, open OpenProjects, afterSequence, snapshotSequence uint64, limit int) (JobPage, error) {
	if err := validateJobPageRequest(ctx, afterSequence, snapshotSequence, limit); err != nil {
		return JobPage{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return JobPage{}, err
	}
	if snapshotSequence == 0 {
		snapshotSequence = m.nextSequence
	}
	ordered := make([]*job, 0, limit+1)
	for _, entry := range m.jobs {
		if entry.snapshot.Request.Reply != nil || (principalID != "" && (entry.snapshot.Submitter != principalID || !m.readsJobLocked(entry, principalID))) || entry.sequence <= afterSequence || entry.sequence > snapshotSequence || !m.jobOpenLocked(entry, open) {
			continue
		}
		index := sort.Search(len(ordered), func(i int) bool { return ordered[i].sequence >= entry.sequence })
		if index >= limit+1 {
			continue
		}
		ordered = append(ordered, nil)
		copy(ordered[index+1:], ordered[index:])
		ordered[index] = entry
		if len(ordered) > limit+1 {
			ordered = ordered[:limit+1]
		}
	}
	page := JobPage{Jobs: make([]JobSummary, 0, limit), SnapshotSequence: snapshotSequence, HasMore: len(ordered) > limit}
	if page.HasMore {
		ordered = ordered[:limit]
	}
	for _, entry := range ordered {
		summary := summarize(entry.snapshot)
		if thread := m.threads[entry.threadID]; thread != nil && len(thread.jobIDs) > 0 && thread.jobIDs[len(thread.jobIDs)-1] == entry.snapshot.ID {
			request := m.threadSnapshotLocked(thread).Thread
			summary.RequestStatus, summary.RequestClosed = request.Status, request.CompletedAt != nil
		}
		page.Jobs = append(page.Jobs, summary)
		page.NextSequence = entry.sequence
	}
	if !page.HasMore {
		page.NextSequence = 0
	}
	return page, nil
}

func (m *LocalManager) jobOpenLocked(entry *job, open OpenProjects) bool {
	if open.All {
		return true
	}
	thread := m.threads[entry.threadID]
	return open.has(entry.snapshot.Request.Repository) && (thread == nil || m.threadOpenLocked(thread, open))
}

// jobPageRequestSQL adds RequestStatus and RequestClosed to a page of Jobs in one statement. status is the store's
// Thread status SQL for the Thread request.id, so the Job listing and the Thread listing cannot disagree. The page
// is already limited, so the status is derived only for the Jobs it returns.
func jobPageRequestSQL(page, status string) string {
	return `SELECT page.*,CASE WHEN request.id IS NULL THEN '' ELSE (` + status + `) END,request.completed_at IS NOT NULL
		FROM (` + page + `) page
		LEFT JOIN factory_thread_jobs latest ON latest.job_id=page.id AND latest.position=(SELECT MAX(position) FROM factory_thread_jobs newest WHERE newest.thread_id=latest.thread_id)
		LEFT JOIN factory_threads request ON request.id=latest.thread_id
		ORDER BY page.queue_sequence`
}

func validateJobPageRequest(ctx context.Context, afterSequence, snapshotSequence uint64, limit int) error {
	maxSequence := uint64(^uint64(0) >> 1)
	if ctx == nil || limit < 1 || limit > MaxJobListLimit || afterSequence > maxSequence || snapshotSequence > maxSequence || (snapshotSequence == 0 && afterSequence != 0) || (snapshotSequence != 0 && afterSequence > snapshotSequence) {
		return ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func summarize(snapshot Snapshot) JobSummary {
	return JobSummary{ID: snapshot.ID, Status: snapshot.Status, CreatedAt: snapshot.CreatedAt, UpdatedAt: snapshot.UpdatedAt, Submitter: snapshot.Submitter, Title: TaskTitle(snapshot.Request.Task)}
}

// History returns a defensive copy of the retained bounded event history.
func (m *LocalManager) History(id string) (History, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return History{}, ErrNotFound
	}
	events := append([]Event(nil), entry.events...)
	return History{JobID: id, Events: events, Truncated: entry.truncated, Worker: cloneWorker(entry.snapshot.Worker), Progress: cloneProgress(entry.snapshot.Progress), LatestSequence: entry.nextEvent}, nil
}

func (m *LocalManager) EventStreamState(ctx context.Context, id string) (Snapshot, History, error) {
	if ctx == nil {
		return Snapshot{}, History{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, History{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Snapshot{}, History{}, err
	}
	entry := m.jobs[id]
	if entry == nil {
		return Snapshot{}, History{}, ErrNotFound
	}
	events := append([]Event(nil), entry.events...)
	history := History{JobID: id, Events: events, Truncated: entry.truncated, Worker: cloneWorker(entry.snapshot.Worker), Progress: cloneProgress(entry.snapshot.Progress), LatestSequence: entry.nextEvent}
	return cloneSnapshot(entry.snapshot), history, nil
}

// Recover classifies retained records without mutating them. The local backend
// starts empty after process launch; durable implementations use the same
// contract to identify queued work and interrupted work requiring reconciliation.
func (m *LocalManager) OperationalSummary(ctx context.Context) (OperationalSummary, error) {
	if ctx == nil {
		return OperationalSummary{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return OperationalSummary{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	summary := OperationalSummary{RetainedRecords: len(m.jobs), RecordLimit: m.config.MaxRecords, QueueCapacity: m.config.QueueCapacity, QueueSaturated: len(m.queue) >= m.config.QueueCapacity}
	for _, entry := range m.jobs {
		if err := ctx.Err(); err != nil {
			return OperationalSummary{}, err
		}
		switch RecoveryDispositionFor(entry.snapshot.Status) {
		case RecoveryResume:
			summary.Queued++
		case RecoveryNeedsOperator:
			summary.Running++
		case RecoveryRetainTerminal:
			switch entry.snapshot.Status {
			case StatusSucceeded:
				summary.Succeeded++
			case StatusFailed:
				summary.Failed++
			case StatusCanceled:
				summary.Canceled++
			}
		}
	}
	return summary, nil
}

func (m *LocalManager) Recover(ctx context.Context) (RecoveryReport, error) {
	if ctx == nil {
		return RecoveryReport{}, ErrInvalidInput
	}
	if err := ctx.Err(); err != nil {
		return RecoveryReport{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var report RecoveryReport
	for _, entry := range m.jobs {
		if err := ctx.Err(); err != nil {
			return RecoveryReport{}, err
		}
		snapshot := cloneSnapshot(entry.snapshot)
		switch RecoveryDispositionFor(entry.snapshot.Status) {
		case RecoveryResume:
			report.Resume = append(report.Resume, snapshot)
		case RecoveryNeedsOperator:
			report.NeedsOperator = append(report.NeedsOperator, snapshot)
		case RecoveryRetainTerminal:
			report.Terminal = append(report.Terminal, snapshot)
		}
	}
	return report, nil
}

// AddEvent appends a bounded event to any retained job. Event strings must be
// valid UTF-8 and within fixed byte limits.
func (m *LocalManager) AddEvent(id, eventType, message string) error {
	eventType = strings.TrimSpace(eventType)
	message = strings.TrimSpace(message)
	if !validText(eventType, 1, 64, false) || !validText(message, 0, maxEventBytes, true) {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return ErrNotFound
	}
	if entry.generation > 0 || entry.ownerToken != "" {
		return ErrStaleAttempt
	}
	if !m.appendEventLocked(entry, eventType, message) {
		return ErrRegistryFull
	}
	return nil
}

func (m *LocalManager) HeartbeatAttempt(attempt AttemptHandle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	entry.leaseUntil = time.Now().UTC().Add(attemptLeaseDuration)
	return nil
}

func (m *LocalManager) SetAttemptIdentity(attempt AttemptHandle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	entry.snapshot.Worker = &WorkerSummary{WorkerID: defaultWorkerLabel(attempt.WorkerID), BootID: defaultWorkerLabel(attempt.BootID)}
	return nil
}

func (m *LocalManager) RecordProgressForAttempt(attempt AttemptHandle, progress ProgressSummary) error {
	if !validProgress(progress) {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	entry.snapshot.Progress = cloneProgress(&progress)
	m.touchJobLocked(entry)
	entry.snapshot.Worker = &WorkerSummary{WorkerID: defaultWorkerLabel(attempt.WorkerID), BootID: defaultWorkerLabel(attempt.BootID)}
	entry.snapshot.UpdatedAt = time.Now().UTC()
	return nil
}

func (m *LocalManager) AddEventForAttempt(attempt AttemptHandle, eventType, message string) error {
	eventType, message = strings.TrimSpace(eventType), strings.TrimSpace(message)
	if !validAttemptHandle(attempt) || !validText(eventType, 1, 64, false) || !validText(message, 0, maxEventBytes, true) {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	if !m.appendEventLocked(entry, eventType, message) {
		return ErrRegistryFull
	}
	if eventType == "stage_progress" {
		if progress, ok := ParseProgressEvent(message); ok {
			entry.snapshot.Progress = progress
		}
	}
	entry.snapshot.Worker = &WorkerSummary{WorkerID: defaultWorkerLabel(attempt.WorkerID), BootID: defaultWorkerLabel(attempt.BootID)}
	entry.leaseUntil = time.Now().UTC().Add(attemptLeaseDuration)
	return nil
}

func (m *LocalManager) RecordProviderAttemptForAttempt(attemptHandle AttemptHandle, attempt ProviderAttempt) error {
	if !validAttemptHandle(attemptHandle) || attempt.Generation != attemptHandle.Generation || validateProviderAttempt(attempt) != nil || attempt.Branch != "factory/job/"+attemptHandle.JobID || !validCommitID(attempt.Commit) {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attemptHandle)
	if err != nil {
		return err
	}
	if entry.snapshot.Request.Reply != nil {
		return ErrInvalidInput
	}
	if entry.providerAttempt != nil {
		if *entry.providerAttempt != attempt {
			return ErrInvalidTransition
		}
		return nil
	}
	copy := attempt
	entry.providerAttempt = &copy
	return nil
}

func (m *LocalManager) MarkProviderAttemptUncertainForAttempt(attemptHandle AttemptHandle) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attemptHandle)
	if err != nil {
		return err
	}
	if entry.providerAttempt == nil {
		return ErrInvalidTransition
	}
	entry.providerAttempt.Uncertain = true
	return nil
}

func (m *LocalManager) RecordProviderOutcomeForAttempt(attempt AttemptHandle, outcome ProviderOutcome) error {
	if !validAttemptHandle(attempt) || validateProviderOutcome(outcome) != nil {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	if entry.snapshot.Request.Reply != nil {
		return ErrInvalidInput
	}
	copy := outcome
	copy.Additional = slices.Clone(outcome.Additional)
	entry.snapshot.Provider = &copy
	m.touchJobLocked(entry)
	entry.snapshot.UpdatedAt = time.Now().UTC()
	entry.leaseUntil = time.Now().UTC().Add(attemptLeaseDuration)
	return nil
}

func (m *LocalManager) RecordVerificationEvidenceForAttempt(attempt AttemptHandle, evidence VerificationEvidence) error {
	if !validAttemptHandle(attempt) || validateVerificationEvidence(evidence) != nil {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	if entry.snapshot.Request.Reply != nil && invalidReplyEvidence(evidence) {
		return ErrInvalidInput
	}
	if !m.recordEvidenceLocked(entry, evidence) {
		return ErrRegistryFull
	}
	m.touchJobLocked(entry)
	entry.snapshot.UpdatedAt = time.Now().UTC()
	entry.leaseUntil = time.Now().UTC().Add(attemptLeaseDuration)
	return nil
}

func (m *LocalManager) RecordProviderOutcome(id string, outcome ProviderOutcome) error {
	if err := validateProviderOutcome(outcome); err != nil {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return ErrNotFound
	}
	if entry.generation > 0 || entry.ownerToken != "" {
		return ErrStaleAttempt
	}
	if entry.snapshot.Status != StatusRunning {
		return ErrInvalidTransition
	}
	if entry.snapshot.Request.Reply != nil {
		return ErrInvalidInput
	}
	copy := outcome
	copy.Additional = slices.Clone(outcome.Additional)
	entry.snapshot.Provider = &copy
	m.touchJobLocked(entry)
	entry.snapshot.UpdatedAt = time.Now().UTC()
	return nil
}

func (m *LocalManager) RecordVerificationEvidence(id string, evidence VerificationEvidence) error {
	if validateVerificationEvidence(evidence) != nil {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return ErrNotFound
	}
	if entry.generation > 0 || entry.ownerToken != "" {
		return ErrStaleAttempt
	}
	if entry.snapshot.Status != StatusRunning {
		return ErrInvalidTransition
	}
	if entry.snapshot.Request.Reply != nil && invalidReplyEvidence(evidence) {
		return ErrInvalidInput
	}
	if !m.recordEvidenceLocked(entry, evidence) {
		return ErrRegistryFull
	}
	m.touchJobLocked(entry)
	entry.snapshot.UpdatedAt = time.Now().UTC()
	return nil
}

// ResolveInterrupted is unsupported by the volatile store: it has no durable
// startup recovery classification to authorize an operator disposition.
func (m *LocalManager) ResolveInterrupted(id string, disposition InterruptedDisposition) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.jobs[id] == nil {
		return ErrNotFound
	}
	return ErrInvalidTransition
}

func (m *LocalManager) Cancel(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cancelLocked(id)
}
func (m *LocalManager) cancelLocked(id string) (Snapshot, error) {
	entry := m.jobs[id]
	if entry == nil {
		return Snapshot{}, ErrNotFound
	}
	switch entry.snapshot.Status {
	case StatusQueued:
		now := time.Now().UTC()
		if !m.appendEventLocked(entry, string(StatusCanceled), "Job canceled before start") {
			entry.truncated = true
		}
		for index, queuedID := range m.queue {
			if queuedID == id {
				m.queue = append(m.queue[:index], m.queue[index+1:]...)
				break
			}
		}
		m.finishThreadTransitionLocked(entry, StatusCanceled, now)
		m.signalLocked()
		return cloneSnapshot(entry.snapshot), nil
	case StatusRunning:
		if entry.snapshot.CancellationRequested {
			return cloneSnapshot(entry.snapshot), nil
		}
		entry.snapshot.CancellationRequested = true
		m.touchJobLocked(entry)
		entry.snapshot.UpdatedAt = time.Now().UTC()
		if !m.appendEventLocked(entry, "cancel_requested", "Cancellation requested") {
			entry.truncated = true
		}
		m.signalLocked()
		return cloneSnapshot(entry.snapshot), nil
	default:
		return Snapshot{}, ErrInvalidTransition
	}
}

func (m *LocalManager) FinishAttempt(attempt AttemptHandle, terminalStatus Status) error {
	if !validAttemptHandle(attempt) || !terminalStatus.Terminal() {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(attempt)
	if err != nil {
		return err
	}
	if err := m.refuseAnswerLocked(entry, terminalStatus); err != nil {
		return err
	}
	if !m.appendEventLocked(entry, string(terminalStatus), "Job finished") {
		entry.truncated = true
	}
	if r := attempt.criteria; r != nil && terminalStatus == StatusSucceeded && !entry.snapshot.CancellationRequested {
		if t := m.threads[entry.threadID]; t != nil && entry.threadID == r.Thread {
			yes := true
			for _, line := range r.done {
				ch := CriterionChange{ID: line.ID, Revision: line.Revision, Checked: &yes, Agent: r.Agent}
				if _, _, err := ch.apply(t.criteria, ""); err == nil {
					m.touchThreadLocked(entry.threadID)
				}
			}
		}
	}
	m.finishThreadTransitionLocked(entry, terminalStatus, time.Now().UTC())
	m.running--
	m.signalLocked()
	return nil
}

func (m *LocalManager) Finish(id string, terminalStatus Status) error {
	if !terminalStatus.Terminal() {
		return ErrInvalidTransition
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry := m.jobs[id]
	if entry == nil {
		return ErrNotFound
	}
	if entry.generation > 0 || entry.ownerToken != "" {
		return ErrStaleAttempt
	}
	if entry.snapshot.Status != StatusRunning {
		return ErrInvalidTransition
	}
	if !m.appendEventLocked(entry, string(terminalStatus), "Job finished") {
		entry.truncated = true
	}
	m.finishThreadTransitionLocked(entry, terminalStatus, time.Now().UTC())
	m.running--
	m.signalLocked()
	return nil
}

func (m *LocalManager) signalLocked() {
	close(m.notify)
	m.notify = make(chan struct{})
}

// appendEventLocked evicts oldest terminal jobs, then oldest events, to reserve
// the logical bytes needed for an event. Callers keep lifecycle state transitions
// independent of event availability and mark omitted history as truncated.
func (m *LocalManager) appendEventLocked(entry *job, eventType, message string) bool {
	event := Event{At: time.Now().UTC(), Type: eventType, Message: message, Sequence: entry.nextEvent + 1}
	charge := eventBytes(event)
	limit := uint64(m.config.RegistryBytes)
	if m.registryBytes > limit {
		return false
	}

	replacedCharge := uint64(0)
	if len(entry.events) == m.config.MaxEventsPerJob {
		replacedCharge = eventBytes(entry.events[0])
	}
	needed := uint64(0)
	if charge > replacedCharge {
		needed = charge - replacedCharge
	}
	available := limit - m.registryBytes
	if needed > available {
		var reclaimable uint64
		for _, existing := range m.jobs {
			if existing == entry && replacedCharge > 0 {
				continue
			}
			if existing != entry && m.evictableLocked(existing) {
				reclaimable += existing.accountedBytes
				continue
			}
			for _, oldEvent := range existing.events {
				reclaimable += eventBytes(oldEvent)
			}
		}
		if needed-available > reclaimable {
			return false
		}
	}
	for needed > limit-m.registryBytes {
		var excludedFirst *job
		if replacedCharge > 0 {
			excludedFirst = entry
		}
		oldestTerminal := m.oldestTerminalLocked(entry)
		oldestEvent := m.oldestEventLocked(excludedFirst, replacedCharge > 0)
		if oldestTerminal != nil {
			m.removeJobLocked(oldestTerminal)
			continue
		}
		if oldestEvent == nil {
			return false
		}
		m.removeOldestEventLocked(oldestEvent)
	}
	if replacedCharge > 0 {
		m.removeOldestEventLocked(entry)
	}
	entry.nextEvent = event.Sequence
	entry.events = append(entry.events, event)
	m.registryBytes += charge
	entry.accountedBytes += charge
	return true
}

func (m *LocalManager) oldestEventLocked(excludedFirst *job, skipFirst bool) *job {
	var oldest *job
	var oldestEvent time.Time
	for _, entry := range m.jobs {
		first := 0
		if entry == excludedFirst && skipFirst {
			first = 1
		}
		if first >= len(entry.events) {
			continue
		}
		eventAt := entry.events[first].At
		if oldest == nil || eventAt.Before(oldestEvent) || (eventAt.Equal(oldestEvent) && entry.sequence < oldest.sequence) {
			oldest = entry
			oldestEvent = eventAt
		}
	}
	return oldest
}

// Evicting the initial job removes the whole ticket, including a pending stop.
func (m *LocalManager) evictableLocked(entry *job) bool {
	thread := m.threads[entry.threadID]
	return entry.snapshot.Status.Terminal() && (thread == nil || (thread.pendingStops == 0 && (thread.completedAt != nil || len(thread.dependents) == 0)) || thread.initialJobID != entry.snapshot.ID)
}

func (m *LocalManager) oldestTerminalLocked(excluded *job) *job {
	var oldest *job
	for _, entry := range m.jobs {
		if entry == excluded || !m.evictableLocked(entry) {
			continue
		}
		if oldest == nil || entry.sequence < oldest.sequence {
			oldest = entry
		}
	}
	return oldest
}

func (m *LocalManager) removeThreadForJobLocked(entry *job) {
	if entry.threadID == "" {
		return
	}
	thread := m.threads[entry.threadID]
	if thread == nil {
		return
	}
	thread.unsettled = thread.unsettled || entry.unsettled()
	wasInitial := thread.initialJobID == entry.snapshot.ID
	for i, id := range thread.jobIDs {
		if id == entry.snapshot.ID {
			thread.jobIDs = append(thread.jobIDs[:i], thread.jobIDs[i+1:]...)
			break
		}
	}
	for identity, id := range m.threadJobKeys {
		if id == entry.snapshot.ID {
			delete(m.threadJobKeys, identity)
		}
	}

	if wasInitial || len(thread.jobIDs) == 0 {
		delete(m.threads, entry.threadID)
		for id, ref := range m.replies {
			if ref.ThreadID == entry.threadID {
				delete(m.replies, id)
			}
		}
		// A removed request leaves its Goal, so the Goal's membership and cap count stay accurate.
		delete(m.goalThreads, entry.threadID)
		for identity := range m.threadAgentKeys {
			if identity.threadID == entry.threadID {
				delete(m.threadAgentKeys, identity)
			}
		}
		for identity, threadID := range m.threadIdempotency {
			if threadID == entry.threadID {
				delete(m.threadIdempotency, identity)
			}
		}
		for _, remainingID := range thread.jobIDs {
			if remaining := m.jobs[remainingID]; remaining != nil {
				remaining.threadID = ""
				for identity, jobID := range m.threadJobKeys {
					if identity.threadID == entry.threadID && jobID == remainingID {
						delete(m.threadJobKeys, identity)
					}
				}
			}
		}
	}
}

func (m *LocalManager) removeJobLocked(entry *job) {
	m.registryBytes -= entry.accountedBytes
	delete(m.jobs, entry.snapshot.ID)
	m.retireJobFilesLocked(entry.snapshot.ID)
	delete(m.replies, entry.snapshot.ID)
	m.removeThreadForJobLocked(entry)
	if entry.snapshot.Request.IssueProvenance != nil {
		delete(m.provenance, keyForIssueProvenance(*entry.snapshot.Request.IssueProvenance))
	}
	for identity, id := range m.idempotency {
		if id == entry.snapshot.ID {
			delete(m.idempotency, identity)
		}
	}
}

func (m *LocalManager) makeRoomLocked(needed uint64) bool {
	limit := uint64(m.config.RegistryBytes)
	if m.registryBytes > limit || needed > limit {
		return false
	}
	for len(m.jobs) >= m.config.MaxRecords || needed > limit-m.registryBytes {
		if !m.evictOldestTerminalExceptLocked(nil) {
			return false
		}
	}
	return true
}

// recordEvidenceLocked charges entry for evidence and keeps it. What checks
// printed is an extra, so it is left out when the registry has no room for it.
func (m *LocalManager) recordEvidenceLocked(entry *job, evidence VerificationEvidence) bool {
	previousCharge := verificationEvidenceBytes(entry.snapshot.Verification)
	nextCharge := verificationEvidenceBytes(&evidence)
	if nextCharge > previousCharge && !m.makeByteRoomLocked(nextCharge-previousCharge, entry) {
		evidence.Checks = ChecksWithoutOutput(evidence.Checks)
		nextCharge = verificationEvidenceBytes(&evidence)
		if nextCharge > previousCharge && !m.makeByteRoomLocked(nextCharge-previousCharge, entry) {
			return false
		}
	}
	entry.accountedBytes = entry.accountedBytes - previousCharge + nextCharge
	m.registryBytes = m.registryBytes - previousCharge + nextCharge
	copy := cloneVerificationEvidence(evidence)
	entry.snapshot.Verification = &copy
	return true
}

func (m *LocalManager) makeByteRoomLocked(needed uint64, protected *job) bool {
	limit := uint64(m.config.RegistryBytes)
	if m.registryBytes > limit || needed > limit {
		return false
	}
	available := limit - m.registryBytes
	if needed <= available {
		return true
	}

	deficit := needed - available
	var reclaimable uint64
	for _, entry := range m.jobs {
		if entry == protected || !m.evictableLocked(entry) {
			continue
		}
		if entry.accountedBytes >= deficit-reclaimable {
			reclaimable = deficit
			break
		}
		reclaimable += entry.accountedBytes
	}
	if reclaimable < deficit {
		return false
	}

	for needed > limit-m.registryBytes {
		if !m.evictOldestTerminalExceptLocked(protected) {
			return false
		}
	}
	return true
}

func (m *LocalManager) removeOldestEventLocked(entry *job) {
	m.registryBytes -= eventBytes(entry.events[0])
	entry.accountedBytes -= eventBytes(entry.events[0])
	copy(entry.events, entry.events[1:])
	entry.events[len(entry.events)-1] = Event{}
	entry.events = entry.events[:len(entry.events)-1]
	entry.truncated = true
}

func recordBytes(request Request, key, principalID string) uint64 {
	size := uint64(recordOverheadBytes) + uint64(len(request.ReviewedTask)+len(request.ReviewedTitle)+len(request.PriorInstructions)) + uint64(len(request.Task)) + uint64(len(request.Repository)) + uint64(len(key)) + uint64(len(principalID))
	if request.IssueProvenance != nil {
		provenance := request.IssueProvenance
		size += uint64(len(provenance.Tracker) + len(provenance.SourceRepository) + len(provenance.Version) + len(provenance.URL) + len(provenance.Title) + 32)
	}
	return size
}

func eventBytes(event Event) uint64 {
	return uint64(eventOverheadBytes) + uint64(len(event.Type)) + uint64(len(event.Message))
}

func (m *LocalManager) evictOldestTerminalExceptLocked(protected *job) bool {
	var oldestID string
	var oldest *job
	for id, entry := range m.jobs {
		if !m.evictableLocked(entry) || entry == protected {
			continue
		}
		if oldest == nil || entry.sequence < oldest.sequence {
			oldestID, oldest = id, entry
		}
	}
	if oldest == nil {
		return false
	}
	m.registryBytes -= oldest.accountedBytes
	delete(m.jobs, oldestID)
	m.retireJobFilesLocked(oldestID)
	m.removeThreadForJobLocked(oldest)
	if oldest.snapshot.Request.IssueProvenance != nil {
		delete(m.provenance, keyForIssueProvenance(*oldest.snapshot.Request.IssueProvenance))
	}
	for identity, id := range m.idempotency {
		if id == oldestID {
			delete(m.idempotency, identity)
		}
	}
	return true
}

func normalizePrincipalID(principalID string) (string, error) {
	principalID = strings.TrimSpace(principalID)
	if !validText(principalID, 1, maxAliasBytes, false) {
		return "", ErrInvalidInput
	}
	return principalID, nil
}

func validatePublicAdmissionKey(key string) error {
	if strings.HasPrefix(strings.TrimSpace(key), "schedule:") {
		return ErrInvalidInput
	}
	return nil
}

func normalizeAdmission(key string, request Request, maxTaskBytes int) (string, Request, error) {
	key = strings.TrimSpace(key)
	request.Repository = strings.TrimSpace(request.Repository)
	criteria, err := normalizeCriteria(request.InitialCriteria)
	if err != nil {
		return "", Request{}, err
	}
	request.InitialCriteria = criteria
	request.reviewedIssue = reviewedIssue{}
	if request.IssueProvenance == nil {
		request.Task = strings.TrimSpace(request.Task)
	}
	if !validText(key, 1, maxKeyBytes, false) ||
		!validText(request.Repository, 1, maxAliasBytes, false) ||
		strings.TrimSpace(request.Task) == "" || !validText(request.Task, 1, maxTaskBytes, true) {
		return "", Request{}, ErrInvalidInput
	}
	if request.Issue != nil {
		if *request.Issue <= 0 {
			return "", Request{}, ErrInvalidInput
		}
		issue := *request.Issue
		request.Issue = &issue
	}
	if request.IssueProvenance != nil {
		provenance := *request.IssueProvenance
		if !validIssueProvenance(provenance) || (request.Issue != nil && *request.Issue != provenance.IssueNumber) {
			return "", Request{}, ErrInvalidInput
		}
		request.IssueProvenance = &provenance
	}
	if !ValidAgentName(request.Agent) {
		return "", Request{}, ErrInvalidInput
	}
	if request.Reply != nil {
		return "", Request{}, ErrInvalidInput
	}
	if request.Combine != nil {
		combine := *request.Combine
		if !combineJobIDPattern.MatchString(combine.Result) || !combineJobIDPattern.MatchString(combine.Original) || !validText(combine.Request, 1, maxTaskBytes, true) || request.Issue != nil || request.IssueProvenance != nil {
			return "", Request{}, ErrInvalidInput
		}
		request.Combine = &combine
	}
	if len(request.Note) > 128 {
		return "", Request{}, ErrInvalidInput
	}
	if request.Sources != nil {
		sources, ok := normalizeSources(request.Sources)
		if !ok {
			return "", Request{}, ErrInvalidInput
		}
		request.Sources = sources
	}
	return key, request, nil
}

func validIssueProvenanceFields(provenance IssueProvenance) bool {
	parts := strings.Split(provenance.SourceRepository, "/")
	if provenance.Tracker != "github" || len(parts) != 2 || !githubIssueOwnerPattern.MatchString(parts[0]) || !githubIssueRepoPattern.MatchString(parts[1]) || parts[1] == "." || parts[1] == ".." || provenance.IssueNumber <= 0 || len(provenance.Version) != 64 || !validText(provenance.Title, 0, maxIssueTitleBytes, false) {
		return false
	}
	for _, digit := range provenance.Version {
		if !(digit >= '0' && digit <= '9') && !(digit >= 'a' && digit <= 'f') {
			return false
		}
	}
	for _, r := range provenance.Title {
		if IsBidiFormattingControl(r) {
			return false
		}
	}
	return true
}

func validIssueProvenanceURL(provenance IssueProvenance) bool {
	path, ok := strings.CutPrefix(provenance.URL, "https://github.com/")
	source, matched := strings.CutSuffix(path, fmt.Sprintf("/issues/%d", provenance.IssueNumber))
	return ok && matched && len(source) == len(provenance.SourceRepository) && strings.EqualFold(source, provenance.SourceRepository)
}

func validIssueProvenance(provenance IssueProvenance) bool {
	return validIssueProvenanceFields(provenance) && validIssueProvenanceURL(provenance)
}

// IsBidiFormattingControl reports whether r only changes the direction of the text around it.
func IsBidiFormattingControl(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f ||
		(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x206f)
}

func validText(value string, min, max int, allowWhitespaceControls bool) bool {
	if len(value) < min || len(value) > max || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) && !(allowWhitespaceControls && (r == '\n' || r == '\r' || r == '\t')) {
			return false
		}
	}
	return true
}

// normalizeSources accepts 1 to projectsfolder.MaxHandOffSources distinct names that pass the source name rule,
// the same rule the Controller and the Worker apply, and returns a copy.
func normalizeSources(sources []string) ([]string, bool) {
	if len(sources) == 0 || len(sources) > projectsfolder.MaxHandOffSources {
		return nil, false
	}
	seen := make(map[string]bool, len(sources))
	for _, source := range sources {
		if !projectsfolder.ValidSourceName(source) || seen[source] {
			return nil, false
		}
		seen[source] = true
	}
	return slices.Clone(sources), true
}

func sameRequest(a, b Request) bool {
	if a.UpdateOf != b.UpdateOf || a.Repository != b.Repository || a.Task != b.Task || a.Agent != b.Agent || !sameIssueProvenance(a.IssueProvenance, b.IssueProvenance) || !sameCombine(a.Combine, b.Combine) || !sameReply(a.Reply, b.Reply) || a.NoPublish != b.NoPublish || a.WebResearch != b.WebResearch || a.Note != b.Note || !slices.Equal(a.Sources, b.Sources) {
		return false
	}
	if a.Issue == nil || b.Issue == nil {
		return a.Issue == nil && b.Issue == nil
	}
	return *a.Issue == *b.Issue
}

func sameCombine(a, b *Combine) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func keyForIssueProvenance(provenance IssueProvenance) issueProvenanceKey {
	return issueProvenanceKey{tracker: provenance.Tracker, sourceRepository: provenance.SourceRepository, issueNumber: provenance.IssueNumber, version: provenance.Version}
}

func sameIssueProvenance(a, b *IssueProvenance) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func cloneWorker(worker *WorkerSummary) *WorkerSummary {
	if worker == nil {
		return nil
	}
	copy := *worker
	return &copy
}

func cloneProgress(progress *ProgressSummary) *ProgressSummary {
	if progress == nil {
		return nil
	}
	copy := *progress
	return &copy
}

func cloneSnapshot(snapshot Snapshot) Snapshot {
	if snapshot.Provider != nil {
		provider := *snapshot.Provider
		provider.Additional = slices.Clone(provider.Additional)
		snapshot.Provider = &provider
	}
	if snapshot.Request.Reply != nil {
		ref := *snapshot.Request.Reply
		snapshot.Request.Reply = &ref
	}
	if snapshot.Status.Terminal() {
		snapshot.CancellationRequested = false
	}
	if snapshot.Request.Issue != nil {
		issue := *snapshot.Request.Issue
		snapshot.Request.Issue = &issue
	}
	if snapshot.Request.IssueProvenance != nil {
		provenance := *snapshot.Request.IssueProvenance
		snapshot.Request.IssueProvenance = &provenance
	}
	if snapshot.Verification != nil {
		copy := cloneVerificationEvidence(*snapshot.Verification)
		snapshot.Verification = &copy
	}
	snapshot.Worker = cloneWorker(snapshot.Worker)
	snapshot.Steps = slices.Clone(snapshot.Steps)
	snapshot.Progress = cloneProgress(snapshot.Progress)
	return snapshot
}

func verificationEvidenceBytes(evidence *VerificationEvidence) uint64 {
	if evidence == nil {
		return 0
	}
	encoded, _ := json.Marshal(evidence)
	return uint64(len(encoded))
}

func cloneVerificationEvidence(evidence VerificationEvidence) VerificationEvidence {
	if evidence.Run != nil {
		run := *evidence.Run
		run.Usage = run.Usage.Clone()
		evidence.Run = &run
	}
	evidence.Checks = slices.Clone(evidence.Checks)
	for index := range evidence.Checks {
		check := &evidence.Checks[index]
		if check.Setup != nil {
			setup := *check.Setup
			check.Setup = &setup
		}
		if check.Confirmed != nil {
			confirmed := slices.Clone(*check.Confirmed)
			check.Confirmed = &confirmed
		}
	}
	evidence.Limitations = slices.Clone(evidence.Limitations)
	evidence.Changes = slices.Clone(evidence.Changes)
	evidence.Notes, evidence.NotesLeftOut = slices.Clone(evidence.Notes), maps.Clone(evidence.NotesLeftOut)
	if evidence.AwaitingAnswer != nil {
		answer := *evidence.AwaitingAnswer
		evidence.AwaitingAnswer = &answer
	}
	evidence.Report = evidence.Report.clone()
	return evidence
}

func newJobID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	encoded := hex.EncodeToString(value[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", encoded[:8], encoded[8:12], encoded[12:16], encoded[16:20], encoded[20:]), nil
}
