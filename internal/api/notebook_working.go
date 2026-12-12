package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// workingScanTimeout bounds the Thread listing behind the Working on list.
const workingScanTimeout = 2 * time.Second

// workingHandOff is one hand-off to a notebook that an agent is still working on, or whose changes
// wait for review. Kept is true only for a hand-off whose changes are in the notebook; such a
// hand-off is settled and is not listed, so the list always answers false for it.
type workingHandOff struct {
	Notebook       string          `json:"notebook"`
	JobID          string          `json:"job_id"`
	ThreadID       string          `json:"thread_id"`
	Status         restjobs.Status `json:"status"`
	ChangesWaiting bool            `json:"changes_waiting"`
	Kept           bool            `json:"kept"`
}

// listWorkingHandOffs answers the operator's hand-offs to notebooks that are queued or running, or
// succeeded with changes that no one has settled. It reads the Threads the operator submitted, so a
// hand-off is listed only for its own operator, and asks each notebook's Worker which results still wait.
func (h *Handler) listWorkingHandOffs(w http.ResponseWriter, r *http.Request) {
	notebooks := h.readyNotebookNames()
	if notebooks == nil {
		writeError(w, http.StatusServiceUnavailable, "folder_unavailable", folderUnavailable)
		return
	}
	threads, ok := h.manager.(restjobs.ThreadStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "thread_unavailable", "Thread operations are unavailable.")
		return
	}
	principal := h.config.DashboardOperatorID
	ctx, cancel := context.WithTimeout(r.Context(), workingScanTimeout)
	defer cancel()
	page, err := threads.ListThreadsForPrincipal(ctx, principal, 0, 0, restjobs.MaxThreadListLimit)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	type candidate struct {
		thread restjobs.ThreadSnapshot
		name   string
	}
	var found []candidate
	for _, summary := range page.Threads {
		if !slices.Contains(notebooks, summary.Repository) {
			continue
		}
		snapshot, err := threads.GetThreadForPrincipal(summary.ID, principal)
		if err != nil {
			continue
		}
		found = append(found, candidate{thread: snapshot, name: summary.Repository})
	}
	// Each notebook is asked once, and only when one of its hand-offs has succeeded.
	asked := []string{}
	for _, item := range found {
		if slices.Contains(asked, item.name) || !hasSucceededJob(item.thread.Jobs, item.name) {
			continue
		}
		asked = append(asked, item.name)
	}
	waiting := map[string]map[string]bool{}
	for _, name := range asked {
		data, ok := h.awaitNotebookCall(w, r, "working", name, map[string]string{})
		if !ok {
			return
		}
		var answer struct {
			ShortIDs []string `json:"short_ids"`
		}
		if err := json.Unmarshal(data, &answer); err != nil {
			writeError(w, http.StatusServiceUnavailable, "notebook_unavailable", notebookFailedMessage)
			return
		}
		set := map[string]bool{}
		for _, shortID := range answer.ShortIDs {
			set[shortID] = true
		}
		waiting[name] = set
	}
	items := []workingHandOff{}
	for _, item := range found {
		for i := len(item.thread.Jobs) - 1; i >= 0; i-- {
			job := item.thread.Jobs[i]
			if job.Request.Repository != item.name {
				continue
			}
			switch {
			case job.Status == restjobs.StatusQueued || job.Status == restjobs.StatusRunning:
				items = append(items, workingHandOff{Notebook: item.name, JobID: job.ID, ThreadID: item.thread.Thread.ID, Status: job.Status})
			case job.Status == restjobs.StatusSucceeded && len(job.ID) >= 8 && waiting[item.name][job.ID[:8]]:
				items = append(items, workingHandOff{Notebook: item.name, JobID: job.ID, ThreadID: item.thread.Thread.ID, Status: job.Status, ChangesWaiting: true})
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string][]workingHandOff{"hand_offs": items})
}

// readyNotebookNames lists the ready notebooks in the folder report, or returns nil when the report is stale.
func (h *Handler) readyNotebookNames() []string {
	f := h.folders
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.freshLocked() {
		return nil
	}
	names := []string{}
	for _, project := range f.projects {
		if project.Kind == projectsfolder.NotebookKind && project.State == string(projectsfolder.StateReady) {
			names = append(names, project.Name)
		}
	}
	return names
}

// hasSucceededJob reports whether one of a notebook's hand-offs in a Thread has succeeded.
func hasSucceededJob(jobs []restjobs.Snapshot, name string) bool {
	for _, job := range jobs {
		if job.Status == restjobs.StatusSucceeded && job.Request.Repository == name {
			return true
		}
	}
	return false
}
