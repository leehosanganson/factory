package restapi

import (
	"sort"
	"time"
)

func (h *Handler) recordWorkerReadiness(ready bool) {
	h.workerReadyMu.Lock()
	defer h.workerReadyMu.Unlock()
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
// GitHub projects in name order.
func (h *Handler) Repositories() []string {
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
	return names
}

func (h *Handler) executionReady() bool {
	return h.harnessReady() && (h.config.ExecutionReady == nil || h.config.ExecutionReady()) && (!h.config.RequireWorkerReadiness || h.ExecutionReady())
}
