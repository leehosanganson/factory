package restapi

import (
	"net/http"
	"sort"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

func (h *Handler) recordWorkerReadiness(ready bool) {
	h.workerReadyMu.Lock()
	defer h.workerReadyMu.Unlock()
	h.workerReported = true
	if ready {
		h.workerReadyUntil = h.now().Add(15 * time.Second)
	} else {
		h.workerReadyUntil = time.Time{}
	}
}

// ExecutionReady separates a configured, recently polling Worker from HTTP
// listener readiness. It is not proof that a running process has stopped.
func (h *Handler) ExecutionReady() bool {
	h.workerReadyMu.Lock()
	defer h.workerReadyMu.Unlock()
	return h.now().Before(h.workerReadyUntil)
}

func (h *Handler) CanExecute() bool { return h.executionReady() }

func (h *Handler) ProviderBackend() string { return h.config.ProviderBackend }

// Repositories returns the operator-approved repository aliases and connected
// GitHub projects the person may open, in name order.
func (h *Handler) Repositories(person restserver.Principal) []string {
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
		names = append(names, h.claimableFolderNames()...)
	}
	sort.Strings(names)
	return h.viewerOf(person).openNames(names)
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
	h.workerReadyMu.Lock()
	defer h.workerReadyMu.Unlock()
	// No Worker has reported since this server started, so it has not said it cannot run.
	return !h.workerReported || h.now().Before(h.workerReadyUntil)
}

// agentReturning reports whether any offered agent still holds the operator's confirmation.
func (h *Handler) agentReturning() bool {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for _, name := range h.visibleAgentsLocked() {
		if h.harness.agents[name].standsConfirmed() {
			return true
		}
	}
	return false
}

func writeExecutionNotReady(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "execution_not_ready", "Configure and validate Worker credentials before submitting work.")
}
