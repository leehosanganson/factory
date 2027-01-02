package restapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	// folderReportTTL is how long a Worker's folder report counts as current. The
	// Worker syncs every few seconds, so a missing report means the Worker is gone.
	folderReportTTL = 60 * time.Second
	// folderRecent is two reports of a Worker. One that is silent for longer is asked last, so a Worker that took its place
	// is used at once.
	folderRecent = 10 * time.Second
	// folderSettle is how long a new server waits for the first reports. A browser waits 10 seconds for an answer.
	folderSettle = 6 * time.Second
	// folderActionTimeout fails an action the Worker picked up but never reported on.
	folderActionTimeout = 3 * time.Minute
	// folderActionExpiry fails an action that waited too long for the Worker to claim it,
	// measured on this server's clock, so a stale project action is never run late.
	folderActionExpiry  = 2 * time.Minute
	folderActionExpired = "Factory couldn't finish this in time. Check the project and try again."
	maxFolderActions    = 20
	maxFolderSyncBytes  = 64 << 10
	maxFolderMessage    = 512
	folderSyncPath      = "/v1/worker/folder/sync"
	folderRequestBytes  = 4096
	folderUnavailable   = "Your projects folder needs Factory's Docker Compose setup, with the folder shared with Factory's helper."
)

var (
	folderActionIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	folderShortIDPattern  = regexp.MustCompile(`^[0-9a-f]{8}$`)
	folderStates          = []string{string(projectsfolder.StateReady), string(projectsfolder.StateNeedsSetup), string(projectsfolder.StateTooLarge), string(projectsfolder.StateRename), string(projectsfolder.StateUnsupported), string(projectsfolder.StateSecretsTracked), string(projectsfolder.StateUnsafeGitConfig)}
)

