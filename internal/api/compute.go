package restapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// computeRecord is what the Controller itself keeps about one computer that runs agents, by Worker ID. The name and the
// pause are an admin's and survive a restart. isolation holds what the computer says about itself, and forgets it sooner.
type computeRecord struct {
	name   string
	paused bool
	// seen is the last sign of the computer since this server started.
	seen time.Time
}

// kept reports whether an admin set something, so that the record is saved and never dropped by itself.
func (c computeRecord) kept() bool { return c.name != "" || c.paused }

// computeFile is a computer with an admin's name or pause in the settings file.
type computeFile struct {
	Name   string `json:"name,omitempty"`
	Paused bool   `json:"paused,omitempty"`
}

type computeHarnessView struct {
	Name    string `json:"name"`
	Adapter string `json:"adapter"`
	Program string `json:"program"`
	Ready   bool   `json:"ready"`
	Reason  string `json:"reason,omitempty"`
}

type computeAgentView struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// computeView is one computer as an admin sees it. The computer chose its ID and the names of its harnesses.
type computeView struct {
	ProjectChecks []restjobs.CheckSetup `json:"project_checks,omitempty"`
	ID            string                `json:"id"`
	Name          string                `json:"name,omitempty"`
	Online        bool                  `json:"online"`
	LastSeenAt    *time.Time            `json:"last_seen_at,omitempty"`
	Sandboxed     bool                  `json:"sandboxed"`
	Paused        bool                  `json:"paused"`
	NeedsUpdate   bool                  `json:"needs_update"`
	Running       int                   `json:"running"`
	Harnesses     []computeHarnessView  `json:"harnesses"`
	Agents        []computeAgentView    `json:"agents"`
}

const computePausedWait = "The computer for this work is paused. This starts when an admin resumes it."

// noteComputeLocked keeps when a computer was last there. The oldest one that nothing holds makes room for a new one,
// because a Worker chooses its own ID.
func (h *Handler) noteComputeLocked(id string) {
	record, known := h.harness.compute[id]
	if !known && len(h.harness.compute) >= maxKeptWorkers {
		oldest := ""
		for other, candidate := range h.harness.compute {
			if _, connected := h.harness.isolation[other]; !connected && !candidate.kept() && (oldest == "" || candidate.seen.Before(h.harness.compute[oldest].seen)) {
				oldest = other
			}
		}
		// Without one, those left are connected or an admin's, and both of these have a limit of their own.
		delete(h.harness.compute, oldest)
	}
	record.seen = h.now()
	h.setComputeLocked(id, record)
}

func (h *Handler) setComputeLocked(id string, record computeRecord) {
	if h.harness.compute == nil {
		h.harness.compute = map[string]computeRecord{}
	}
	h.harness.compute[id] = record
}

// forgetWorkerLocked drops what a Worker said about itself.
func (h *Handler) forgetWorkerLocked(id string) {
	delete(h.harness.isolation, id)
	for _, agent := range h.harness.agents {
		agent.forgetWorker(id)
	}
}

// adoptComputeLocked gives the name and the pause of a Worker's former IDs to its present one, while no Worker is
// connected under the former ID. It reports whether there is something to save.
func (h *Handler) adoptComputeLocked(workerID string, former []string) bool {
	changed := false
	// The newest ID comes last, and its name counts first.
	for _, old := range slices.Backward(former) {
		record, known := h.harness.compute[old]
		if !known || h.workerThereLocked(old) {
			continue
		}
		delete(h.harness.compute, old)
		if record.kept() {
			current := h.harness.compute[workerID]
			current.name, current.paused = cmp.Or(current.name, record.name), current.paused || record.paused
			h.setComputeLocked(workerID, current)
			changed = true
		}
	}
	return changed
}

func (h *Handler) computeFileLocked() map[string]computeFile {
	file := map[string]computeFile{}
	for id, record := range h.harness.compute {
		if record.kept() {
			file[id] = computeFile{Name: record.name, Paused: record.paused}
		}
	}
	return file
}

// loadComputeLocked takes in the stored computers. A pause that cannot be read is an error, because the computer would
// silently work again. A name is only decoration.
func (h *Handler) loadComputeLocked(data json.RawMessage) error {
	var stored map[string]computeFile
	if len(data) > 0 && json.Unmarshal(data, &stored) != nil || len(stored) > maxKeptWorkers {
		return errors.New("invalid harness settings")
	}
	h.harness.compute = nil
	for id, entry := range stored {
		if !remoteWorkerIDPattern.MatchString(id) {
			return errors.New("invalid harness settings")
		}
		name, problem := cleanAgentName(agentName{Name: entry.Name})
		if problem != "" {
			log.Printf("harness: a stored name of a computer was left out because it cannot be used")
		}
		h.setComputeLocked(id, computeRecord{name: name.Name, paused: entry.Paused})
	}
	return nil
}

