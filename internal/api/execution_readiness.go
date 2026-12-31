package restapi

import (
	"context"
	"net/http"
	"sort"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// recordWorkerReadiness keeps one Worker's own answer, so that a Worker that cannot run does not hide one that can.
func (h *Handler) recordWorkerReadiness(workerID string, ready bool) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	h.workerReportSeen = true
	var until time.Time
	if ready {
		until = h.now().Add(workerFreshness)
	}
	h.keepWorkerLocked(workerID, func(worker *workerIsolation) { worker.readyUntil, worker.cannotRun = until, !ready })
}

func (h *Handler) anyWorkerReadyLocked() bool {
	for _, worker := range h.harness.isolation {
		if h.now().Before(worker.readyUntil) {
			return true
		}
	}
	return false
}

// ExecutionReady separates a configured, recently polling Worker from HTTP
// listener readiness. It is not proof that a running process has stopped.
func (h *Handler) ExecutionReady() bool {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	return h.anyWorkerReadyLocked()
}

func (h *Handler) CanExecute() bool { return h.executionReady() }

func (h *Handler) ProviderBackend() string { return h.config.ProviderBackend }

// ProjectNames lists what the page can offer the person: all the operator-approved repository aliases and connected
// projects they may open, in name order, which of those come from the projects folder, so the project picker can
// label them, and which only some people can open. It returns an error, not fewer names, when the project access cannot
// be read.
func (h *Handler) ProjectNames(person restserver.Principal) (all, folder, limited []string, err error) {
	viewer := h.viewerOf(person)
	if _, err := viewer.openProjects(); err != nil {
		return nil, nil, nil, err
	}
	folder = []string{}
	names := make([]string, 0, len(h.config.RepositoryAliases))
	for name := range h.config.RepositoryAliases {
		names = append(names, name)
	}
	if h.github != nil && h.config.GitHubProjectsRemote {
		for _, project := range h.github.usableProjects() {
			names = append(names, project.Alias)
		}
	}
	if h.gitLinkOffered() {
		names = append(names, h.gitLinks.aliases()...)
	}
	if h.folders != nil {
		ready, err := h.claimableFolderNames(context.Background())
		if err != nil {
			return nil, nil, nil, err
		}
		folder = append(folder, ready...)
		kept, err := h.databaseNotebooks(context.Background())
		if err != nil {
			return nil, nil, nil, err
		}
		taken := h.folderTaken()
		for _, book := range kept {
			if !taken(book.Name) {
				folder = append(folder, book.Name)
			}
		}
	}
	names = append(names, folder...)
	sort.Strings(names)
	all, limited = viewer.openNames(names), []string{}
	// An administrator opens every project, also when the access cannot be read.
	if access, err := viewer.access(); err == nil {
		for _, name := range all {
			if access.Limited(name) {
				limited = append(limited, name)
			}
		}
	}
	return all, viewer.openNames(folder), limited, nil
}

func (h *Handler) executionReady() bool {
	return h.harnessReady() && (h.config.ExecutionReady == nil || h.config.ExecutionReady()) && (!h.config.RequireWorkerReadiness || h.ExecutionReady())
}

// AcceptsWork reports whether new work may be queued now. It is looser than
// CanExecute: an operator-confirmed agent that is only being checked again, as
// after a restart or one failed run, still takes work into the queue. Claims
// keep requiring a passed check, so queued work never runs on an unchecked agent.
func (h *Handler) AcceptsWork() bool {
	if h.executionReady() {
		return true
	}
	if h.config.ExecutionReady != nil && !h.config.ExecutionReady() || !h.agentReturning() {
		return false
	}
	if !h.config.RequireWorkerReadiness {
		return true
	}
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	// No Worker has reported since this server started, so it has not said it cannot run.
	return !h.workerReportSeen || h.anyWorkerReadyLocked()
}

// agentReturning reports whether any offered agent still holds the operator's confirmation.
func (h *Handler) agentReturning() bool {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for _, name := range h.visibleAgentsLocked() {
		if h.harness.agents[name].current().standsConfirmed() {
			return true
		}
	}
	return false
}

func writeExecutionNotReady(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "execution_not_ready", "No agent is ready yet. An admin needs to finish AI model setup.")
}