// FolderProject is one first-level folder of the projects folder, as the Worker reported it.
type FolderProject struct {
	Name      string    `json:"name"`
	Versioned bool      `json:"versioned"`
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	Kind      string    `json:"kind,omitempty"`
	Title     string    `json:"title,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

// folderAction is a file operation the Worker runs against the projects folder.
type folderAction struct {
	approval *folderApproval
	// worker made the change, as the stored job says. It is empty when that is not known.
	worker string
	// taker is the Worker that got the action. Only it can say how the action ended.
	taker           string
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Alias           string `json:"alias"`
	ShortID         string `json:"-"`
	ConfirmedBranch string `json:"-"`
	// Mismatch is set when the Worker refused because another branch is open.
	Mismatch  *FolderOtherBranch `json:"-"`
	Status    string             `json:"status"`
	Message   string             `json:"message"`
	UpdatedAt time.Time          `json:"updated_at"`
	CreatedAt time.Time          `json:"-"`
}

// folderRegistry holds the latest folder report and pending actions in memory.
// Nothing here is persisted: the folder itself is the source of truth, and the
// Worker rescans it on every sync.
type folderRegistry struct {
	transfer   *moveWatch
	reports    sync.RWMutex
	mu         sync.Mutex
	now        func() time.Time
	reportedAt time.Time
	// projects joins the reports of the Workers that are there now, so a Worker without a folder never hides another's.
	projects []FolderProject
	// made are the notebooks made since the Worker last looked at its folder. They stay in projects until a report names them.
	made      []madeFolder
	truncated bool
	refresh   bool
	// refreshed holds the Workers that already heard of this refresh. It ends when each Worker that is there now has.
	refreshed map[string]bool
	actions   []*folderAction
	// results is keyed by the job's short ID, the first eight characters of its ID.
	results     map[string]*FolderResult
	resultOrder []string
	// display is the folder as the launcher shows it, such as ~/.factory/projects. Empty when unset.
	display string
	// notebookSources is set when the Worker that sent the latest report can give a hand-off its sources.
	notebookSources bool
	// Keep each Worker's offer until its next report or expiry, even if another Worker syncs.
	workers map[string]workerFolderReport
	// lastKnown is the last report of each Worker since this server started, by Worker ID, so a Worker that is offline
	// now is still counted.
	lastKnown map[string]folderReport
	// seen holds the names of projects that were there since this server started.
	seen map[string]bool
	// both is when two Workers were last seen with the same folder.
	both map[string]time.Time
	// settling is when a new server stops waiting for the first reports of its Workers. It is zero in a test that has them.
	settling time.Time
	// configured is set when the launcher names a projects folder, so a Worker with one is expected.
	configured bool
}

type madeFolder struct {
	project FolderProject
	at      time.Time
	// worker made the notebook. It is empty when that is not known.
	worker string
}

type folderReport struct {
	projects  []FolderProject
	truncated bool
}

type workerFolderReport struct {
	// Only the move check needs names hidden by ownFoldersOnly. Never use them to assign work.
	reported  []string
	bootID    string
	at        time.Time
	ready     restjobs.FolderEligibility
	projects  []FolderProject
	truncated bool
}

func (f *folderRegistry) workerFolders(workerID, bootID string) restjobs.FolderEligibility {
	f.mu.Lock()
	defer f.mu.Unlock()
	report, ok := f.workers[workerID]
	if !ok || report.bootID != bootID || f.now().Sub(report.at) > folderReportTTL {
		return restjobs.FolderEligibility{}
	}
	return restjobs.FolderEligibility{Names: slices.Clone(report.ready.Names), Notebooks: slices.Clone(report.ready.Notebooks), ResearchNotebooks: slices.Clone(report.ready.ResearchNotebooks)}
}

func (f *folderRegistry) offersWebResearch(name string) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	for _, report := range f.workers {
		if now.Sub(report.at) <= folderReportTTL && slices.Contains(report.ready.ResearchNotebooks, name) {
			return true
		}
	}
	return false
}

// isNotebook reports whether any Worker has told about the project as a notebook, also one that is offline now.
func (f *folderRegistry) isNotebook(name string) bool {
	if f == nil {
		return false
	}
	projects, _ := f.known(nil)
	return slices.ContainsFunc(projects, func(p FolderProject) bool { return p.Name == name && p.Kind == projectsfolder.NotebookKind })
}

var bareFolderName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// validProjectsDisplay accepts only the shortened forms the launcher writes: ~ or
// ~/ under the home folder, or a bare folder name. Anything else is dropped so a
// full host path never reaches the page.
func validProjectsDisplay(value string) string {
	if len(value) > 200 || strings.ContainsAny(value, "\\\n\r\x00") || strings.Contains(value, "..") {
		return ""
	}
	if value == "~" || strings.HasPrefix(value, "~/") || bareFolderName.MatchString(value) {
		return value
	}
	return ""
}

// FolderResult says where a finished job's result is kept in the projects folder,
// and whether Factory has applied or undone it since. It is kept in memory: after a
// Controller restart the branch still exists, but this record is not shown.
type FolderResult struct {
	CanApprove    bool   `json:"can_approve,omitempty"`
	Applying      bool   `json:"applying,omitempty"`
	ApprovalError string `json:"approval_error,omitempty"`
	Project       string `json:"project"`
	Branch        string `json:"branch"`
	Applied       bool   `json:"applied"`
	Undone        bool   `json:"undone"`
	// OtherBranch is set when the last approval was refused because another branch is open than the one the work started from.
	OtherBranch *FolderOtherBranch `json:"other_branch,omitempty"`
	// worker made the change. It is empty when that is not known.
	worker string
}

// FolderOtherBranch names the branch that is open and the one the change started from.
type FolderOtherBranch struct {
	Open     string `json:"open"`
	Expected string `json:"expected"`
}

const maxFolderResults = 200

func newFolderRegistry(now func() time.Time) *folderRegistry {
	display := validProjectsDisplay(os.Getenv("FACTORY_PROJECTS_DISPLAY"))
	configured := display != ""
	if !configured {
		// Without a launcher-shortened path, show only the folder's name in the container.
		display = "projects"
	}
	return &folderRegistry{now: now, workers: map[string]workerFolderReport{}, lastKnown: map[string]folderReport{}, results: map[string]*FolderResult{}, seen: map[string]bool{}, display: display, configured: configured}
}

// known lists every folder and notebook a Worker has told about, also one that is offline now. complete is false when
// some may be missing: a Worker of holders has not reported yet, or left some out.
func (f *folderRegistry) known(holders []string) (projects []FolderProject, complete bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.knownLocked(holders)
}

func (f *folderRegistry) knownLocked(holders []string) (projects []FolderProject, complete bool) {
	complete = len(f.lastKnown) > 0 || !f.configured
	for _, worker := range holders {
		_, reported := f.lastKnown[worker]
		complete = complete && reported
	}
	seen := map[string]bool{}
	add := func(reported []FolderProject) {
		for _, project := range reported {
			if projectsfolder.ValidName(project.Name) && !seen[project.Name] {
				seen[project.Name] = true
				projects = append(projects, project)
			}
		}
	}
	add(f.projects)
	for _, last := range f.lastKnown {
		complete = complete && !last.truncated
		add(last.projects)
	}
	return projects, complete
}

// met keeps that a project was there. It can also be a connected one, which no folder report names.
func (f *folderRegistry) met(name string) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen[name] = true
}

// find says whether a project is ready, and whether that is certain. It reads everything under one lock, so a report
// that arrives meanwhile counts for all of it or for nothing.
func (f *folderRegistry) find(holders []string, name string) (ready, certain bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	projects, complete := f.knownLocked(holders)
	for _, project := range projects {
		if project.Name == name {
			return project.State == "ready", true
		}
	}
	return false, complete && f.seen[name]
}

// takesSources reports whether the Worker behind the latest folder report can give a hand-off its sources.
func (f *folderRegistry) takesSources() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.notebookSources
}

// recordResultLocked keeps the newest results and drops the oldest past the cap.
func (f *folderRegistry) recordResultLocked(short string, result FolderResult) {
	if _, ok := f.results[short]; !ok {
		f.resultOrder = append(f.resultOrder, short)
		if len(f.resultOrder) > maxFolderResults {
			delete(f.results, f.resultOrder[0])
			f.resultOrder = f.resultOrder[1:]
		}
	}
	f.results[short] = &result
}

// resultFor returns a copy of the folder result a job published, if the Controller has it.
func (f *folderRegistry) resultFor(jobID string) (FolderResult, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(jobID) < 8 {
		return FolderResult{}, false
	}
	result, ok := f.results[jobID[:8]]
	if !ok {
		return FolderResult{}, false
	}
	return *result, true
}

// hasProject reports whether the last Worker report listed a project with this name.
func (f *folderRegistry) hasProject(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.projects, func(project FolderProject) bool { return project.Name == name })
}

// storedFolderResult rebuilds a folder job's result from the stored job, so it is
// still offered after a Controller restart. A succeeded job with recorded changes on
// a folder project was published: the Worker publishes before it reports success,
// and a failed publish fails the job. The applied and undone flags are not stored.
func (f *folderRegistry) storedFolderResult(job restjobs.Snapshot) (FolderResult, bool) {
	if job.Status != restjobs.StatusSucceeded || job.Verification == nil || len(job.Verification.Changes) == 0 {
		return FolderResult{}, false
	}
	if len(job.ID) < 8 || !f.hasProject(job.Request.Repository) {
		return FolderResult{}, false
	}
	return FolderResult{Project: job.Request.Repository, Branch: "factory/" + job.ID[:8]}, true
}

// freshLocked reports whether a Worker with the projects folder has synced recently.
func (f *folderRegistry) freshLocked() bool {
	return !f.reportedAt.IsZero() && f.now().Sub(f.reportedAt) <= folderReportTTL
}

func (f *folderRegistry) fresh() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.freshLocked()
}

func (f *folderRegistry) readyProject(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.freshLocked() {
		return false
	}
	for _, project := range f.projects {
		if project.Name == name && project.State == string(projectsfolder.StateReady) {
			return true
		}
	}
	return false
}

// readyNames returns the names of ready projects from a fresh report.
func (f *folderRegistry) readyNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.freshLocked() {
		return nil
	}
	var names []string
	for _, project := range f.projects {
		if project.State == string(projectsfolder.StateReady) {
			names = append(names, project.Name)
		}
	}
	return names
}

// reportedNames returns the names of ready projects from the last report, also when that report is old.
func (f *folderRegistry) reportedNames() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for _, project := range f.projects {
		if project.State == string(projectsfolder.StateReady) {
			names = append(names, project.Name)
		}
	}
	return names
}

// folderSyncRequest is what the Worker sends on each sync.
type folderSyncRequest struct {
	BranchChecks bool              `json:"branch_checks,omitempty"`
	WorkerID     string            `json:"worker_id"`
	BootID       string            `json:"boot_id"`
	Projects     []FolderProject   `json:"projects"`
	Truncated    bool              `json:"truncated"`
	Results      []folderResultDTO `json:"results"`
	// Published lists job results the Worker stored in a project since its last sync.
	Published []folderPublishedDTO `json:"published,omitempty"`
	// NotebookSources is set by a Worker that copies a hand-off's sources for the agent.
	NotebookSources bool `json:"notebook_sources,omitempty"`
	WebResearch     bool `json:"web_research,omitempty"`
	// ownFoldersOnly leaves out the folders that another computer has now.
	ownFoldersOnly bool
}

// folderPublishedDTO names a job whose result is now a branch in a project.
// The branch name is derived by the Controller from the job ID.
type folderPublishedDTO struct {
	JobID   string `json:"job_id"`
	Project string `json:"project"`
}

type folderResultDTO struct {
	Mismatch *FolderOtherBranch `json:"other_branch,omitempty"`
	ID       string             `json:"id"`
	OK       bool               `json:"ok"`
	Message  string             `json:"message"`
}

// folderSyncResponse tells the Worker to rescan and which actions to run.
type folderSyncResponse struct {
	Refresh bool                  `json:"refresh"`
	Actions []folderActionDeliver `json:"actions"`
}

type folderActionDeliver struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	ShortID         string `json:"short_id,omitempty"`
	ConfirmedBranch string `json:"confirmed_branch,omitempty"`
	// QueuedMS is how long the action waited, measured on this server's clock.
	QueuedMS int64 `json:"queued_ms"`
}

// sync records a Worker's report and results, and returns its next work.
func (f *folderRegistry) sync(req folderSyncRequest) folderSyncResponse {
	f.reports.RLock()
	defer f.reports.RUnlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.now()
	f.reportedAt = now
	f.notebookSources = req.NotebookSources
	for id, report := range f.workers {
		if now.Sub(report.at) > folderReportTTL {
			delete(f.workers, id)
		}
	}
	// Under the same lock as the record below, so of two computers that tell of a new folder at once, one has it.
	var reported []string
	for _, p := range req.Projects {
		reported = append(reported, p.Name)
	}
	if req.ownFoldersOnly {
		req.Projects = slices.DeleteFunc(req.Projects, func(project FolderProject) bool {
			holder, _ := f.holderLocked(project.Name)
			return holder != "" && holder != req.WorkerID
		})
	}
	report := workerFolderReport{reported: reported, at: now, bootID: req.BootID, projects: req.Projects, truncated: req.Truncated}
	for _, project := range req.Projects {
		f.seen[project.Name] = true
		if project.State != string(projectsfolder.StateReady) {
			continue
		}
		report.ready.Names = append(report.ready.Names, project.Name)
		if project.Kind == projectsfolder.NotebookKind {
			report.ready.Notebooks = append(report.ready.Notebooks, project.Name)
			if req.WebResearch {
				report.ready.ResearchNotebooks = append(report.ready.ResearchNotebooks, project.Name)
			}
		}
	}
	f.workers[req.WorkerID] = report
	maps.DeleteFunc(f.both, func(_ string, at time.Time) bool { return now.Sub(at) >= moveDuplicatePause })
	for id, other := range f.workers {
		for _, name := range reported {
			if id != req.WorkerID && slices.Contains(other.reported, name) {
				if f.both == nil {
					f.both = map[string]time.Time{}
				}
				f.both[name] = now
			}
		}
	}
	if watch := f.transfer; watch != nil && watch.reason == "" {
		watch.reason = f.checkHolderLocked(watch.name, watch.owner)
	}
	f.joinReportsLocked(req.Projects, now)
	f.lastKnown[req.WorkerID] = folderReport{projects: req.Projects, truncated: req.Truncated}
	for _, published := range req.Published {
		short := published.JobID[:8]
		f.recordResultLocked(short, FolderResult{Project: published.Project, Branch: "factory/" + short, worker: req.WorkerID})
	}
	for _, result := range req.Results {
		for _, action := range f.actions {
			if action.ID == result.ID && action.Status == "running" && action.taker == req.WorkerID {
				action.Status = "failed"
				if result.OK {
					action.Status = "done"
					f.recordActionLocked(action)
				}
				action.Message = clipMessage(result.Message)
				if a := action.approval; a != nil {
					if result.OK {
						action.Status = "finishing"
						f.mu.Unlock()
						_, err := a.store.CompleteLatestThreadAs(a.threadID, a.approver.caller.ID, a.approver.operator(), a.latestID)
						f.mu.Lock()
						action.Status = "done"
						if err != nil {
							action.Status = "failed"
							action.Message = "The change was applied, but the request could not close. Ask an admin to check the latest run."
							if errors.Is(err, restjobs.ErrTasksOpen) {
								action.Message = "The change was applied, but a task was still open. Finish, skip or remove it, then complete the ticket."
							}
						}
					} else if m := result.Mismatch; req.BranchChecks && m != nil && m.Open != "" {
						action.Mismatch = m
					} else {
						if action.Message == "" {
							action.Message = "Factory could not apply this change"
						}
						action.Message = strings.TrimRight(action.Message, ". ") + ". Check the project or send the work back."
					}
				}
				action.UpdatedAt = now
			}
		}
	}
	f.expireLocked(now)
	response := folderSyncResponse{Refresh: f.takeRefreshLocked(req.WorkerID), Actions: []folderActionDeliver{}}
	for _, action := range f.actions {
		if action.Status == "queued" {
			if holder := f.actionHolderLocked(action); holder != "" && holder != req.WorkerID {
				continue
			}
			if !req.BranchChecks && (action.Kind == "apply" || action.Kind == "undo") {
				action.Status = "failed"
				action.Message = "Factory's helper for this project is an older version. Update Factory on that computer first."
				continue
			}
			if a := action.approval; a != nil {
				action.Status = "checking"
				f.mu.Unlock()
				refusal := a.refusal()
				f.mu.Lock()
				if refusal == "" && !slices.ContainsFunc(req.Projects, func(p FolderProject) bool {
					return p.Name == action.Alias && p.State == string(projectsfolder.StateReady) && p.Kind != projectsfolder.NotebookKind
				}) {
					refusal = "The request or project changed. Check the latest work before approving."
				}
				if refusal != "" {
					action.Status = "failed"
					action.Message = refusal
					continue
				}
			}
			action.Status, action.taker = "running", req.WorkerID
			action.UpdatedAt = now
			response.Actions = append(response.Actions, folderActionDeliver{ID: action.ID, Kind: action.Kind, Name: action.Alias, ShortID: action.ShortID, ConfirmedBranch: action.ConfirmedBranch, QueuedMS: now.Sub(action.CreatedAt).Milliseconds()})
		}
	}
	return response
}

// recordActionLocked updates a job's folder result after its apply or undo succeeded.
func (f *folderRegistry) recordActionLocked(action *folderAction) {
	if action.ShortID == "" {
		return
	}
	result, ok := f.results[action.ShortID]
	if !ok {
		f.recordResultLocked(action.ShortID, FolderResult{Project: action.Alias, Branch: "factory/" + action.ShortID})
		result = f.results[action.ShortID]
	}
	switch action.Kind {
	case "apply":
		result.Applied, result.Undone = true, false
	case "undo":
		result.Applied, result.Undone = false, true
	}
}

func clipMessage(message string) string {
	if len(message) > maxFolderMessage {
		return message[:maxFolderMessage]
	}
	return message
}

// queue adds an action unless another one is still waiting for the Worker.
func (f *folderRegistry) queue(kind, name, shortID string) (*folderAction, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queueLocked(kind, name, shortID)
}

func (f *folderRegistry) queueLocked(kind, name, shortID string) (*folderAction, bool) {
	now := f.now()
	f.expireLocked(now)
	for _, action := range f.actions {
		if action.Status != "done" && action.Status != "failed" {
			return nil, false
		}
	}
	id, err := randomHex()
	if err != nil {
		return nil, false
	}
	action := &folderAction{ID: id, Kind: kind, Alias: name, ShortID: shortID, Status: "queued", UpdatedAt: now, CreatedAt: now}
	f.actions = append(f.actions, action)
	if len(f.actions) > maxFolderActions {
		f.actions = f.actions[len(f.actions)-maxFolderActions:]
	}
	return action, true
}

// joinReportsLocked makes one list of what each Worker that is there now reported. reported is the newest report. Of two
// folders with the same name, the list has the one of the Worker that holderLocked names.
func (f *folderRegistry) joinReportsLocked(reported []FolderProject, now time.Time) {
	made := f.withMadeLocked(reported, now)[len(reported):]
	f.projects, f.truncated = nil, false
	for _, id := range slices.Sorted(maps.Keys(f.workers)) {
		report := f.workers[id]
		f.truncated = f.truncated || report.truncated
		for _, project := range report.projects {
			// A folder without a usable name cannot be told from another Worker's, so it stays in the list for a person to see.
			if holder, _ := f.holderLocked(project.Name); holder == id || !projectsfolder.ValidName(project.Name) {
				f.projects = append(f.projects, project)
			}
		}
	}
	for _, project := range made {
		if !slices.ContainsFunc(f.projects, func(p FolderProject) bool { return p.Name == project.Name }) {
			f.projects = append(f.projects, project)
		}
	}
}

// holderLocked names the Worker that has a folder. When two have one with the same name it is always the same one: one that
// reported just now first, then a ready folder, then by Worker ID. away is set when only Workers that are offline now have
// told about the folder.
func (f *folderRegistry) holderLocked(name string) (worker string, away bool) {
	named := func(p FolderProject) bool { return p.Name == name }
	worker = f.bestWorkerLocked(func(report workerFolderReport) (has, ready bool) {
		i := slices.IndexFunc(report.projects, named)
		return i >= 0, i >= 0 && report.projects[i].State == string(projectsfolder.StateReady)
	})
	if worker != "" {
		return worker, false
	}
	for _, made := range f.made {
		if made.project.Name == name && f.now().Sub(made.at) <= folderReportTTL {
			return made.worker, false
		}
	}
	for _, last := range f.lastKnown {
		if slices.ContainsFunc(last.projects, named) {
			return "", true
		}
	}
	return "", false
}

// bestWorkerLocked picks one of the Workers that are there now and have what is asked for. It is empty when none has.
func (f *folderRegistry) bestWorkerLocked(look func(workerFolderReport) (has, ready bool)) (worker string) {
	now, best := f.now(), 0
	for _, id := range slices.Sorted(maps.Keys(f.workers)) {
		report := f.workers[id]
		has, ready := look(report)
		if age := now.Sub(report.at); has && age <= folderReportTTL {
			rank := 1
			if ready {
				rank++
			}
			if age <= folderRecent {
				rank += 2
			}
			if rank > best {
				worker, best = id, rank
			}
		}
	}
	return worker
}

// actionHolderLocked names the Worker that must do an action. A change is on the Worker that made it, also when another one
// has a project with the same name.
func (f *folderRegistry) actionHolderLocked(action *folderAction) string {
	maker := action.worker
	if result := f.results[action.ShortID]; result != nil && result.worker != "" {
		maker = result.worker
	}
	if _, here := f.workers[maker]; here {
		return maker
	}
	holder, _ := f.holderLocked(action.Alias)
	return holder
}

// Without a name, pick a Worker with notebooks for creation and single-Worker searches.
func (f *folderRegistry) holder(name string) (worker string, away bool) {
	if f == nil {
		return "", false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "" {
		return f.holderLocked(name)
	}
	worker = f.bestWorkerLocked(func(report workerFolderReport) (has, ready bool) {
		return len(report.ready.Notebooks) > 0, true
	})
	for _, made := range f.made {
		if worker == "" && f.now().Sub(made.at) <= folderReportTTL {
			worker = made.worker
		}
	}
	return worker, false
}

// mayTake says whether a Worker may take a call for a notebook, or for any notebook when name is empty. When nobody is known
// to have it, a new server first waits for the reports, so a Worker without it does not answer that it is gone.
func (f *folderRegistry) mayTake(worker, name string) bool {
	holder, away := f.holder(name)
	if holder != "" || away {
		return holder == worker
	}
	return f == nil || !f.now().Before(f.settling)
}

// takeRefreshLocked says whether a Worker must look at its folder again. Each Worker that is there now is told once.
func (f *folderRegistry) takeRefreshLocked(worker string) bool {
	if !f.refresh || f.refreshed[worker] {
		return false
	}
	if f.refreshed == nil {
		f.refreshed = map[string]bool{}
	}
	f.refreshed[worker] = true
	for id := range f.workers {
		if !f.refreshed[id] {
			return true
		}
	}
	f.refresh, f.refreshed = false, nil
	return true
}

// askRefreshLocked asks every Worker to look at its folder again, also one that heard of an earlier refresh.
func (f *folderRegistry) askRefreshLocked() {
	f.refresh, f.refreshed = true, nil
}

// withMadeLocked adds the notebooks a report misses because the Worker looked at its folder before they were made. One that no
// report names in folderReportTTL is gone.
func (f *folderRegistry) withMadeLocked(reported []FolderProject, now time.Time) []FolderProject {
	f.made = slices.DeleteFunc(f.made, func(made madeFolder) bool {
		return now.Sub(made.at) > folderReportTTL || slices.ContainsFunc(reported, func(project FolderProject) bool { return project.Name == made.project.Name })
	})
	all := slices.Clone(reported)
	for _, made := range f.made {
		all = append(all, made.project)
	}
	return all
}

func (f *folderRegistry) requestRefresh() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.askRefreshLocked()
}

// action returns a copy of an action, failing it when its Worker went silent.
func (f *folderRegistry) action(id string) (folderAction, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expireLocked(f.now())
	for _, action := range f.actions {
		if action.ID == id {
			return *action, true
		}
	}
	return folderAction{}, false
}

// expireLocked fails actions on the server's clock, without waiting for anyone to poll.
// A queued action the Worker has not claimed within folderActionExpiry is expired, and
// a running action the Worker never reported on within folderActionTimeout is failed.
func (f *folderRegistry) expireLocked(now time.Time) {
	for _, action := range f.actions {
		switch action.Status {
		case "queued":
			if now.Sub(action.CreatedAt) > folderActionExpiry {
				action.Status = "failed"
				action.Message = folderActionExpired
				action.UpdatedAt = now
			}
		case "running":
			if now.Sub(action.UpdatedAt) > folderActionTimeout {
				action.Status = "failed"
				action.Message = "Factory's helper did not finish this in time. Check that it is running, then try again."
				if action.approval != nil {
					action.Message = "Factory's helper did not answer in time, and may have changed the project. Check the project before you approve again."
				}
				action.UpdatedAt = now
			}
		}
	}
}

func randomHex() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

func (h *Handler) folderOffered() bool { return h.folders != nil }

// claimableFolderNames excludes notes that no longer use a Worker folder.
func (h *Handler) claimableFolderNames(ctx context.Context) ([]string, error) {
	inDatabase, err := h.blockedFolders(ctx)
	if err != nil {
		return nil, err
	}
	taken := h.folderTaken()
	var names []string
	for _, name := range h.folders.readyNames() {
		if !taken(name) && !inDatabase(name) {
			names = append(names, name)
		}
	}
	return names, nil
}

// folderTaken lists the aliases a folder project must not use, from the
// configured repositories and connected GitHub and link projects.
func (h *Handler) folderTaken() func(string) bool {
	taken := h.takenProjectAliases()
	return func(alias string) bool {
		_, ok := taken[alias]
		return ok
	}
}

// folderAliases are the projects of the projects folder that a request can name, as last reported, and the notebooks of
// the database.
func (h *Handler) folderAliases(ctx context.Context) []string {
	if h.folders == nil {
		return nil
	}
	names := h.folders.reportedNames()
	kept, _ := h.databaseNotebooks(ctx) // Without an answer a notebook here only waits, like one of a new Worker.
	for _, notebook := range kept {
		if !slices.Contains(names, notebook.Name) {
			names = append(names, notebook.Name)
		}
	}
	return slices.DeleteFunc(names, h.folderTaken())
}

// remoteFolderSync is the Worker's sync endpoint. It accepts the Worker's report
// and results, and returns the refresh flag and any actions to run.
func (h *Handler) remoteFolderSync(w http.ResponseWriter, r *http.Request) {
	var request folderSyncRequest
	if !decodeRemoteWorkerJSON(w, r, &request, maxFolderSyncBytes) {
		return
	}
	if !remoteWorkerIDPattern.MatchString(request.WorkerID) || !remoteWorkerIDPattern.MatchString(request.BootID) || len(request.Projects) > projectsfolder.DefaultLimits.MaxProjects || len(request.Results) > maxFolderActions {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	for _, project := range request.Projects {
		if project.Kind != "" && project.Kind != projectsfolder.NotebookKind || !validReportedNotebookTitle(project.Title) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		if !projectsfolder.ValidName(project.Name) && project.State != string(projectsfolder.StateRename) || !slices.Contains(folderStates, project.State) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	for _, published := range request.Published {
		if !remoteJobIDPattern.MatchString(published.JobID) || !projectsfolder.ValidName(published.Project) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	if len(request.Published) > maxFolderActions {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	for _, result := range request.Results {
		if !folderActionIDPattern.MatchString(result.ID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	if h.folders == nil {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if !h.limitFolderReport(w, r, &request) {
		return
	}
	answer := h.folders.sync(request)
	h.moveFolders()
	writeJSON(w, http.StatusOK, answer)
}

// folderView is what the Settings card shows.
type folderView struct {
	// Path is the folder as the launcher shows it, or only the folder's name
	// ("projects") when no launcher set a shortened path.
	Path           string              `json:"path"`
	Available      bool                `json:"available"`
	Projects       []folderProjectView `json:"projects"`
	Truncated      bool                `json:"truncated"`
	RefreshPending bool                `json:"refresh_pending"`
	Message        string              `json:"message,omitempty"`
}

type folderProjectView struct {
	Name      string `json:"name"`
	Versioned bool   `json:"versioned"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
	Kind      string `json:"kind,omitempty"`
	Title     string `json:"title,omitempty"`
}