// pausedWait says that a queued run waits because every connected computer that could take it is paused.
func (h *Handler) pausedWait(agent, project string) string {
	paused, open := h.computersFor(agent, project, false)
	// Only a paused computer makes it worth reading who may open the project.
	if paused && h.limitedProject(project) {
		paused, open = h.computersFor(agent, project, true)
	}
	if !paused || open {
		return ""
	}
	return computePausedWait
}

// computersFor reports whether a paused computer could take such a run, and whether one that is not paused could.
func (h *Handler) computersFor(agent, project string, sandboxed bool) (paused, open bool) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for id, worker := range h.harness.isolation {
		if !h.workerThereLocked(id) || worker.offer == nil || sandboxed && !worker.sandboxed || !slices.Contains(worker.offer.projects, project) ||
			agent == "" && len(worker.offer.agents) == 0 || agent != "" && !slices.Contains(worker.offer.agents, agent) {
			continue
		}
		if h.harness.compute[id].paused {
			paused = true
		} else {
			open = true
		}
	}
	return paused, open
}

func (h *Handler) computeKnownLocked(id string) bool {
	_, connected := h.harness.isolation[id]
	_, recorded := h.harness.compute[id]
	return connected || recorded || h.hasMadeAgentsLocked(id)
}

func (h *Handler) hasMadeAgentsLocked(id string) bool {
	for _, agent := range h.harness.agents {
		if id != "" && agent.created.worker == id {
			return true
		}
	}
	return false
}

func (h *Handler) computeViewLocked(id string, running int, problems []restjobs.CheckSetup) computeView {
	record, worker := h.harness.compute[id], h.harness.isolation[id]
	view := computeView{ID: id, Name: record.name, Online: h.workerThereLocked(id), Sandboxed: worker.sandboxed, Paused: record.paused, Running: running, Harnesses: []computeHarnessView{}, Agents: []computeAgentView{}}
	if !record.seen.IsZero() {
		seen := record.seen.UTC()
		view.LastSeenAt = &seen
	}
	view.ProjectChecks = problems
	// A Worker without harness setups has no agent to tell anything.
	view.NeedsUpdate = view.Online && len(worker.setups) > 0 && worker.offer != nil && !worker.briefs
	for _, name := range slices.Sorted(maps.Keys(worker.setups)) {
		setup := worker.setups[name]
		reason := h.harnessProblemLocked(id, name, setup)
		view.Harnesses = append(view.Harnesses, computeHarnessView{Name: name, Adapter: setup.adapter, Program: agentProgram(setup.adapter), Ready: reason == "", Reason: reason})
	}
	names := []string{}
	for name, agent := range h.harness.agents {
		if name != "" && (agent.created.worker == id || agent.created.worker == "" && view.Online && agent.checks[id] != nil) {
			names = append(names, name)
		}
	}
	sortAgentNames(names)
	for _, name := range names {
		view.Agents = append(view.Agents, computeAgentView{Name: name, Label: h.agentLabelLocked(name)})
	}
	return view
}

// harnessProblemLocked says why a harness cannot run on a computer now, or "". The check of an agent that uses it counts
// first. One that no agent uses yet is ready when an admin can make an agent of it.
func (h *Handler) harnessProblemLocked(workerID, setupName string, setup harnessSetup) string {
	worker := h.harness.isolation[workerID]
	if !h.workerThereLocked(workerID) {
		return "offline"
	}
	if worker.cannotRun {
		return "not_ready"
	}
	problem, passed := "", false
	for name, agent := range h.harness.agents {
		if name != setupName && agent.created != (createdAgent{worker: workerID, harness: setupName}) || agent.settings.Revision == 0 {
			continue
		}
		for _, choice := range agent.choices() {
			c := choice.check(workerID)
			switch {
			case c != nil && c.status == "passed":
				passed = true
			case c == nil || c.status == "pending" && !c.programMissing:
				problem = "checking"
			case problem != "checking":
				problem = cmp.Or(c.reason, "unknown")
			}
		}
	}
	if !passed && problem != "" {
		return problem
	}
	if !passed {
		if reason := worker.withoutModel(setup); reason != "" {
			return reason
		}
	}
	// The computer leaves an agent out of what it can run only while it has no key or login for it.
	if worker.offer != nil && !slices.Contains(worker.ready, setupName) {
		return "credentials_unavailable"
	}
	return ""
}

