package restapi

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	maxCreatedAgents = restserver.MaxCreatedAgents
	// maxRemovedAgents bounds the agents that are kept only for their name in history and to stay removed.
	maxRemovedAgents = 32
)

// createdAgent binds an agent an admin made to one computer and one of the harness setups that computer offers.
type createdAgent struct{ worker, harness string }

// harnessSetup is one coding agent a Worker offers under the name in its harness_profiles.
type harnessSetup struct {
	capabilities *capabilityReport
	adapter      string
	// needsModel says that this setup cannot run without a model chosen here.
	needsModel bool
}

// removedAgent is what stays of an agent after an admin removed it. An agent named after a harness setup would
// otherwise come back with the next report of a Worker that offers the setup.
type removedAgent struct {
	label, adapter string
	at             time.Time
}

// agentRecord is one agent in the settings file that needs no model there: one an admin made, one that runs on its
// harness's own model, or a removed one. A Controller from before records skips them.
type agentRecord struct {
	ID        string     `json:"id"`
	Worker    string     `json:"worker,omitempty"`
	Harness   string     `json:"harness,omitempty"`
	Adapter   string     `json:"adapter,omitempty"`
	Revision  uint64     `json:"revision,omitempty"`
	Moved     uint64     `json:"moved,omitempty"`
	Confirmed bool       `json:"confirmed,omitempty"`
	Removed   *time.Time `json:"removed,omitempty"`
	Label     string     `json:"label,omitempty"`
	// InUse is the confirmed choice that works while the harness's own model does not.
	InUse *harnessFileChoice `json:"in_use,omitempty"`
}