// leftBehind tells whether a folder is what stayed on the Worker after its notebook moved to the database. Another project
// that only has the same name is not. A folder that Factory cannot use does not say what it is.
func (f *folderRegistry) leftBehind(project FolderProject, home restjobs.NotebookHome) bool {
	if !home.Moved || project.State == string(projectsfolder.StateReady) && project.Kind != projectsfolder.NotebookKind {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, report := range f.workers {
		if home.Worker != "" && id != home.Worker && slices.Contains(report.reported, project.Name) {
			return false
		}
	}
	return true
}

// folderStatus builds the view. The folder of a notebook that moved to the database is left out. A name another project or a
// notebook of the database already uses is shown as needing a rename, whatever the Worker reported. Factory does not touch
// such a folder.
func (h *Handler) folderStatus() folderView {
	view := folderView{Projects: []folderProjectView{}}
	if h.folders != nil {
		view.Path = h.folders.display
	}
	if !h.folderOffered() {
		view.Message = folderUnavailable
		return view
	}
	f := h.folders
	f.mu.Lock()
	fresh := f.freshLocked()
	projects := append([]FolderProject(nil), f.projects...)
	view.Truncated = f.truncated
	view.RefreshPending = f.refresh
	f.mu.Unlock()
	if !fresh {
		view.Message = folderUnavailable
		return view
	}
	view.Available = true
	taken := h.folderTaken()
	homes, _ := notebookHomes(context.Background(), h.notes)
	kept := map[string]restjobs.NotebookHome{}
	for _, home := range homes {
		if !home.Copying {
			kept[home.Notebook] = home
		}
	}
	for _, project := range projects {
		state, reason := project.State, project.Reason
		home, inDatabase := kept[project.Name]
		if inDatabase && f.leftBehind(project, home) {
			continue
		}
		if inDatabase || state == string(projectsfolder.StateReady) && taken(project.Name) {
			state, reason = string(projectsfolder.StateRename), moveTaken
		}
		view.Projects = append(view.Projects, folderProjectView{Name: project.Name, Versioned: project.Versioned, State: state, Reason: reason, Kind: project.Kind, Title: project.Title})
	}
	return view
}

// notebookQueryAllowed reports whether the request's query is one its notebook route takes.
func notebookQueryAllowed(r *http.Request) bool {
	query, err := url.ParseQuery(r.URL.RawQuery)
	return err == nil && r.URL.RawQuery != "" && NotebookRouteQueryAllowed(r.URL.Path, r.Method, query)
}

func (h *Handler) serveFolder(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	if (r.URL.RawQuery != "" || r.URL.ForceQuery) && !notebookQueryAllowed(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	path := r.URL.Path
	switch {
	case isNotebookPath(path):
		h.serveNotebook(w, r, caller)
	case path == "/v1/folder/projects" && r.Method == http.MethodGet:
		writeJSON(w, http.StatusOK, h.folderStatus())
	case path == "/v1/folder/projects/refresh" && r.Method == http.MethodPost:
		if !h.folderOffered() {
			writeError(w, http.StatusServiceUnavailable, "folder_unavailable", folderUnavailable)
			return
		}
		h.folders.requestRefresh()
		writeJSON(w, http.StatusAccepted, h.folderStatus())
	case path == "/v1/folder/projects/new" && r.Method == http.MethodPost:
		var input struct {
			Name string `json:"name"`
		}
		if !decodeRemoteWorkerJSON(w, r, &input, folderRequestBytes) {
			return
		}
		if !projectsfolder.ValidName(input.Name) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Use lowercase letters, numbers and dashes for the project name.")
			return
		}
		h.queueFolderAction(w, r, "new", input.Name, "")
	case strings.HasPrefix(path, "/v1/folder/projects/") && r.Method == http.MethodPost:
		h.serveFolderProjectAction(w, r, strings.TrimPrefix(path, "/v1/folder/projects/"))
	case strings.HasPrefix(path, "/v1/folder/actions/") && r.Method == http.MethodGet:
		id := strings.TrimPrefix(path, "/v1/folder/actions/")
		if !folderActionIDPattern.MatchString(id) || !h.folderOffered() {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		action, ok := h.folders.action(id)
		if !ok {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		writeJSON(w, http.StatusOK, action)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	}
}

// serveFolderProjectAction handles /v1/folder/projects/{name}/{setup|apply|undo}.
func (h *Handler) serveFolderProjectAction(w http.ResponseWriter, r *http.Request, rest string) {
	name, verb, found := strings.Cut(rest, "/")
	if !found || strings.Contains(verb, "/") {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	switch verb {
	case "setup":
		h.queueFolderAction(w, r, "setup", name, "")
	case "apply", "undo":
		var input struct {
			JobID string `json:"job_id"`
		}
		if !decodeRemoteWorkerJSON(w, r, &input, folderRequestBytes) {
			return
		}
		if !remoteJobIDPattern.MatchString(input.JobID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		shortID := input.JobID[:8]
		if !folderShortIDPattern.MatchString(shortID) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		h.queueFolderAction(w, r, verb, name, shortID)
	default:
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	}
}

// queueFolderAction checks that the Worker can act and that the project is in a
// state that allows the action, then queues it for the Worker.
func (h *Handler) queueFolderAction(w http.ResponseWriter, r *http.Request, kind, name, shortID string) {
	if !h.folderOffered() {
		writeError(w, http.StatusServiceUnavailable, "folder_unavailable", folderUnavailable)
		return
	}
	if !projectsfolder.ValidName(name) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	// Neither may put a repository where a notebook of the database has its name.
	if kind == "new" || kind == "setup" {
		h.projectAddMu.Lock()
		defer h.projectAddMu.Unlock()
		if homes, err := notebookHomes(r.Context(), h.notes, name); err != nil {
			writePageAnswer(w, nil, err)
			return
		} else if len(homes) > 0 {
			writeError(w, http.StatusConflict, "folder_state", "Another project already uses this name.")
			return
		}
	}
	view := h.folderStatus()
	if !view.Available {
		writeError(w, http.StatusServiceUnavailable, "folder_unavailable", folderUnavailable)
		return
	}
	if kind != "new" {
		state := ""
		for _, project := range view.Projects {
			if project.Name == name {
				state = project.State
			}
		}
		allowed := map[string]string{"setup": string(projectsfolder.StateNeedsSetup), "apply": string(projectsfolder.StateReady), "undo": string(projectsfolder.StateReady)}
		if state == "" {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		if state != allowed[kind] {
			writeError(w, http.StatusConflict, "folder_state", "This project is not ready for that action. "+projectReason(view, name))
			return
		}
	} else {
		// The Worker refuses a name that is there already, and then its access must stay.
		if projects, _ := h.knownProjects(); !slices.ContainsFunc(projects, func(project knownProject) bool { return project.alias == name }) {
			if err := h.closeProjectName(r.Context(), name); err != nil {
				h.writeManagerError(w, errProjectsUnavailable)
				return
			}
		}
	}
	action, ok := h.folders.queue(kind, name, shortID)
	if !ok {
		writeError(w, http.StatusConflict, "folder_busy", "Factory is already working on the projects folder. Try again in a moment.")
		return
	}
	writeJSON(w, http.StatusAccepted, *action)
}

func projectReason(view folderView, name string) string {
	for _, project := range view.Projects {
		if project.Name == name {
			return project.Reason
		}
	}
	return ""
}
