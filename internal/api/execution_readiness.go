package restapi

import "time"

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

func (h *Handler) executionReady() bool {
	return h.harnessReady() && (h.config.ExecutionReady == nil || h.config.ExecutionReady()) && (!h.config.RequireWorkerReadiness || h.ExecutionReady())
}
