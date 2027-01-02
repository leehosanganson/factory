package runtime

import (
	"context"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	// folderSyncInterval is how often the Worker reports the projects folder and takes actions.
	folderSyncInterval = 5 * time.Second
	// folderRescanInterval bounds how stale a scan may be when nothing else triggers one.
	folderRescanInterval = 30 * time.Second
)

// errFolderAway is shown to the person who asked, who may not know what a Worker's folder is.
var errFolderAway = errors.New("Factory cannot reach this project now. Ask an admin to check that Factory's helper is running.")

// remoteWorkerFolderProject is the claim's pointer to a projects folder project.
// The Worker resolves it under its own folder; the claim carries no path.
type remoteWorkerFolderProject struct {
	Alias string `json:"alias"`
}

// remoteWorkerNotebookFollowup names the earlier job of a notebook thread that a follow-up builds on.
type remoteWorkerNotebookFollowup struct {
	Previous string `json:"previous"`
}

// remoteWorkerNotebookCombine is the claim's combine instruction for a notebook job: the job whose
// changes to combine, and the request text of the original result.
type remoteWorkerNotebookCombine struct {
	Result  string `json:"result"`
	Request string `json:"request"`
}

// folderReport is one first-level folder as the Worker sees it. It matches the
// Controller's FolderProject shape.
type folderReport struct {
	Name      string    `json:"name"`
	Versioned bool      `json:"versioned"`
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	Kind      string    `json:"kind,omitempty"`
	Title     string    `json:"title,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

type folderResult struct {
	Mismatch *projectsfolder.BranchMismatch `json:"other_branch,omitempty"`
	ID       string                         `json:"id"`
	OK       bool                           `json:"ok"`
	Message  string                         `json:"message"`
}

type folderSyncRequest struct {
	BranchChecks bool              `json:"branch_checks,omitempty"`
	WorkerID     string            `json:"worker_id"`
	BootID       string            `json:"boot_id"`
	Projects     []folderReport    `json:"projects"`
	Truncated    bool              `json:"truncated"`
	Results      []folderResult    `json:"results"`
	Published    []folderPublished `json:"published,omitempty"`
	// NotebookSources tells the Controller this Worker copies a hand-off's sources for the agent.
	NotebookSources bool `json:"notebook_sources,omitempty"`
	WebResearch     bool `json:"web_research,omitempty"`
}

// folderPublished names a job whose result was stored in a project.
type folderPublished struct {
	JobID   string `json:"job_id"`
	Project string `json:"project"`
}

// maxFolderPublishedPerSync matches the Controller's per-request limit.
const maxFolderPublishedPerSync = 20

// recordFolderPublished queues a stored result for the Controller's next sync.
func (c *remoteWorkerClient) recordFolderPublished(item folderPublished) {
	c.folderMu.Lock()
	defer c.folderMu.Unlock()
	c.folderPublished = append(c.folderPublished, item)
}

// takeFolderPublished removes up to the per-sync limit of queued results. The rest wait.
func (c *remoteWorkerClient) takeFolderPublished() []folderPublished {
	c.folderMu.Lock()
	defer c.folderMu.Unlock()
	n := min(len(c.folderPublished), maxFolderPublishedPerSync)
	taken := append([]folderPublished(nil), c.folderPublished[:n]...)
	c.folderPublished = c.folderPublished[n:]
	return taken
}

// requeueFolderPublished puts back results whose sync did not reach the Controller.
func (c *remoteWorkerClient) requeueFolderPublished(items []folderPublished) {
	c.folderMu.Lock()
	defer c.folderMu.Unlock()
	c.folderPublished = append(items, c.folderPublished...)
}

type folderSyncResponse struct {
	Refresh bool                   `json:"refresh"`
	Actions []folderActionDelivery `json:"actions"`
}

type folderActionDelivery struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	ShortID         string `json:"short_id,omitempty"`
	ConfirmedBranch string `json:"confirmed_branch,omitempty"`
	// QueuedMS is how long the Controller held the action, on its own clock.
	QueuedMS int64 `json:"queued_ms"`
}

// folderActionMaxQueued is the oldest a delivered action may be. An older action is
// dropped unrun and reported as expired, so a stale request never changes the folder.
const folderActionMaxQueued = 2 * time.Minute

const folderActionExpired = "Factory couldn't finish this in time. Check the project and try again."

// folderActionExpiredForWorker reports whether a delivered action waited past the limit.
func folderActionExpiredForWorker(action folderActionDelivery) bool {
	return time.Duration(action.QueuedMS)*time.Millisecond > folderActionMaxQueued
}

// openProjectsFolder opens the Worker's projects folder. The root is fixed when
// the Worker starts, so a folder that disappears later fails each operation.
func openProjectsFolder(root string) (*projectsfolder.Folder, error) {
	return projectsfolder.Open(root, projectsfolder.DefaultLimits)
}

// Factory writes its own commits into projects, so they name Factory rather than a person.
const (
	folderCommitName  = "Factory"
	folderCommitEmail = "factory@localhost"
)

// prepareFolderProject returns the project's directory for a job, or refuses
// when the project is not ready (unversioned, too large, secrets tracked, and so on).
func prepareFolderProject(ctx context.Context, root, alias string) (string, error) {
	folder, err := openProjectsFolder(root)
	if err != nil {
		return "", errFolderAway
	}
	return folder.Ready(ctx, alias)
}

// scanProjectsFolder reports the folder's projects. A missing folder reports nothing.
func scanProjectsFolder(ctx context.Context, root string) ([]folderReport, bool) {
	folder, err := openProjectsFolder(root)
	if err != nil {
		return nil, false
	}
	projects, truncated, err := folder.Scan(ctx, nil)
	if err != nil {
		return nil, false
	}
	reports := make([]folderReport, 0, len(projects))
	for _, project := range projects {
		reports = append(reports, folderReport{Name: project.Name, Versioned: project.Versioned, State: string(project.State), Reason: project.Reason, Kind: project.Kind, Title: project.Title, UpdatedAt: project.UpdatedAt})
	}
	return reports, truncated
}

// runFolderAction runs one file operation on the projects folder and returns a
// plain-words message for the dashboard.
func runFolderAction(ctx context.Context, root string, action folderActionDelivery) (string, error) {
	folder, err := openProjectsFolder(root)
	if err != nil {
		return "", errFolderAway
	}
	switch action.Kind {
	case "setup":
		if err := folder.SetUp(ctx, action.Name); err != nil {
			return "", err
		}
		return "Version control is set up for " + action.Name + ".", nil
	case "new":
		if err := folder.NewEmpty(ctx, action.Name); err != nil {
			return "", err
		}
		return "Created " + action.Name + " with version control.", nil
	case "apply":
		err := folder.ApplyHere(ctx, action.Name, action.ShortID, action.ConfirmedBranch)
		if errors.Is(err, projectsfolder.ErrAlreadyApplied) {
			// The Controller can lose track of an applied change, so asking again succeeds and changes nothing.
			return "These changes are already in " + action.Name + ".", nil
		}
		if err != nil {
			return "", err
		}
		return "Applied the result to " + action.Name + ".", nil
	case "undo":
		if err := folder.Undo(ctx, action.Name, action.ShortID); err != nil {
			return "", err
		}
		return "Undid the result in " + action.Name + ".", nil
	}
	return "", errors.New("that projects folder action is not known")
}

// runFolderSync reports the folder to the Controller and runs the actions it
// hands back. It returns when ctx ends. Failed syncs are retried on the next tick
// and keep their results until the Controller has them.
func runFolderSync(ctx context.Context, config restserver.RemoteWorkerConfig, client *remoteWorkerClient) {
	var results []folderResult
	var reports []folderReport
	var truncated bool
	var scannedAt time.Time
	refresh := true
	for {
		if refresh || len(results) > 0 || time.Since(scannedAt) > folderRescanInterval {
			reports, truncated = scanProjectsFolder(ctx, config.ProjectsFolder)
			scannedAt = time.Now()
		}
		published := client.takeFolderPublished()
		response, err := client.folderSync(ctx, folderSyncRequest{WorkerID: client.workerID, BootID: client.bootID, Projects: reports, Truncated: truncated, Results: results, Published: published})
		if err != nil {
			client.requeueFolderPublished(published)
			if ctx.Err() != nil {
				return
			}
			log.Printf("projects folder sync not sent")
		} else {
			results = nil
			refresh = response.Refresh
			for _, action := range response.Actions {
				if folderActionExpiredForWorker(action) {
					results = append(results, folderResult{ID: action.ID, OK: false, Message: folderActionExpired})
					continue
				}
				message, actionErr := runFolderAction(ctx, config.ProjectsFolder, action)
				result := folderResult{ID: action.ID, OK: actionErr == nil, Message: message}
				if actionErr != nil {
					result.Message = actionErr.Error()
					errors.As(actionErr, &result.Mismatch)
				}
				results = append(results, result)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(folderSyncInterval):
		}
	}
}

// folderSync posts one sync and returns the Controller's answer.
func (c *remoteWorkerClient) folderSync(ctx context.Context, request folderSyncRequest) (folderSyncResponse, error) {
	var response folderSyncResponse
	request.BranchChecks = true
	request.NotebookSources = !c.notebookSourcesRejected.Load()
	request.WebResearch = c.offersWebResearch()
	omitTimes := func() {
		request.Projects = slices.Clone(request.Projects)
		for i := range request.Projects {
			request.Projects[i].UpdatedAt = time.Time{}
		}
	}
	if time.Since(time.Unix(c.codeTimesRejected.Load(), 0)) < createdAgentsPause {
		omitTimes()
	}
	status, err := c.do(ctx, http.MethodPost, "/v1/worker/folder/sync", request, &response)
	if err != nil && status == http.StatusBadRequest && slices.ContainsFunc(request.Projects, func(project folderReport) bool { return !project.UpdatedAt.IsZero() }) {
		omitTimes()
		response = folderSyncResponse{}
		status, err = c.do(ctx, http.MethodPost, "/v1/worker/folder/sync", request, &response)
		if err == nil {
			c.codeTimesRejected.Store(time.Now().Unix())
		}
	}
	if err != nil && status == http.StatusBadRequest {
		// Older Controllers accept only the plain refusal. Never retry the apply itself.
		request.BranchChecks = false
		request.Results = append([]folderResult(nil), request.Results...)
		for i := range request.Results {
			request.Results[i].Mismatch = nil
		}
		response = folderSyncResponse{}
		status, err = c.do(ctx, http.MethodPost, "/v1/worker/folder/sync", request, &response)
	}
	if err != nil && request.WebResearch && status == http.StatusBadRequest {
		request.WebResearch = false
		response = folderSyncResponse{}
		status, err = c.do(ctx, http.MethodPost, "/v1/worker/folder/sync", request, &response)
		if err == nil {
			c.webResearchRejected.Store(true)
		}
	}
	if err != nil && request.NotebookSources && status == http.StatusBadRequest {
		// A Controller from before notebook sources decodes the sync strictly and rejects the field.
		// Retry once without it, and leave it out from now on.
		request.NotebookSources = false
		response = folderSyncResponse{}
		status, err = c.do(ctx, http.MethodPost, "/v1/worker/folder/sync", request, &response)
		if err == nil {
			c.notebookSourcesRejected.Store(true)
		}
	}
	if err != nil {
		return folderSyncResponse{}, err
	}
	if status != http.StatusOK {
		return folderSyncResponse{}, errors.New("projects folder sync was refused")
	}
	return response, nil
}