func (h *Handler) computeActivity(ctx context.Context) (map[string]int, map[string][]restjobs.CheckSetup, error) {
	if h.config.RemoteWorkerAPI == nil {
		return nil, nil, nil
	}
	store, ok := h.config.RemoteWorkerAPI.Store.(interface {
		RunningByWorker(context.Context) (map[string]int, error)
		ProjectCheckProblems(context.Context) (map[string][]restjobs.CheckSetup, error)
	})
	if !ok {
		return nil, nil, nil
	}
	running, err := store.RunningByWorker(ctx)
	if err != nil {
		return running, nil, err
	}
	problems, err := store.ProjectCheckProblems(ctx)
	return running, problems, err
}

func (h *Handler) listCompute(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, http.StatusBadRequest, "invalid_request", "Query parameters are not supported.")
		return
	}
	running, problems, err := h.computeActivity(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "The runs could not be read.")
		return
	}
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	known := map[string]bool{}
	for id := range problems {
		known[id] = true
	}
	for id := range h.harness.isolation {
		known[id] = true
	}
	for id := range h.harness.compute {
		known[id] = true
	}
	for _, agent := range h.harness.agents {
		if agent.created.worker != "" {
			known[agent.created.worker] = true
		}
	}
	views := make([]computeView, 0, len(known))
	for _, id := range slices.Sorted(maps.Keys(known)) {
		views = append(views, h.computeViewLocked(id, running[id], problems[id]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"compute": views})
}

func (h *Handler) serveCompute(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method == http.MethodDelete {
		h.forgetCompute(w, r.Context(), id)
		return
	}
	var input struct {
		Name   *string `json:"name"`
		Paused *bool   `json:"paused"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, 4096) {
		return
	}
	if input.Name == nil && input.Paused == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Send a name or paused.")
		return
	}
	name := ""
	if input.Name != nil {
		chosen, problem := cleanAgentName(agentName{Name: *input.Name})
		if problem != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", problem)
			return
		}
		name = chosen.Name
	}
	running, problems, err := h.computeActivity(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "The runs could not be read.")
		return
	}
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	if !h.computeKnownLocked(id) && len(problems[id]) == 0 {
		writeNotFound(w)
		return
	}
	if h.config.HarnessSettingsFile == "" {
		writeError(w, http.StatusConflict, "conflict", "This server cannot save changes to its compute.")
		return
	}
	previous, recorded := h.harness.compute[id]
	next, kept := previous, 0
	if input.Name != nil {
		next.name = name
	}
	if input.Paused != nil {
		next.paused = *input.Paused
	}
	for other, record := range h.harness.compute {
		if record.kept() {
			kept++
		}
		// A name that is another computer's ID would pass this one off as that one.
		if other != id && next.name != "" && (strings.EqualFold(next.name, record.name) || strings.EqualFold(next.name, other)) {
			writeError(w, http.StatusConflict, "name_taken", "Another computer has this name.")
			return
		}
	}
	if next.kept() && !previous.kept() && kept >= maxKeptWorkers {
		writeError(w, http.StatusConflict, "too_many", "There are too many computers with a name or a pause. Forget one first.")
		return
	}
	h.setComputeLocked(id, next)
	if err := h.saveHarnessLocked(); err != nil {
		h.setComputeLocked(id, previous)
		if !recorded {
			delete(h.harness.compute, id)
		}
		writeError(w, http.StatusServiceUnavailable, "unavailable", "The computer could not be saved.")
		return
	}
	writeJSON(w, http.StatusOK, h.computeViewLocked(id, running[id], problems[id]))
}

// forgetCompute drops a computer that is gone. When it connects again it is a new one.
func (h *Handler) forgetCompute(w http.ResponseWriter, ctx context.Context, id string) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	switch {
	case h.workerThereLocked(id):
		writeError(w, http.StatusConflict, "online", "This computer is connected. Stop Factory on it first.")
		return
	case h.hasMadeAgentsLocked(id):
		writeError(w, http.StatusConflict, "has_agents", "Agents live on this computer. Remove them first.")
		return
	}
	forgotChecks := false
	if api := h.config.RemoteWorkerAPI; api != nil {
		if store, ok := api.Store.(interface {
			ForgetProjectChecks(context.Context, string) (bool, error)
		}); ok {
			var err error
			forgotChecks, err = store.ForgetProjectChecks(ctx, id)
			if err != nil {
				writeError(w, http.StatusServiceUnavailable, "unavailable", "The computer could not be forgotten.")
				return
			}
		}
	}
	if !forgotChecks && !h.computeKnownLocked(id) {
		writeNotFound(w)
		return
	}
	previous := h.harness.compute[id]
	delete(h.harness.compute, id)
	if previous.kept() {
		if err := h.saveHarnessLocked(); err != nil {
			h.setComputeLocked(id, previous)
			writeError(w, http.StatusServiceUnavailable, "unavailable", "The computer could not be forgotten.")
			return
		}
	}
	h.forgetWorkerLocked(id)
	w.WriteHeader(http.StatusNoContent)
}