// harnessSetupView is one place where an admin can make an agent. Reason says why not: update_worker or needs_model.
type harnessSetupView struct {
	Worker  string `json:"worker"`
	Harness string `json:"harness"`
	Adapter string `json:"adapter"`
	Program string `json:"program"`
	Move    bool   `json:"move,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// ownModel reports whether the agent runs on its harness's own model, because none was chosen here.
func (a *agentHarness) ownModel() bool { return a.settings.Revision != 0 && a.settings.Model == "" }

// usedOncePassed reports whether every passed check puts the agent to work, with no person to confirm it. An agent an
// admin made has no choice to confirm, and its owner changes its setup on the computer, so a restart there checks it again.
func (a *agentHarness) usedOncePassed() bool { return a.created.worker != "" }

// agentRecordsLocked lists what saveHarnessLocked keeps as records.
func (h *Handler) agentRecordsLocked() []agentRecord {
	var records []agentRecord
	for _, name := range slices.Sorted(maps.Keys(h.harness.agents)) {
		agent := h.harness.agents[name]
		if agent.ownModel() {
			records = append(records, agentRecord{ID: name, Worker: agent.created.worker, Harness: agent.created.harness, Moved: agent.moved, Adapter: agent.adapter, Revision: agent.settings.Revision, Confirmed: agent.standsConfirmed(), InUse: agent.fileInUse()})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(h.harness.removed)) {
		removed := h.harness.removed[name]
		records = append(records, agentRecord{ID: name, Adapter: removed.adapter, Label: removed.label, Removed: &removed.at})
	}
	return records
}

// loadAgentRecordsLocked takes in the stored records. A record this version cannot use is an error, because leaving an
// agent out would drop it from the file with the next change.
func (h *Handler) loadAgentRecordsLocked(records []agentRecord) error {
	h.harness.removed = map[string]removedAgent{}
	for _, record := range records {
		_, twice := h.harness.agents[record.ID]
		_, removed := h.harness.removed[record.ID]
		created := record.Worker != "" || record.Harness != ""
		if !agentNamePattern.MatchString(record.ID) || twice || removed || created && (!remoteWorkerIDPattern.MatchString(record.Worker) || !agentNamePattern.MatchString(record.Harness)) {
			return errors.New("invalid harness settings")
		}
		if record.Removed != nil {
			h.harness.removed[record.ID] = removedAgent{label: record.Label, adapter: record.Adapter, at: *record.Removed}
			continue
		}
		if record.Revision == 0 || record.Moved > record.Revision || !created && record.Moved != 0 {
			return errors.New("invalid harness settings")
		}
		agent := &agentHarness{adapter: record.Adapter, moved: record.Moved, created: createdAgent{worker: record.Worker, harness: record.Harness}, settings: HarnessSettings{Revision: record.Revision, Status: "unvalidated"}}
		h.harness.agents[record.ID] = agent
		if record.Confirmed || agent.usedOncePassed() {
			h.startRevalidationLocked(agent)
		}
		if err := h.loadInUseLocked(agent, record.InUse); err != nil {
			return err
		}
	}
	return nil
}

// knownReportsLocked leaves out what a Worker says about agents that were removed, or that are not its own.
func (h *Handler) knownReportsLocked(workerID string, reports []harnessAgentReport) []harnessAgentReport {
	known := make([]harnessAgentReport, 0, len(reports))
	for _, r := range reports {
		if _, removed := h.harness.removed[r.Name]; removed {
			continue
		}
		want := createdAgent{}
		if r.Harness != "" {
			want = createdAgent{worker: workerID, harness: r.Harness}
		}
		agent := h.harness.agents[r.Name]
		if agent == nil && r.Harness != "" || agent != nil && agent.created != want {
			continue
		}
		known = append(known, r)
	}
	return known
}

// adoptFormerLocked gives the agents, the name and the pause of a Worker's former IDs to its present one, while no Worker is connected
// under the former ID.
func (h *Handler) adoptFormerLocked(workerID string, former []string) {
	changed := h.adoptComputeLocked(workerID, former)
	for _, agent := range h.harness.agents {
		if old := agent.created.worker; old != "" && old != workerID && slices.Contains(former, old) && !h.workerThereLocked(old) {
			agent.created.worker, changed = workerID, true
		}
	}
	if changed {
		if err := h.saveHarnessLocked(); err != nil {
			log.Printf("harness: could not save the new ID of a computer: %v", err)
		}
	}
}

// harnessSetupsLocked lists the setups of the connected Workers. A Worker that runs no named agents has none.
func (h *Handler) harnessSetupsLocked() []harnessSetupView {
	views := []harnessSetupView{}
	for _, id := range slices.Sorted(maps.Keys(h.harness.isolation)) {
		if !h.workerThereLocked(id) {
			continue
		}
		worker := h.harness.isolation[id]
		for _, name := range slices.Sorted(maps.Keys(worker.setups)) {
			setup := worker.setups[name]
			views = append(views, harnessSetupView{Worker: id, Harness: name, Adapter: setup.adapter, Program: agentProgram(setup.adapter), Move: worker.moveAgents, Reason: worker.withoutModel(setup)})
		}
	}
	return views
}

// withoutModel says why the setup cannot run on its own model on this Worker, or "" when it can.
func (w workerIsolation) withoutModel(setup harnessSetup) string {
	switch {
	case !w.createdAgents:
		return "update_worker"
	case setup.needsModel:
		return "needs_model"
	}
	return ""
}

var withoutModelMessages = map[string]string{
	"update_worker": "Update Factory on that computer first.",
	"needs_model":   "This program needs a model there, so it cannot run on its own settings yet.",
}

// ownModelProblemLocked says why an agent cannot give up its chosen model, or "". Every connected computer that offers
// the agent must be able to run it without one.
func (h *Handler) ownModelProblemLocked(agent *agentHarness) string {
	if agent.created.worker != "" {
		return ""
	}
	for id, c := range agent.checks {
		if reason := h.harness.isolation[id].withoutModel(harnessSetup{needsModel: c.needsModel}); reason != "" {
			return withoutModelMessages[reason]
		}
	}
	if len(agent.checks) == 0 {
		return "No connected computer offers this agent."
	}
	return ""
}

func (h *Handler) checkSetupLocked(w http.ResponseWriter, workerID, setupName string, moving bool) (harnessSetup, bool) {
	worker := h.harness.isolation[workerID]
	setup, offered := worker.setups[setupName]
	if !offered || !h.workerThereLocked(workerID) {
		writeError(w, 409, "not_connected", "That computer is not connected, or does not offer this program.")
		return setup, false
	}
	reason := worker.withoutModel(setup)
	if moving && !worker.moveAgents && reason == "" {
		reason = "update_worker"
	}
	if reason != "" {
		writeError(w, 409, reason, withoutModelMessages[reason])
		return setup, false
	}
	return setup, true
}

func (h *Handler) serveMoveAgent(w http.ResponseWriter, name, worker, harness string, revision uint64) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	old := h.harness.agents[name]
	if old == nil || old.created.worker == "" || name == "" {
		writeError(w, 400, "invalid_request", "Choose an agent made in Factory.")
		return
	}
	if revision != old.settings.Revision {
		writeError(w, 409, "conflict", "Settings changed. Reload before trying again.")
		return
	}
	target := createdAgent{worker: worker, harness: harness}
	if target == old.created {
		writeJSON(w, 200, h.agentViewLocked(name))
		return
	}
	setup, ok := h.checkSetupLocked(w, worker, harness, true)
	if !ok {
		return
	}
	// Replace only the run settings. No check, fallback model or Worker offer follows the agent.
	next := &agentHarness{created: target, moved: revision + 1, adapter: setup.adapter, settings: HarnessSettings{Revision: revision + 1}}
	h.startRevalidationLocked(next)
	h.harness.agents[name] = next
	if err := h.saveHarnessLocked(); err != nil {
		h.harness.agents[name] = old
		writeError(w, 503, "unavailable", "The agent could not be saved.")
		return
	}
	writeJSON(w, 200, h.agentViewLocked(name))
}

// serveCreateAgent makes an agent on one computer and has it checked. Making it is the wish to use it, so it takes work
// as soon as the check passes.
func (h *Handler) serveCreateAgent(w http.ResponseWriter, workerID, setupName string, typed agentName, texts agentTexts) {
	if h.config.HarnessSettingsFile == "" {
		writeError(w, 409, "conflict", "This server cannot save agents.")
		return
	}
	chosen, problem := cleanAgentName(typed)
	if problem == "" && chosen.Name == "" {
		problem = "Give the agent a name."
	}
	if problem == "" {
		problem = texts.clean()
	}
	if problem != "" {
		writeError(w, 400, "invalid_request", problem)
		return
	}
	if texts.Role != nil {
		chosen.Role = *texts.Role
	}
	if texts.Instructions != nil {
		chosen.Instructions = *texts.Instructions
	}
	people := h.peopleNames()
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	setup, ok := h.checkSetupLocked(w, workerID, setupName, false)
	if !ok {
		return
	}
	created := 0
	for _, agent := range h.harness.agents {
		if agent.created.worker != "" {
			created++
		}
	}
	if created >= maxCreatedAgents {
		writeError(w, 409, "too_many", "There are too many agents. Remove one first.")
		return
	}
	id, err := h.newAgentIDLocked()
	if err != nil {
		writeError(w, 503, "unavailable", "The agent could not be made.")
		return
	}
	agent := &agentHarness{adapter: setup.adapter, created: createdAgent{worker: workerID, harness: setupName}, settings: HarnessSettings{Revision: 1}}
	h.harness.agents[id] = agent
	h.startRevalidationLocked(agent)
	if problem := h.agentNameTakenLocked(id, chosen, people); problem != "" {
		delete(h.harness.agents, id)
		writeError(w, 409, "name_taken", problem)
		return
	}
	previous := h.harness.names
	h.harness.names = h.namesWithLocked(id, chosen)
	if err := h.saveHarnessLocked(); err != nil {
		h.harness.names = previous
		delete(h.harness.agents, id)
		writeError(w, 503, "unavailable", "The agent could not be saved.")
		return
	}
	writeJSON(w, 200, h.agentViewLocked(id))
}

// newAgentIDLocked makes an ID that no agent has or had.
func (h *Handler) newAgentIDLocked() (string, error) {
	if h.harness.agents == nil {
		h.harness.agents = map[string]*agentHarness{}
	}
	for {
		var random [6]byte
		if _, err := rand.Read(random[:]); err != nil {
			return "", err
		}
		id := "agent-" + hex.EncodeToString(random[:])
		_, removed := h.harness.removed[id]
		if h.harness.agents[id] == nil && !removed {
			return id, nil
		}
	}
}

// serveRemoveAgent takes an agent away for good. A run of it that goes on finishes, and work that waits for it says
// that it was removed.
func (h *Handler) serveRemoveAgent(w http.ResponseWriter, name string) {
	if h.config.HarnessSettingsFile == "" {
		writeError(w, 409, "conflict", "This server cannot remove agents.")
		return
	}
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	agent := h.harness.agents[name]
	if agent == nil || name == "" {
		writeError(w, 400, "invalid_request", "Unknown agent.")
		return
	}
	previousNames, previousRemoved := h.harness.names, h.harness.removed
	removed := maps.Clone(previousRemoved)
	if removed == nil {
		removed = map[string]removedAgent{}
	}
	removed[name] = removedAgent{label: h.agentLabelLocked(name), adapter: agent.adapter, at: h.now().UTC()}
	forgetRemoved(removed)
	names := maps.Clone(previousNames)
	delete(names, name)
	delete(h.harness.agents, name)
	h.harness.names, h.harness.removed = names, removed
	if err := h.saveHarnessLocked(); err != nil {
		h.harness.agents[name], h.harness.names, h.harness.removed = agent, previousNames, previousRemoved
		writeError(w, 503, "unavailable", "The agent could not be removed.")
		return
	}
	writeJSON(w, 200, map[string]string{"removed": name})
}

// forgetRemoved drops the oldest removed agents when there are too many. The made ones go first, because no Worker can
// bring those back.
func forgetRemoved(removed map[string]removedAgent) {
	for len(removed) > maxRemovedAgents {
		oldest := slices.MinFunc(slices.Collect(maps.Keys(removed)), func(a, b string) int {
			made := func(name string) int {
				if strings.HasPrefix(name, "agent-") {
					return 0
				}
				return 1
			}
			return cmp.Or(cmp.Compare(made(a), made(b)), removed[a].at.Compare(removed[b].at))
		})
		delete(removed, oldest)
	}
}

// decodeAgentRecords reads the records of a settings file.
func decodeAgentRecords(data json.RawMessage) ([]agentRecord, error) {
	var records []agentRecord
	if len(data) > 0 && json.Unmarshal(data, &records) != nil {
		return nil, errors.New("invalid harness settings")
	}
	return records, nil
}

// keyProvider is the provider whose saved key a choice takes. One without a model has none, so the program's only
// provider counts.
func keyProvider(adapter string, s HarnessSettings) string {
	if s.Revision != 0 && s.Model == "" {
		return harness.OwnProvider(adapter)
	}
	return s.Provider
}
