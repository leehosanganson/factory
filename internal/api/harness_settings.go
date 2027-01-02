package restapi

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// HarnessSettings contains no secrets, paths, commands, or provider endpoints.
type HarnessSettings struct {
	Revision   uint64     `json:"revision"`
	Provider   string     `json:"provider"`
	Model      string     `json:"model"`
	Validation uint64     `json:"validation"`
	Status     string     `json:"status"`
	Confirmed  bool       `json:"confirmed"`
	CheckedAt  *time.Time `json:"checked_at,omitempty"`
	// FailureReason is a fixed enum from the Worker; it never carries Pi diagnostics.
	FailureReason string `json:"failure_reason,omitempty"`
}

// HarnessModel is one provider/model pair from the Worker's local Pi catalog.
type HarnessModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// harnessAgentLabels names each adapter for the browser. The Controller owns
// this table, so no Worker-supplied text reaches the settings page.
var harnessAgentLabels = map[string]string{
	"claude":   "Claude Code",
	"codex":    "Codex",
	"opencode": "OpenCode",
	"pi":       "Pi",
	"a2a-pi":   "Pi",
	"gemini":   "Gemini CLI",
}

// agentPreference orders agents for the default selection. Other agents follow, sorted by name.
var agentPreference = []string{"claude", "codex", "opencode", "gemini", "pi"}

var agentNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

const (
	maxHarnessModels = 200
	// A Worker reports every setup with its own model list, so the limit grows with their number. The agents an admin
	// made are reported without one.
	maxHarnessReportBytes = maxHarnessAgents * 64 << 10
	maxHarnessAgents      = restserver.MaxWorkerAgents
	// maxHarnessFileBytes leaves room for every created and removed agent with the longest name, texts and Worker ID, and
	// for every computer with a name. JSON uses at most six bytes for a character that it escapes.
	maxHarnessFileBytes = 64<<10 + 6*maxAgentNames*(maxAgentRoleRunes+maxAgentInstructionsRunes) + 512*maxKeptWorkers
	// A browser can send twelve bytes for one character of an agent's texts.
	maxHarnessRequestBody = 4096 + 12*(maxAgentRoleRunes+maxAgentInstructionsRunes)
)

// agentHarness is one agent's saved choice and its Worker-reported state.
type agentHarness struct {
	adapter string
	// created is empty for an agent that is a harness setup's own: its name is the setup's, and every Worker that
	// offers the setup can run it.
	created createdAgent
	// moved is the revision of the last setup change. A key change alone must not start a new session.
	moved        uint64
	present      bool
	settings     HarnessSettings
	models       []HarnessModel
	keyProviders []string
	// reconfirm restores an operator's earlier confirmation once a fresh
	// validation passes, after a Controller restart or a new Worker boot.
	reconfirm bool
	// useOncePassed is an operator's wish to use the choice as soon as the
	// running check passes. It ends with that check, whatever its result.
	useOncePassed     bool
	validationStarted time.Time
	recheck           recheckPlan
	// workerLeft says that the agent failed because the Workers that stood went away or miss its program, not by their
	// own check. The confirmation then waits for the next Worker that joins or has the program again, also after the last
	// automatic check: a laptop can sleep longer than those last.
	workerLeft bool
	// checks holds what each connected Worker that offers this agent says about it, by worker ID.
	checks map[string]*workerCheck
	// since is the first revision of this same choice, after an admin went back to it; otherwise zero.
	since uint64
	// inUse is the confirmed choice that still runs the agent's work while the newest one, above, is not confirmed. It
	// is nil when there is no other choice, and has none itself.
	inUse *agentHarness
}

// workerCheck is one Worker's own check of an agent. The settings above are what the admin sees: they pass with the
// first Worker that passes, and fail only when no other Worker passed or still checks.
type workerCheck struct {
	programMissing bool // independent of the saved model check
	models         []HarnessModel
	keyProviders   []string
	needsModel     bool
	// revision and base are the agent's choice and check that this belongs to. validation is the number this Worker is
	// asked for; it differs from base when only this Worker checks again.
	revision, base, validation uint64
	status                     string // pending, passed or failed
	reason                     string // why it failed, as the Worker says
	recheck                    recheckPlan
}

// check returns a Worker's check of the current choice, or nil when the Worker does not offer the agent.
func (a *agentHarness) check(workerID string) *workerCheck {
	c, s := a.checks[workerID], a.settings
	if c != nil && (c.status == "" || c.revision != s.Revision || c.base != s.Validation) {
		*c = workerCheck{programMissing: c.programMissing, models: c.models, keyProviders: c.keyProviders, needsModel: c.needsModel, revision: s.Revision, base: s.Validation, validation: s.Validation, status: "pending"}
	}
	return c
}

// othersStand reports whether a Worker other than this one passed the current check or still has to finish it. With
// programMissing it asks that of the Workers that cannot, until their program is back.
func (a *agentHarness) othersStand(workerID string, programMissing bool) bool {
	for id := range a.checks {
		if c := a.check(id); id != workerID && c.programMissing == programMissing && c.status != "failed" {
			return true
		}
	}
	return false
}

// agentRecheckDelays are the pauses before each automatic check of a confirmed
// agent whose check failed for a reason that can pass, such as a timeout or a
// rate limit. They cover about seven hours, longer than a five-hour usage
// limit; after the last one an operator must test the agent.
var agentRecheckDelays = []time.Duration{
	30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute,
	time.Hour, time.Hour, time.Hour, time.Hour, time.Hour, time.Hour,
}

// passingFailureReasons are the check failures that can end by themselves. A
// missing or rejected credential, an unknown provider or a missing model needs
// a person, and so does a failure without a reason.
var passingFailureReasons = map[string]bool{harness.ReasonTimeout: true, harness.ReasonProviderUnreachable: true, harness.ReasonQuotaExhausted: true, harness.ReasonUnknown: true}

// recheckPlan is when a failed check runs again by itself.
type recheckPlan struct {
	// failures counts failed checks since the last pass, and next is when the
	// next automatic check starts; zero means none is due.
	failures int
	next     time.Time
}

// failed counts a failed check and reports whether another one follows by itself.
func (p *recheckPlan) failed(reason string, now time.Time) bool {
	p.next = time.Time{}
	if !passingFailureReasons[reason] || p.failures >= len(agentRecheckDelays) {
		return false
	}
	p.next = now.Add(agentRecheckDelays[p.failures])
	p.failures++
	return true
}

func (p recheckPlan) due(now time.Time) bool { return !p.next.IsZero() && !now.Before(p.next) }

// standsConfirmed reports whether the operator's confirmation still holds. It
// does while a confirmed agent is being checked again, although it runs no work then.
func (a *agentHarness) standsConfirmed() bool { return a.settings.Confirmed || a.reconfirm }

type harnessState struct {
	mu sync.Mutex
	// agents is keyed by agent name. The empty name is the agent of a Worker
	// that predates named agents.
	agents map[string]*agentHarness
	// names holds what the admin calls each agent, by agent name. It is apart from agents, so that a name stays while
	// its Worker is away.
	names map[string]agentName
	// removed holds the agents an admin removed, by agent name.
	removed map[string]removedAgent
	// legacy marks the "" entry as not yet matched to a named agent. The first
	// Worker report decides whether it becomes that agent or is dropped.
	legacy bool
	// contact is the last accepted Worker report of any settings revision; it feeds only helper_checked_at.
	contact time.Time
	// isolation holds what each Worker said about itself, by worker ID.
	isolation map[string]workerIsolation
	// compute holds what the Controller keeps about each computer itself, by worker ID.
	compute map[string]computeRecord
	// keyStore is nil when this server cannot store API keys.
	keyStore *modelKeyStore
	keys     map[string]modelKey
	// validation is the last number that was given to a check.
	validation uint64
}

// workerIsolation is one Worker's last report of where each agent it names
// runs. An empty mode means the Worker did not say.
type workerIsolation struct {
	seen time.Time
	// Only a matching report from the current boot sets agreed.
	boot, previousBoot string
	agreed             time.Time
	agents             map[string]string
	// busy is when the Worker last said that a run goes on. It asks for no other run meanwhile, so seen gets old.
	busy time.Time
	// readyUntil is how long the Worker's last word that it can run counts; zero after it said that it cannot.
	readyUntil time.Time
	// cannotRun is the Worker's last word that it cannot run anything now.
	cannotRun bool
	// sandboxed and folders are what the Worker said when it last asked for a run: that its agents use the sandbox, and
	// that it has the projects folder.
	sandboxed, folders bool
	// ready are the agents the Worker said it can run when it last asked for a run.
	ready []string
	// Reply modes advertised in the last claim.
	replyJobs, projectReplies bool
	ticketSteps               bool
	ticketTasks               bool
	noPublish                 bool
	handIn                    bool
	// offer is what the Worker could run when it last asked. It is nil until it asks.
	offer *workerOffer
	// former are the IDs the Worker had before.
	former []string
	// setups are what the Worker offers, by name. createdAgents says that it can also run the agents an admin made of
	// them, and run without a chosen model.
	setups        map[string]harnessSetup
	createdAgents bool
	moveAgents    bool
	// briefs says that the Worker tells an agent its responsibility and instructions.
	briefs       bool
	deliveryBoot string
	secretCheck  bool
	continuePR   bool
	updatePR     bool
	movePR       bool
	ticketStart  bool
	workingNotes bool
	// noteSources and noteResearch say that it can also use documents and web pages for notes in the database.
	noteSources, noteResearch bool
	// oldNotesImage says that only the Worker's sandbox image keeps it from working on notes in the database.
	oldNotesImage bool
	// oldNotes says that the Worker can work on such notes, but leaves behind what the agent hands in.
	oldNotes bool
}

type workerOffer struct{ agents, projects []string }

// workerIsolationLifetime is how long a silent Worker's report counts. A Worker
// sends no report while it checks agents, which can take several minutes.
const workerIsolationLifetime = 10 * time.Minute

// silent reports whether the Worker may be forgotten.
func (w workerIsolation) silent(now time.Time) bool {
	return now.Sub(w.seen) >= workerIsolationLifetime && now.Sub(w.busy) >= workerIsolationLifetime
}

// maxKeptWorkers bounds what is kept about Workers, because a caller with the shared secret chooses its worker ID.
const maxKeptWorkers = 100

// workerFreshness is how long a Worker's last report lets its agents take work.
const workerFreshness = 15 * time.Second

// filesWorkerLifetime is how long a silent Worker counts as there for the ticket whose files it has. It is shorter, so
// that a person soon reads why the ticket waits.
const filesWorkerLifetime = 2 * time.Minute

// harnessAgentReport is one agent's state in a Worker report.
type harnessAgentReport struct {
	Capabilities    []Capability   `json:"capabilities,omitempty"`
	Name            string         `json:"name"`
	Adapter         string         `json:"adapter"`
	Revision        uint64         `json:"revision"`
	Validation      uint64         `json:"validation"`
	Result          string         `json:"result"`
	Reason          string         `json:"reason,omitempty"`
	Models          []HarnessModel `json:"models,omitempty"`
	APIKeyProviders []string       `json:"api_key_providers,omitempty"`
	// Isolation is where the agent runs; a Worker that predates the field leaves it out.
	Isolation string `json:"isolation,omitempty"`
	// Harness names the setup that an agent made by an admin runs. It is empty for a setup itself.
	Harness string `json:"harness,omitempty"`
	// NeedsModel says that the setup cannot run on its own model.
	NeedsModel bool `json:"needs_model,omitempty"`
}

type harnessReport struct {
	WorkerID string `json:"worker_id"`
	BootID   string `json:"boot_id"`
	// Agents is sent by Workers that run named native agents. The fields
	// below are the single-agent shape, which maps to the agent "".
	Agents     []harnessAgentReport `json:"agents,omitempty"`
	Revision   uint64               `json:"revision"`
	Validation uint64               `json:"validation"`
	Result     string               `json:"result"`
	Reason     string               `json:"reason,omitempty"`
	Models     []HarnessModel       `json:"models,omitempty"`
	// APIKeyProviders lists the providers whose API key the Worker's coding
	// agent can use when the operator saves one in the browser.
	APIKeyProviders []string `json:"api_key_providers,omitempty"`
	// CreatedAgents says that the Worker takes the agents an admin made, and agents without a chosen model.
	CreatedAgents bool `json:"created_agents,omitempty"`
	moveAgents    bool
}

// agentReports returns the report's agents, mapping the single-agent shape to agent "".
func (r harnessReport) agentReports() []harnessAgentReport {
	if len(r.Agents) > 0 {
		return r.Agents
	}
	return []harnessAgentReport{{Revision: r.Revision, Validation: r.Validation, Result: r.Result, Reason: r.Reason, Models: r.Models, APIKeyProviders: r.APIKeyProviders}}
}

// harnessAgentView is one agent as the settings page shows it.
type harnessAgentView struct {
	Name            string              `json:"name"`
	Label           string              `json:"label"`
	Initials        string              `json:"initials,omitempty"`
	Program         string              `json:"program,omitempty"`
	Role            string              `json:"role,omitempty"`
	Adapter         string              `json:"adapter"`
	Ready           bool                `json:"ready"`
	Settings        harnessSettingsView `json:"settings"`
	WorkerModels    []HarnessModel      `json:"worker_models"`
	APIKeyProviders []string            `json:"api_key_providers"`
	// SignedIn says that a connected Worker has its own login for this agent, so it needs no API key here.
	SignedIn bool `json:"signed_in"`
	// Worker and Harness are the computer and setup of an agent that an admin made.
	Worker  string `json:"worker,omitempty"`
	Harness string `json:"harness,omitempty"`
	// ProfileRevision guards the name, responsibility and instructions; see agentName.revision.
	ProfileRevision string `json:"profile_revision"`
}

// harnessFile is the persisted choice. Agents holds every agent; the flat
// fields mirror the first agent and are read only from files that predate agents.
type harnessFile struct {
	Agents    map[string]harnessFileAgent `json:"agents"`
	Revision  uint64                      `json:"revision"`
	Provider  string                      `json:"provider"`
	Model     string                      `json:"model"`
	Confirmed bool                        `json:"confirmed"`
	// Names is read apart, so that a bad name never makes the choices unreadable.
	Names json.RawMessage `json:"names,omitempty"`
	// Records holds the agents that Agents cannot: a Controller from before records refuses an agent without a model.
	Records json.RawMessage `json:"agent_records,omitempty"`
	// Compute holds the computers an admin named or paused, by worker ID.
	Compute json.RawMessage `json:"compute,omitempty"`
}

type harnessFileAgent struct {
	Revision  uint64 `json:"revision"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	Confirmed bool   `json:"confirmed"`
	// InUse is the confirmed choice that works while this one does not.
	InUse *harnessFileChoice `json:"in_use,omitempty"`
}

var harnessFailureReasons = map[string]bool{"unknown_provider": true, "credentials_unavailable": true, "authentication_rejected": true, "model_unavailable": true, "provider_unreachable": true, "quota_exhausted": true, "timeout": true, "unknown": true}
var harnessResults = map[string]bool{"idle": true, "passed": true, "failed": true, "execution_failed": true}

// ValidHarnessChoice reports whether id is a bounded provider or model ID, not a URL or command.
func ValidHarnessChoice(id string) bool { return harness.ValidChoice(id) }

// validAgentName accepts the empty legacy name or a bounded profile name.
func validAgentName(name string) bool {
	return name == "" || agentNamePattern.MatchString(name)
}

// HarnessAgentLabel returns the fixed display name for an adapter.
func HarnessAgentLabel(adapter string) string {
	if label, ok := harnessAgentLabels[adapter]; ok {
		return label
	}
	return "Coding agent"
}

func validHarnessFields(reason string, models []HarnessModel, keyProviders []string) bool {
	if reason != "" && !harnessFailureReasons[reason] {
		return false
	}
	if len(models) > maxHarnessModels || len(keyProviders) > maxHarnessModels {
		return false
	}
	for _, provider := range keyProviders {
		if !ValidHarnessChoice(provider) {
			return false
		}
	}
	for _, model := range models {
		if !ValidHarnessChoice(model.Provider) || !ValidHarnessChoice(model.Model) {
			return false
		}
	}
	return true
}

func validReportedIsolation(mode string) bool {
	return mode == "" || mode == restjobs.IsolationSandbox || mode == restjobs.IsolationProcess
}

func validHarnessReport(report harnessReport) bool {
	if len(report.Agents) == 0 {
		return harnessResults[report.Result] && validHarnessFields(report.Reason, report.Models, report.APIKeyProviders)
	}
	setups := 0
	seen := make(map[string]bool, len(report.Agents))
	for _, agent := range report.Agents {
		_, known := harnessAgentLabels[agent.Adapter]
		reason := agent.Reason
		if agent.Result == "idle" && reason == harness.ReasonProgramMissing {
			reason = ""
		}
		if !validCapabilities(agent) || agent.Name == "" || !validAgentName(agent.Name) || seen[agent.Name] || !known || !harnessResults[agent.Result] || !validHarnessFields(reason, agent.Models, agent.APIKeyProviders) || !validReportedIsolation(agent.Isolation) || agent.Harness != "" && !agentNamePattern.MatchString(agent.Harness) {
			return false
		}
		seen[agent.Name] = true
		if agent.Harness == "" {
			setups++
		}
	}
	return setups <= maxHarnessAgents && len(report.Agents)-setups <= maxCreatedAgents
}

// sortAgentNames orders agents by preference, then by name.
func sortAgentNames(names []string) {
	rank := func(name string) int {
		for i, preferred := range agentPreference {
			if name == preferred {
				return i
			}
		}
		return len(agentPreference)
	}
	sort.Slice(names, func(i, j int) bool {
		ri, rj := rank(names[i]), rank(names[j])
		if ri != rj {
			return ri < rj
		}
		return names[i] < names[j]
	})
}

// visibleAgentsLocked lists the agents the Workers reported and those an admin made; before any report, the loaded ones.
func (h *Handler) visibleAgentsLocked() []string {
	var names []string
	for name, agent := range h.harness.agents {
		if agent.present {
			names = append(names, name)
		}
	}
	reported := len(names) > 0
	for name, agent := range h.harness.agents {
		if !agent.present && (!reported || agent.created.worker != "") {
			names = append(names, name)
		}
	}
	sortAgentNames(names)
	return names
}

func (h *Handler) loadHarnessSettings() error {
	if h.config.HarnessSettingsFile == "" {
		return nil
	}
	data, err := os.ReadFile(h.config.HarnessSettingsFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("harness settings unavailable")
	}
	var file harnessFile
	if len(data) > maxHarnessFileBytes || json.Unmarshal(data, &file) != nil {
		return errors.New("invalid harness settings")
	}
	records, err := decodeAgentRecords(file.Records)
	if err != nil {
		return err
	}
	entries := file.Agents
	if entries == nil {
		entries = map[string]harnessFileAgent{"": {Revision: file.Revision, Provider: file.Provider, Model: file.Model, Confirmed: file.Confirmed}}
	}
	for name, entry := range entries {
		if !validAgentName(name) || entry.Revision == 0 || !ValidHarnessChoice(entry.Provider) || !ValidHarnessChoice(entry.Model) {
			return errors.New("invalid harness settings")
		}
	}
	if err := h.loadComputeLocked(file.Compute); err != nil {
		return err
	}
	h.harness.names = readAgentNames(file.Names)
	if h.harness.agents == nil {
		h.harness.agents = map[string]*agentHarness{}
	}
	// The "" entry stays pending until a named Worker report adopts or drops it.
	_, pending := entries[""]
	h.harness.legacy = pending
	for name, entry := range entries {
		agent := &agentHarness{settings: HarnessSettings{Revision: entry.Revision, Provider: entry.Provider, Model: entry.Model, Status: "unvalidated"}}
		h.harness.agents[name] = agent
		if entry.Confirmed {
			h.startRevalidationLocked(agent)
		}
		if err := h.loadInUseLocked(agent, entry.InUse); err != nil {
			return err
		}
	}
	return h.loadAgentRecordsLocked(records)
}

// agentReadyLocked reports whether one agent may run work now, with its choice in use.
func (h *Handler) agentReadyLocked(agent *agentHarness) bool {
	agent = agent.current()
	if h.needsWorkerUpdateLocked(agent) {
		return false
	}
	if agent.settings.Revision == 0 {
		if h.config.HarnessSettingsFile != "" {
			return false
		}
		for _, c := range agent.checks {
			if !c.programMissing {
				return true
			}
		}
		return len(agent.checks) == 0
	}
	return agent.settings.Confirmed && h.checkedLocked(agent)
}

// checkedLocked reports whether a connected Worker passed the current check of this choice.
func (h *Handler) checkedLocked(agent *agentHarness) bool {
	for id := range agent.checks {
		if h.checkedOnLocked(id, agent) {
			return true
		}
	}
	return false
}

func (h *Handler) checkedOnLocked(workerID string, agent *agentHarness) bool {
	c := agent.check(workerID)
	return c != nil && !c.programMissing && c.status == "passed" && agent.settings.Status == "passed" && h.now().Sub(h.harness.isolation[workerID].agreed) < workerFreshness
}

// harnessReady reports whether any agent may run work. Without a configured agent, only a server with no settings file is ready.
func (h *Handler) harnessReady() bool {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	names := h.visibleAgentsLocked()
	if len(names) == 0 {
		return h.config.HarnessSettingsFile == ""
	}
	for _, name := range names {
		if h.agentReadyLocked(h.harness.agents[name]) {
			return true
		}
	}
	return false
}

// readyOnLocked checks the choice in use on this Worker, not a check passed elsewhere.
func (h *Handler) readyOnLocked(workerID string, agent *agentHarness) bool {
	if c := agent.checks[workerID]; c != nil && c.programMissing {
		return false
	}
	if h.needsWorkerUpdateLocked(agent) {
		return false
	}
	if agent.settings.Revision == 0 {
		return h.config.HarnessSettingsFile == ""
	}
	return agent.settings.Confirmed && h.checkedOnLocked(workerID, agent)
}

// claimableHarnessSelectionsLocked lists every agent that both the Controller
// and the claiming Worker report ready, in default order. The first entry runs
// Jobs that name no agent; a Job that names an agent runs only on its entry.
// A configured agent counts only when its choice in use passed its check on this Worker.
func (h *Handler) claimableHarnessSelectionsLocked(workerID string, workerReady func(string) bool) []restjobs.HarnessSelection {
	var selections []restjobs.HarnessSelection
	for _, name := range h.visibleAgentsLocked() {
		agent := h.harness.agents[name].current()
		if agent.moved != 0 && agent.created.worker != workerID {
			continue
		}
		if workerReady(name) && h.readyOnLocked(workerID, agent) {
			s := agent.settings
			if s.Revision != 0 {
				s.Validation = agent.check(workerID).validation
			}
			provider := workerKeyProvider(workerID, agent, s)
			selections = append(selections, restjobs.HarnessSelection{Agent: name, KeyProvider: provider, Setup: agent.created.harness, SessionRevision: agent.moved, Revision: s.Revision, Provider: s.Provider, Model: s.Model, Validation: s.Validation})
		}
	}
	return selections
}

// agentStatus includes only safe labels, the model that runs its work, where the agent runs, and readiness.
type agentStatus struct {
	supportsReply bool
	ServiceLabel  string
	Label         string
	Initials      string
	Program       string
	Role          string
	DefaultLabel  string
	Model         string
	Isolation     string
	Ready         bool
	// Returning is true while an operator-confirmed agent is only being checked again.
	Returning bool
	// Removed is an agent that is known only for its label in history.
	Removed bool
}

// agentStatuses maps each named agent the Controller knows, also a removed one, to its current status.
func (h *Handler) agentStatuses() map[string]agentStatus {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	statuses := make(map[string]agentStatus, len(h.harness.agents)+len(h.harness.removed))
	for name, removed := range h.harness.removed {
		statuses[name] = agentStatus{Label: removed.label, Program: agentProgram(removed.adapter), Removed: true}
	}
	for name, agent := range h.harness.agents {
		if name == "" {
			continue
		}
		current := agent.current()
		model := current.settings.Model
		if current.settings.Status == "failed" {
			model = ""
		}
		statuses[name] = agentStatus{
			Label: h.agentLabelLocked(name), Initials: h.harness.names[name].Initials, Role: h.harness.names[name].Role, Program: agentProgram(agent.adapter), DefaultLabel: h.agentDefaultLabelLocked(name), ServiceLabel: serviceLabel(current.settings.Provider), Model: model, Isolation: h.isolationLocked(name), Ready: h.agentReadyLocked(agent), Returning: current.standsConfirmed(),
			supportsReply: agent.present && h.workerRepliesLocked(name, current),
		}
	}
	return statuses
}

// Workers may offer different programs under the same agent name.
func (h *Handler) canReplyLocked(workerID, name string, text, project bool) bool {
	if project || !text {
		return project
	}
	if agent := h.harness.agents[name]; agent != nil && agent.created.worker != "" {
		if agent.created.worker != workerID {
			return false
		}
		name = agent.created.harness
	}
	return harness.SupportsTextOnly(h.harness.isolation[workerID].setups[name].adapter)
}

func (h *Handler) workerRepliesLocked(name string, current *agentHarness) bool {
	for id, worker := range h.harness.isolation {
		if worker.silent(h.now()) || worker.cannotRun || h.harness.compute[id].paused || !h.readyOnLocked(id, current) {
			continue
		}
		// Before a first claim, an older Worker's harness report alone identifies its text-only agents.
		reportOnly := worker.offer == nil && worker.ready == nil
		if !reportOnly && !slices.Contains(worker.ready, name) {
			continue
		}
		if h.canReplyLocked(id, name, reportOnly || worker.replyJobs, worker.projectReplies) {
			return true
		}
	}
	return false
}

// recordWorkerLocked keeps where one Worker runs its agents and which setups it offers. It reports false when there are
// too many Workers.
func (h *Handler) recordWorkerLocked(report harnessReport, reports []harnessAgentReport, now time.Time) bool {
	agents, setups := make(map[string]string, len(reports)), map[string]harnessSetup{}
	for _, r := range reports {
		agents[r.Name] = r.Isolation
		if r.Name != "" && r.Harness == "" {
			setup := harnessSetup{adapter: r.Adapter, needsModel: r.NeedsModel}
			if len(r.Capabilities) != 0 {
				setup.capabilities = &capabilityReport{Items: r.Capabilities, ReportedAt: now}
			}
			setups[r.Name] = setup
		}
	}
	return h.keepWorkerLocked(report.WorkerID, func(worker *workerIsolation) {
		if worker.silent(now) {
			// It is back after a long time, so only its boot still says something: whether it restarted meanwhile.
			*worker = workerIsolation{boot: worker.boot, readyUntil: worker.readyUntil, cannotRun: worker.cannotRun}
		}
		worker.moveAgents = report.moveAgents
		worker.seen, worker.agents, worker.setups, worker.createdAgents = now, agents, setups, report.CreatedAgents
	})
}

// keepWorkerLocked changes what is known about one Worker, and forgets the others that went silent. When too many are
// left, a new Worker is not taken in, whatever it says, and the answer is false: it must never push out a live one.
func (h *Handler) keepWorkerLocked(workerID string, change func(*workerIsolation)) bool {
	for id, worker := range h.harness.isolation {
		if id != workerID && worker.silent(h.now()) {
			h.forgetWorkerLocked(id)
		}
	}
	worker, known := h.harness.isolation[workerID]
	if !known && len(h.harness.isolation) >= maxKeptWorkers {
		return false
	}
	if h.harness.isolation == nil {
		h.harness.isolation = map[string]workerIsolation{}
	}
	change(&worker)
	h.harness.isolation[workerID] = worker
	h.noteComputeLocked(workerID)
	return true
}

// recordSandboxedLocked keeps what a Worker says about the sandbox, the projects folder, its ready agents and its former
// IDs when it asks for a run. It reports false when there are too many Workers.
func (h *Handler) recordSandboxedLocked(workerID string, sandboxed, folders bool, ready []string, former ...string) bool {
	kept := h.keepWorkerLocked(workerID, func(worker *workerIsolation) {
		worker.seen, worker.sandboxed, worker.folders, worker.ready, worker.former = h.now(), sandboxed, folders, ready, former
	})
	if kept {
		h.adoptFormerLocked(workerID, former)
	}
	return kept
}

// signedInLocked reports whether a connected Worker has its own login for the agent. A Worker also names an agent ready
// for a key saved here, and one that does not check logins names every agent but no key provider: neither shows a login.
func (h *Handler) signedInLocked(name string, agent *agentHarness) bool {
	if len(agent.keyProviders) == 0 || slices.ContainsFunc(agent.keyProviders, func(provider string) bool { return h.harness.keys[provider].value != "" }) {
		return false
	}
	for id, worker := range h.harness.isolation {
		if c := agent.checks[id]; c != nil && len(c.keyProviders) == 0 {
			continue
		}
		if h.now().Sub(worker.seen) < workerIsolationLifetime && slices.Contains(worker.ready, name) {
			return true
		}
	}
	return false
}

// recordOfferLocked keeps which agents and projects a Worker could run when it asked for a run.
func (h *Handler) recordOfferLocked(workerID string, selections []restjobs.HarnessSelection, projects []string) {
	offer := &workerOffer{projects: projects}
	for _, selection := range selections {
		offer.agents = append(offer.agents, selection.Agent)
	}
	h.keepWorkerLocked(workerID, func(worker *workerIsolation) { worker.offer = offer })
}

// workerThereLocked says whether a Worker is connected under this ID now.
func (h *Handler) workerThereLocked(id string) bool {
	worker, known := h.harness.isolation[id]
	return known && (h.now().Sub(worker.seen) < filesWorkerLifetime || h.now().Sub(worker.busy) < filesWorkerLifetime)
}

// recordBusy keeps that a Worker's run goes on.
func (h *Handler) recordBusy(workerID string) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	h.keepWorkerLocked(workerID, func(worker *workerIsolation) { worker.busy = h.now() })
}

// filesWorker returns the connected Worker that has the files recorded under id, and whether it is paused. A
// Worker that has the ID now comes before one that had it.
func (h *Handler) filesWorker(id string) (found workerIsolation, paused, there bool) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	return h.filesWorkerLocked(id)
}

func (h *Handler) filesWorkerLocked(id string) (found workerIsolation, paused, there bool) {
	if h.workerThereLocked(id) {
		return h.harness.isolation[id], h.harness.compute[id].paused, true
	}
	for current, worker := range h.harness.isolation {
		if slices.Contains(worker.former, id) && h.workerThereLocked(current) && worker.seen.After(found.seen) {
			found, paused, there = worker, h.harness.compute[current].paused, true
		}
	}
	return found, paused, there
}

// filesWait says why a ticket's next run waits for the computer that has the ticket's files, while others may be there.
// It is empty when any computer can take the run, and when the one with the files can. Ask it only about a run that is
// already open to the person who reads the answer.
func (h *Handler) filesWait(job, agent, project string) string {
	id, err := h.filesOwner(job, project)
	if err != nil || id == "" {
		return ""
	}
	h.harness.mu.Lock()
	var target, source string
	var revision uint64
	if a := h.harness.agents[agent]; a != nil && a.moved != 0 {
		target, revision = a.created.worker, a.moved
		source = cmp.Or(h.harness.compute[id].name, id)
	}
	h.harness.mu.Unlock()
	if pg := h.filesStore(); pg != nil {
		files, err := pg.LocalFiles(job, false, h.reviewDestination(project))
		if files.NeedsStart {
			if worker, _, there := h.filesWorker(cmp.Or(target, id)); there && !worker.ticketStart {
				return restjobs.FailureUpdateWorker.Reason()
			}
		}
		if target != "" {
			if err == restjobs.ErrReviewChanged {
				return restjobs.FailureReviewChanged.Reason()
			}
			if err == nil && files.Worker == "" && target != id {
				if worker, _, there := h.filesWorker(target); there && !worker.movePR {
					return restjobs.FailureUpdateWorker.Reason()
				}
				return ""
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if fresh, err := pg.ConfirmedFreshCopy(ctx, job, target, agent, revision); err == nil && fresh {
				return ""
			}
		}
		if files.Missing {
			return restjobs.FailureNoFiles.Reason()
		}
	}
	if target != "" {
		if targetWorker, _, connected := h.filesWorker(target); target != id && (!connected || !slices.Contains(targetWorker.former, id)) {
			return "Waiting for files on " + source
		}
	}
	worker, paused, there := h.filesWorker(id)
	const place = " on the computer with this ticket's files. This starts when "
	switch offer := worker.offer; {
	case !there:
		return "The computer with this ticket's files is not available right now. This starts when it is back. If it is gone for good, make a new ticket."
	case !worker.sandboxed && h.sandboxOffered() && h.limitedProject(project):
		return "This project's runs need the sandbox, which is not available" + place + "it is."
	case offer == nil:
		return ""
	case agent == "" && len(offer.agents) == 0:
		return "No agent is available" + place + "one is back."
	case agent != "" && !slices.Contains(offer.agents, agent):
		return cmp.Or(agentLabel(agent, h.agentStatuses()), "The agent") + " is not available" + place + "it is back."
	case !slices.Contains(offer.projects, project):
		return "This project is not available" + place + "it is back."
	case paused:
		return computePausedWait
	}
	return ""
}

// sandboxWait says that a queued run waits because its project is limited and no Worker offers the sandbox. A Worker
// that is busy still counts while it reports. It is empty when the project access cannot be read.
func (h *Handler) sandboxWait(project string) string {
	if h.sandboxOffered() || !h.limitedProject(project) {
		return ""
	}
	return "This project's runs need the sandbox, which is not available right now. This starts when it is."
}

func (h *Handler) limitedProject(project string) bool {
	if h.live == nil {
		return false
	}
	// Lists ask this for each queued run, so they share one read.
	access, err := h.recentAccessReader()()
	return err == nil && access.Limited(project)
}

func (h *Handler) sandboxOffered() bool {
	_, sandboxed := h.workerSandboxes()
	return sandboxed > 0
}

// workerSandboxes counts the connected Workers, and those whose agents run in the sandbox.
func (h *Handler) workerSandboxes() (connected, sandboxed int) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for _, worker := range h.harness.isolation {
		if h.now().Sub(worker.seen) >= workerIsolationLifetime {
			continue
		}
		connected++
		if worker.sandboxed {
			sandboxed++
		}
	}
	return connected, sandboxed
}

// folderWorkers lists the connected Workers that say they have the projects folder.
func (h *Handler) folderWorkers() (workers []string) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for id, worker := range h.harness.isolation {
		if worker.folders && h.now().Sub(worker.seen) < workerIsolationLifetime {
			workers = append(workers, id)
		}
	}
	return workers
}

// placeWait says why no computer takes a queued run now, although its agent is ready. read gives what the run asks for,
// as far as the person may see it. It is called only for notes in the database, and nil leaves that out.
func (h *Handler) placeWait(job, agent, project string, read func() (restjobs.Snapshot, error)) string {
	switch h.refuseInDatabase(context.Background(), project) {
	case errNotebookMoving:
		return "These notes are being moved. The ticket will start after the move."
	case errNotebookNotAvailable:
		limited, sandbox := h.limitedProject(project), h.sandboxWait(project)
		var sources, research bool
		if read != nil {
			if run, err := read(); err == nil {
				sources, research = len(run.Request.Sources) > 0, run.Request.WebResearch
			}
		}
		h.harness.mu.Lock()
		defer h.harness.mu.Unlock()
		paused, image, old, oldSources, noResearch := false, false, false, false, false
		for id, w := range h.harness.isolation {
			if !h.workerThereLocked(id) || w.offer == nil || limited && !w.sandboxed || len(w.offer.agents) == 0 || agent != "" && !slices.Contains(w.offer.agents, agent) {
				continue
			}
			if !w.workingNotes {
				image, old = image || w.oldNotesImage, old || w.oldNotes
				continue
			}
			if sources && !w.noteSources {
				oldSources = true
				continue
			}
			if research && !w.noteResearch {
				noResearch = true
				continue
			}
			if !h.harness.compute[id].paused {
				return ""
			}
			paused = true
		}
		if paused {
			return computePausedWait
		}
		if oldSources {
			return "Update Factory's helper to use documents with these notes."
		}
		if noResearch {
			return "Waiting for a helper that can search the web."
		}
		if old {
			return "Update Factory's helper to work on these notes."
		}
		if image {
			return "Update the sandbox image for Factory's helper to work on these notes."
		}
		return cmp.Or(sandbox, "Waiting for a helper that can work on these notes.")
	}
	return cmp.Or(h.filesWait(job, agent, project), h.sandboxWait(project), h.pausedWait(agent, project))
}

// noteResearchOffered says whether a connected Worker can search the web for a ticket on these database notes.
func (h *Handler) noteResearchOffered(project string) bool {
	limited := h.limitedProject(project)
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for id, w := range h.harness.isolation {
		if w.noteResearch && (!limited || w.sandboxed) && h.workerThereLocked(id) {
			return true
		}
	}
	return false
}

func (h *Handler) noPublishWait(agent string) string {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	for id, w := range h.harness.isolation {
		if w.noPublish && h.workerThereLocked(id) && w.offer != nil && (agent == "" || slices.Contains(w.offer.agents, agent)) {
			return ""
		}
	}
	return "Waiting for a computer that can work without publishing."
}

// waitingRun adds placeWait to what waitingFor said about a run.
func (h *Handler) waitingRun(job restjobs.Snapshot, waiting string) string {
	if waiting != "" || job.Status != restjobs.StatusQueued || job.CancellationRequested {
		return waiting
	}
	if job.Request.NoPublish {
		if reason := h.noPublishWait(job.Request.Agent); reason != "" {
			return reason
		}
	}
	return h.placeWait(job.ID, job.Request.Agent, job.Request.Repository, func() (restjobs.Snapshot, error) { return job, nil })
}

// isolationLocked returns where the named agent runs, or "" when no Worker
// says or the Workers that run it do not all say the same.
func (h *Handler) isolationLocked(name string) string {
	mode, found := "", false
	for _, worker := range h.harness.isolation {
		reported, ok := worker.agents[name]
		if !ok || h.now().Sub(worker.seen) >= workerIsolationLifetime {
			continue
		}
		if found && reported != mode {
			return ""
		}
		mode, found = reported, true
	}
	return mode
}

// agentChoiceError explains why the Controller cannot take a named agent, or returns "" when it can.
// Automatic (the empty name) is always accepted. A Job that names an agent the Controller does not
// know would queue forever, so it is refused at the boundary instead.
func (h *Handler) agentChoiceError(name string) string {
	if name == "" {
		return ""
	}
	statuses := h.agentStatuses()
	status, known := statuses[name]
	if known && !status.Removed {
		return ""
	}
	names := make([]string, 0, len(statuses))
	for other, status := range statuses {
		if !status.Removed {
			names = append(names, other)
		}
	}
	sortAgentNames(names)
	if known {
		return status.Label + " was removed. Choose another agent."
	}
	if len(names) == 0 {
		return "This server can't choose an agent; leave it as Any agent."
	}
	return fmt.Sprintf("Unknown agent %q. Choose one of: %s.", name, strings.Join(names, ", "))
}

func serviceLabel(provider string) string {
	switch provider {
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	case "openrouter":
		return "OpenRouter"
	case "google":
		return "Google"
	default:
		return ""
	}
}

// AgentChoice is one named agent, as every signed-in person sees it. It carries
// no keys, Worker identity, or reason an agent is not ready. ServiceLabel, Model
// and Isolation are left out when they are not known. Model never names a failed choice.
type AgentChoice struct {
	supportsReply bool
	ServiceLabel  string `json:"service_label,omitempty"`
	Name          string `json:"name"`
	Label         string `json:"label"`
	// Initials are the admin's; without them the browser makes some from the label.
	Initials string `json:"initials,omitempty"`
	// Program is the coding agent's own name, such as Claude Code.
	Program string `json:"program,omitempty"`
	// Role is the agent's responsibility in one line. Its instructions are longer and have their own read.
	Role string `json:"role,omitempty"`
	// DefaultLabel is the label without the admin's name, which is not the program when several agents run it.
	DefaultLabel string `json:"default_label,omitempty"`
	Ready        bool   `json:"ready"`
	Model        string `json:"model,omitempty"`
	Isolation    string `json:"isolation,omitempty"`
}

// AgentChoices lists the named agents in default order for the request forms.
func (h *Handler) AgentChoices() []AgentChoice {
	statuses := h.agentStatuses()
	names := make([]string, 0, len(statuses))
	for name, status := range statuses {
		if !status.Removed {
			names = append(names, name)
		}
	}
	sortAgentNames(names)
	choices := make([]AgentChoice, 0, len(names))
	for _, name := range names {
		s := statuses[name]
		choices = append(choices, AgentChoice{Name: name, ServiceLabel: s.ServiceLabel, Label: s.Label, Initials: s.Initials, Program: s.Program, Role: s.Role, DefaultLabel: s.DefaultLabel, Ready: s.Ready, Model: s.Model, Isolation: s.Isolation, supportsReply: s.supportsReply})
	}
	return choices
}

// nextValidationLocked returns a number that no Worker was asked for yet, for this or any other choice, so that no old
// result can answer it.
func (h *Handler) nextValidationLocked(agent *agentHarness) uint64 {
	last := max(agent.settings.Validation, h.harness.validation)
	for id := range agent.checks {
		last = max(last, agent.check(id).validation)
	}
	h.harness.validation = max(uint64(h.now().UnixMilli()), last+1)
	return h.harness.validation
}

// startRevalidationLocked asks the Workers to check a previously confirmed
// choice again; it takes no new work until it passes.
func (h *Handler) startRevalidationLocked(agent *agentHarness) {
	agent.reconfirm = true
	h.startCheckLocked(agent)
}

// A new key invalidates an old result, but must not confirm a trial the admin never put to use.
func (h *Handler) recheckSharedKeyLocked(changed *agentHarness, provider string) {
	for _, agent := range h.harness.agents {
		if agent == changed || !slices.Contains(agent.keyProviders, provider) {
			continue
		}
		for _, choice := range agent.choices() {
			if choice.settings.Validation == 0 || keyProvider(choice.adapter, choice.settings) != provider {
				continue
			}
			choice.reconfirm = choice.standsConfirmed()
			choice.useOncePassed = false
			choice.recheck = recheckPlan{}
			h.startCheckLocked(choice)
		}
	}
}

func (h *Handler) startCheckLocked(agent *agentHarness) {
	s := &agent.settings
	s.Validation = h.nextValidationLocked(agent)
	s.Status = "pending"
	s.Confirmed = false
	s.CheckedAt = nil
	s.FailureReason = ""
	agent.validationStarted = h.now()
	agent.recheck.next = time.Time{}
}

func (h *Handler) confirmHarness(agentName string, revision, validation uint64) bool {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	agent, ok := h.harness.agents[agentName]
	if !ok {
		return false
	}
	s := &agent.settings
	if s.Revision != revision || s.Validation != validation || !h.checkedLocked(agent) {
		return false
	}
	s.Confirmed, agent.inUse = true, nil
	return true
}

// adoptLegacyAgentLocked moves the "" settings to the named agent they belong to.
// It stays pending while the Worker reports only the single-agent shape, which
// a Worker running named agents never sends, so the settings survive until one arrives.
func (h *Handler) adoptLegacyAgentLocked(reports []harnessAgentReport) {
	if !h.harness.legacy {
		return
	}
	named := false
	for _, report := range reports {
		named = named || report.Name != ""
	}
	if !named {
		return
	}
	h.harness.legacy = false
	legacy, ok := h.harness.agents[""]
	if !ok {
		return
	}
	delete(h.harness.agents, "")
	target := ""
	if len(reports) == 1 {
		target = reports[0].Name
	} else {
		var matches []string
		for _, report := range reports {
			for _, model := range report.Models {
				if model.Provider == legacy.settings.Provider && model.Model == legacy.settings.Model {
					matches = append(matches, report.Name)
					break
				}
			}
		}
		if len(matches) == 1 {
			target = matches[0]
		}
	}
	if target == "" {
		log.Printf("harness: settings stored without an agent name match no reported agent, so they were dropped")
	} else if _, exists := h.harness.agents[target]; exists {
		log.Printf("harness: settings stored without an agent name were dropped because agent %q already has settings", target)
	} else {
		h.harness.agents[target] = legacy
	}
	// Persist the adoption, so a restart does not bring the unnamed entry back.
	if err := h.saveHarnessLocked(); err != nil {
		log.Printf("harness: could not save adopted agent settings: %v", err)
	}
}

// agentLocked returns the named agent, creating its entry when a report first names it.
func (h *Handler) agentLocked(name string) *agentHarness {
	if h.harness.agents == nil {
		h.harness.agents = map[string]*agentHarness{}
	}
	agent, ok := h.harness.agents[name]
	if !ok {
		agent = &agentHarness{}
		h.harness.agents[name] = agent
	}
	return agent
}

// applyHarnessReport takes in a Worker's report. It reports false, and changes nothing, when there are too many Workers.
func (h *Handler) applyHarnessReport(report harnessReport) bool {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	// A final report from the previous process can arrive during its replacement's check.
	if previous := h.harness.isolation[report.WorkerID].previousBoot; previous != "" && previous == report.BootID {
		return true
	}
	reports := report.agentReports()
	now := h.now()
	if !h.recordWorkerLocked(report, reports, now) {
		return false
	}
	reports = h.knownReportsLocked(report.WorkerID, reports)
	h.adoptLegacyAgentLocked(reports)
	h.recordOffersLocked(report.WorkerID, reports)
	worker := h.harness.isolation[report.WorkerID]
	bootChanged := worker.boot != "" && worker.boot != report.BootID
	if bootChanged {
		worker.previousBoot, worker.boot, worker.agreed = worker.boot, report.BootID, time.Time{}
	}
	for _, r := range reports {
		agent := h.harness.agents[r.Name]
		choices := agent.choices()
		if bootChanged {
			// A fresh process can report revision zero for every saved agent. Reset both choices even without a match.
			for _, choice := range choices {
				h.applyWorkerRestartLocked(report.WorkerID, choice)
			}
			continue
		}
		// A late result of an older choice or check changes nothing.
		answered := slices.DeleteFunc(slices.Clone(choices), func(choice *agentHarness) bool { return !choice.answeredBy(report.WorkerID, r) })
		if len(answered) == 0 {
			continue
		}
		worker.boot, worker.agreed = report.BootID, now
		for _, choice := range answered {
			h.applyWorkerResultLocked(report.WorkerID, choice, r, now)
		}
		if agent.inUse != nil && !agent.inUse.standsConfirmed() {
			// It failed for good, and that is saved. Only the newest choice is left, and it waits for its test.
			agent.inUse = nil
		}
	}
	h.harness.isolation[report.WorkerID] = worker
	// Every accepted report is contact for the helper line only; readiness keeps requiring agreement through agreed.
	h.harness.contact = now
	return true
}

// recordOffersLocked keeps which agents a Worker offers. An agent is present, and lists its models and key providers,
// for as long as any connected Worker offers it.
func (h *Handler) recordOffersLocked(workerID string, reports []harnessAgentReport) {
	named := make(map[string]bool, len(reports))
	for _, r := range reports {
		named[r.Name] = true
		agent := h.agentLocked(r.Name)
		if r.Adapter != "" {
			agent.adapter = r.Adapter
		}
		for _, choice := range agent.choices() {
			h.recordOfferedLocked(workerID, choice, agent.adapter, r)
		}
	}
	for name, agent := range h.harness.agents {
		if !named[name] {
			agent.forgetWorker(workerID)
		}
		agent.present = len(agent.checks) > 0
		if !agent.present {
			// An agent that no Worker offers is dropped when it was never configured, so the map stays bounded.
			if agent.settings.Revision == 0 && !h.harness.legacy {
				delete(h.harness.agents, name)
			}
			continue
		}
		agent.models, agent.keyProviders = nil, nil
		for _, id := range slices.Sorted(maps.Keys(agent.checks)) {
			agent.models = appendMissing(agent.models, agent.checks[id].models)
			agent.keyProviders = appendMissing(agent.keyProviders, agent.checks[id].keyProviders)
		}
	}
}

// recordOfferedLocked keeps for one choice of an agent that a Worker offers the agent. A Worker that is new to it has it
// to check.
func (h *Handler) recordOfferedLocked(workerID string, choice *agentHarness, adapter string, r harnessAgentReport) {
	choice.adapter = adapter
	if choice.checks == nil {
		choice.checks = map[string]*workerCheck{}
	}
	if choice.checks[workerID] == nil {
		choice.checks[workerID] = &workerCheck{}
		if choice.workerLeft {
			choice.workerLeft = false
			if choice.settings.Status == "failed" {
				h.startRevalidationLocked(choice)
			}
		}
	}
	c := choice.check(workerID)
	missing := r.Reason == harness.ReasonProgramMissing
	if c.programMissing && !missing && choice.settings.Status == "failed" && c.status != "failed" {
		// The others failed while this Worker had no say.
		choice.workerLeft = false
		h.startCheckLocked(choice)
	}
	// A Worker that comes back with its failure can be the only one left to ask.
	settle := missing && !c.programMissing || !missing && c.programMissing && c.status == "failed"
	c.programMissing = missing
	if settle {
		h.settleWithoutLocked(workerID, choice)
	}
	c.models, c.keyProviders, c.needsModel = r.Models, r.APIKeyProviders, r.NeedsModel
}

// settleWithoutLocked fails a choice when this Worker cannot pass it and every one that can run it has failed. They
// may report only the choice in use by now, so their stored results decide.
func (h *Handler) settleWithoutLocked(workerID string, choice *agentHarness) {
	if s := choice.settings.Status; s != "pending" && s != "passed" || choice.othersStand(workerID, false) {
		return
	}
	for _, id := range slices.Sorted(maps.Keys(choice.checks)) {
		if c := choice.check(id); c.status == "failed" && !c.programMissing {
			choice.workerLeft = true
			choice.recheck.failures = max(choice.recheck.failures, c.recheck.failures)
			h.failAgentLocked(choice, c.reason, h.now())
			return
		}
	}
}

// forgetWorker drops what a Worker that is gone, or no longer offers the agent, said about it.
func (a *agentHarness) forgetWorker(workerID string) {
	for _, choice := range a.choices() {
		delete(choice.checks, workerID)
	}
}

func appendMissing[T comparable](list, more []T) []T {
	for _, item := range more {
		if !slices.Contains(list, item) {
			list = append(list, item)
		}
	}
	return list
}

// aloneOn reports whether this Worker's word is the choice's own, because no other Worker stands.
func (a *agentHarness) aloneOn(workerID string) bool {
	s := a.settings.Status
	return s != "passed" && s != "pending" || !a.othersStand(workerID, false)
}

// applyWorkerRestartLocked has a choice checked again on a Worker whose process is new.
func (h *Handler) applyWorkerRestartLocked(workerID string, agent *agentHarness) {
	c := agent.check(workerID)
	if c == nil {
		return
	}
	alone := agent.aloneOn(workerID)
	// The new process has checked nothing yet, so it answers the agent's own number.
	c.status = ""
	if alone {
		h.resetAgentForBootLocked(agent)
	}
}

// applyWorkerResultLocked keeps what one Worker says about one choice of an agent. While another Worker passed or still checks, a
// restart or a failure on this Worker is only its own: it checks again alone and takes no work of this agent meanwhile.
// When no other stands, also because the others went away later, its word is the agent's, as with one Worker.
func (h *Handler) applyWorkerResultLocked(workerID string, agent *agentHarness, r harnessAgentReport, now time.Time) {
	c, s := agent.check(workerID), &agent.settings
	alone := agent.aloneOn(workerID)
	switch r.Result {
	case "passed":
		if c.status == "pending" {
			c.status, c.recheck = "passed", recheckPlan{}
		}
		if c.status == "passed" {
			h.applyAgentResultLocked(agent, r, now)
		}
		return
	case "failed":
		if alone && s.Status != "failed" && (c.status == "failed" || agent.othersStand(workerID, true)) {
			agent.workerLeft = true
		}
		if c.status != "failed" {
			c.status, c.reason = "failed", r.Reason
			if !alone {
				c.recheck.failed(r.Reason, now)
			}
		}
		if alone {
			// The checks it already repeated on its own count, so that they do not start over.
			agent.recheck.failures = max(agent.recheck.failures, c.recheck.failures)
		}
	}
	switch {
	case alone:
		h.applyAgentResultLocked(agent, r, now)
	case r.Result == "execution_failed" && c.status == "passed", s.Status == "passed" && c.status == "failed" && c.recheck.due(now):
		// A number of its own asks only this Worker for a new check.
		c.validation, c.status, c.recheck.next = h.nextValidationLocked(agent), "pending", time.Time{}
	}
}

// resetAgentForBootLocked re-checks an agent after a new Worker boot, restoring a confirmation that was held.
func (h *Handler) resetAgentForBootLocked(agent *agentHarness) {
	wasConfirmed := agent.standsConfirmed() || agent.usedOncePassed()
	agent.settings.Confirmed = false
	agent.settings.Status = "unvalidated"
	agent.settings.CheckedAt = nil
	agent.settings.FailureReason = ""
	agent.reconfirm, agent.useOncePassed = false, false
	if wasConfirmed {
		h.startRevalidationLocked(agent)
	}
}

func (h *Handler) applyAgentResultLocked(agent *agentHarness, r harnessAgentReport, now time.Time) {
	s := &agent.settings
	if s.Status == "failed" {
		// The Worker repeats its last result; only a due retry changes a failed agent.
		if agent.recheck.due(now) {
			h.startRevalidationLocked(agent)
		}
		return
	}
	switch r.Result {
	case "passed":
		// A completed result is accepted once per validation request.
		if s.Status != "pending" {
			return
		}
		s.Status = "passed"
		s.CheckedAt = &now
		s.Confirmed = agent.reconfirm || agent.useOncePassed
		save := agent.useOncePassed
		agent.reconfirm, agent.useOncePassed, agent.workerLeft = false, false, false
		agent.recheck = recheckPlan{}
		if save {
			if err := h.saveHarnessLocked(); err != nil {
				// The check still counts, so the operator can confirm the choice by hand.
				s.Confirmed = false
				log.Printf("harness: could not save the confirmation: %v", err)
			}
		}
		if s.Confirmed {
			agent.inUse = nil
		}
	case "execution_failed":
		// A run that ended before the current check says nothing about it.
		if s.Status == "pending" {
			return
		}
		// One failed run does not say whether the agent or the task failed, so a
		// confirmed agent is checked again before it takes more work.
		if s.Confirmed {
			h.startRevalidationLocked(agent)
			return
		}
		h.failAgentLocked(agent, "", now)
	case "failed":
		h.failAgentLocked(agent, r.Reason, now)
	}
}

// failAgentLocked takes an agent out of work. A confirmed agent whose failure
// can pass keeps its confirmation and is checked again after a pause, a bounded
// number of times. It also keeps it while it waits for a Worker that went away.
// Any other failure withdraws the saved confirmation, so a
// later restart does not re-confirm a model that stopped working.
func (h *Handler) failAgentLocked(agent *agentHarness, reason string, now time.Time) {
	confirmed, again := agent.standsConfirmed(), agent.recheck.failed(reason, now)
	stands := confirmed && (again || agent.workerLeft)
	s := &agent.settings
	s.Status, s.Confirmed, s.FailureReason, s.CheckedAt = "failed", false, reason, &now
	agent.reconfirm, agent.useOncePassed = stands, false
	if stands {
		return
	}
	agent.recheck, agent.workerLeft = recheckPlan{}, false
	if err := h.saveHarnessLocked(); err != nil {
		log.Printf("harness: could not save the withdrawn confirmation: %v", err)
	}
}

// workerSettingsLocked returns an agent's settings as one Worker must see them: the choice it has to check or run now,
// with its own check, so that a Worker that joins later is asked to check too. The key goes only when that Worker's agent can use the provider.
func (h *Handler) workerSettingsLocked(workerID, name string) (HarnessSettings, string) {
	agent := h.harness.agents[name]
	if agent == nil {
		return HarnessSettings{}, ""
	}
	shown := agent.shownTo(workerID)
	s, c := shown.settings, shown.check(workerID)
	if c != nil {
		s.Validation = c.validation
		if s.Status == "passed" {
			s.Status, s.Confirmed = c.status, s.Confirmed && c.status == "passed"
		}
	}
	return s, h.workerKeyLocked(workerID, agent, s)
}

func (h *Handler) workerKeyLocked(workerID string, agent *agentHarness, s HarnessSettings) string {
	return h.harness.keys[workerKeyProvider(workerID, agent, s)].value
}

func workerKeyProvider(workerID string, agent *agentHarness, s HarnessSettings) string {
	provider := keyProvider(agent.adapter, s)
	if c := agent.checks[workerID]; c == nil || !slices.Contains(c.keyProviders, provider) {
		return ""
	}
	return provider
}

func (h *Handler) harnessControl(w http.ResponseWriter, r *http.Request) {
	var report harnessReport
	if !decodeRemoteWorkerJSON(w, r, &report, maxHarnessReportBytes) {
		return
	}
	if !remoteWorkerIDPattern.MatchString(report.WorkerID) || !remoteWorkerIDPattern.MatchString(report.BootID) || !validHarnessReport(report) {
		writeError(w, 400, "invalid_request", "Invalid Worker report.")
		return
	}
	report.moveAgents = r.Header.Get("Factory-Agent-Sessions") == "1"
	if !h.applyHarnessReport(report) {
		writeError(w, http.StatusServiceUnavailable, "service_unavailable", "Too many helpers are connected.")
		return
	}
	h.harness.mu.Lock()
	var reply WorkerHarnessReply
	if len(report.Agents) == 0 {
		settings, key := h.workerSettingsLocked(report.WorkerID, "")
		reply = WorkerHarnessReply{HarnessSettings: settings, APIKey: key}
	} else {
		reply.Agents = make(map[string]WorkerAgentReply, len(report.Agents))
		for _, r := range report.Agents {
			if r.Harness != "" {
				continue // The agents an admin made follow below. One that is gone is left out, and the Worker drops it.
			}
			var settings HarnessSettings
			var key string
			if agent := h.harness.agents[r.Name]; agent == nil || agent.created.worker == "" {
				settings, key = h.workerSettingsLocked(report.WorkerID, r.Name)
			}
			reply.Agents[r.Name] = WorkerAgentReply{HarnessSettings: settings, APIKey: key}
		}
		if report.CreatedAgents {
			for name, agent := range h.harness.agents {
				if agent.created.worker == report.WorkerID && (report.moveAgents || agent.moved == 0) {
					settings, key := h.workerSettingsLocked(report.WorkerID, name)
					reply.Agents[name] = WorkerAgentReply{HarnessSettings: settings, APIKey: key, Harness: agent.created.harness}
				}
			}
		}
	}
	h.harness.mu.Unlock()
	writeJSON(w, 200, reply)
}

// saveHarnessLocked persists every agent's choice. The caller holds the lock.
func (h *Handler) saveHarnessLocked() error {
	if h.config.HarnessSettingsFile == "" {
		return nil
	}
	file := harnessFile{Agents: map[string]harnessFileAgent{}}
	names := make([]string, 0, len(h.harness.agents))
	for name, agent := range h.harness.agents {
		if agent.settings.Revision == 0 || agent.ownModel() {
			continue
		}
		names = append(names, name)
		file.Agents[name] = harnessFileAgent{Revision: agent.settings.Revision, Provider: agent.settings.Provider, Model: agent.settings.Model, Confirmed: agent.standsConfirmed(), InUse: agent.fileInUse()}
	}
	sortAgentNames(names)
	if len(names) > 0 {
		first := file.Agents[names[0]]
		file.Revision, file.Provider, file.Model, file.Confirmed = first.Revision, first.Provider, first.Model, first.Confirmed
	}
	var err error
	if len(h.harness.names) > 0 {
		if file.Names, err = json.Marshal(h.harness.names); err != nil {
			return err
		}
	}
	if records := h.agentRecordsLocked(); len(records) > 0 {
		if file.Records, err = json.Marshal(records); err != nil {
			return err
		}
	}
	if compute := h.computeFileLocked(); len(compute) > 0 {
		if file.Compute, err = json.Marshal(compute); err != nil {
			return err
		}
	}
	data, err := json.Marshal(file)
	if err != nil {
		return err
	}
	if len(data) > maxHarnessFileBytes {
		return errors.New("harness settings are too large")
	}
	tmp, err := os.CreateTemp(filepath.Dir(h.config.HarnessSettingsFile), ".harness-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), h.config.HarnessSettingsFile)
}

// targetAgentLocked resolves the agent a settings request changes. An empty
// name means the only agent; before any Worker has reported, it is the legacy "" agent.
func (h *Handler) targetAgentLocked(name string, action string) (*agentHarness, string) {
	if name != "" {
		if !agentNamePattern.MatchString(name) {
			return nil, "Unknown agent."
		}
		agent, ok := h.harness.agents[name]
		if !ok {
			return nil, "Unknown agent."
		}
		return agent, ""
	}
	names := h.visibleAgentsLocked()
	switch {
	case len(names) == 1:
		return h.harness.agents[names[0]], ""
	case len(names) > 1:
		return nil, "Choose an agent."
	case action == "save":
		if _, ok := h.harness.agents[""]; !ok {
			h.harness.legacy = true
		}
		return h.agentLocked(""), ""
	}
	return &agentHarness{}, ""
}

func (h *Handler) needsWorkerUpdateLocked(agent *agentHarness) bool {
	worker := h.harness.isolation[agent.created.worker]
	return agent.moved != 0 && !worker.seen.IsZero() && !worker.silent(h.now()) && !worker.moveAgents
}

func (h *Handler) agentViewLocked(name string) harnessAgentView {
	agent := h.harness.agents[name]
	keyProviders := []string{}
	if h.harness.keyStore != nil {
		keyProviders = append(keyProviders, agent.keyProviders...)
	}
	settings := agent.settingsView()
	if h.needsWorkerUpdateLocked(agent) {
		settings.Status, settings.FailureReason, settings.Confirmed = "failed", "update_worker", false
	}
	return harnessAgentView{Name: name, Label: h.agentLabelLocked(name), Initials: h.harness.names[name].Initials, Program: agentProgram(agent.adapter), Role: h.harness.names[name].Role, ProfileRevision: h.harness.names[name].revision(), Adapter: agent.adapter, Ready: h.agentReadyLocked(agent), Settings: settings, WorkerModels: append([]HarnessModel{}, agent.models...), APIKeyProviders: keyProviders, SignedIn: h.signedInLocked(name, agent), Worker: agent.created.worker, Harness: agent.created.harness}
}

func (h *Handler) serveHarnessSettings(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawQuery != "" || r.URL.ForceQuery {
		writeError(w, 400, "invalid_request", "Query parameters are not supported.")
		return
	}
	if r.Method == http.MethodGet {
		h.harness.mu.Lock()
		views := []harnessAgentView{}
		for _, name := range h.visibleAgentsLocked() {
			views = append(views, h.agentViewLocked(name))
		}
		setups := h.harnessSetupsLocked()
		first := harnessAgentView{WorkerModels: []HarnessModel{}, APIKeyProviders: []string{}}
		if len(views) > 0 {
			first = views[0]
		}
		fresh := false
		for _, worker := range h.harness.isolation {
			fresh = fresh || h.now().Sub(worker.agreed) < workerFreshness
		}
		// helper_checked_at is the last accepted Worker report of any revision; null until one arrives after this server started.
		var helperCheckedAt *string
		if !h.harness.contact.IsZero() {
			value := h.harness.contact.UTC().Format(time.RFC3339Nano)
			helperCheckedAt = &value
		}
		helperMode := "separate"
		if h.config.HelperInProcess {
			helperMode = "in_process"
		}
		saved := []SavedModelKey{}
		for provider, key := range h.harness.keys {
			saved = append(saved, SavedModelKey{Provider: provider, SavedAt: key.savedAt})
		}
		h.harness.mu.Unlock()
		sort.Slice(saved, func(i, j int) bool { return saved[i].Provider < saved[j].Provider })
		writeJSON(w, 200, map[string]any{"settings": first.Settings, "worker_online": fresh, "helper_checked_at": helperCheckedAt, "helper_mode": helperMode, "execution_ready": h.CanExecute(), "worker_models": first.WorkerModels, "saved_keys": saved, "api_key_providers": first.APIKeyProviders, "agents": views, "setups": setups, "move_agents": true})
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, "GET, POST")
		return
	}
	var input struct {
		Action string `json:"action"`
		// Agent names the coding agent a settings change applies to. It may be
		// empty only when the Controller has exactly one agent.
		Agent    string `json:"agent,omitempty"`
		Provider string `json:"provider,omitempty"`
		Model    string `json:"model,omitempty"`
		Revision uint64 `json:"revision"`
		// Validation counters are kept per agent.
		Validation uint64 `json:"validation,omitempty"`
		// Use belongs to validate: the choice is confirmed for new work as soon as the check passes.
		Use bool `json:"use,omitempty"`
		// APIKey replaces, and RemoveKey deletes, the saved key for Provider.
		APIKey    string `json:"api_key,omitempty"`
		RemoveKey bool   `json:"remove_key,omitempty"`
		// Name and Initials belong to name and create; an empty one is the default.
		Name     string `json:"name,omitempty"`
		Initials string `json:"initials,omitempty"`
		// The responsibility and instructions belong to name and create.
		agentTexts
		// Worker and Harness belong to create and move: the computer, and the setup it offers.
		Worker  string `json:"worker,omitempty"`
		Harness string `json:"harness,omitempty"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, maxHarnessRequestBody) {
		return
	}
	switch input.Action {
	case "name":
		h.serveAgentName(w, input.Agent, agentName{Name: input.Name, Initials: input.Initials}, input.agentTexts)
		return
	case "create":
		h.serveCreateAgent(w, input.Worker, input.Harness, agentName{Name: input.Name, Initials: input.Initials}, input.agentTexts)
		return
	case "move":
		h.serveMoveAgent(w, input.Agent, input.Worker, input.Harness, input.Revision)
		return
	case "remove":
		h.serveRemoveAgent(w, input.Agent)
		return
	}
	h.harness.mu.Lock()
	agent, message := h.targetAgentLocked(input.Agent, input.Action)
	if agent == nil {
		h.harness.mu.Unlock()
		writeError(w, 400, "invalid_request", message)
		return
	}
	s := agent.settings
	if input.Revision != s.Revision {
		h.harness.mu.Unlock()
		writeError(w, 409, "conflict", "Settings changed. Reload before trying again.")
		return
	}
	changeKey := input.APIKey != "" || input.RemoveKey
	if changeKey && input.Action != "save" {
		h.harness.mu.Unlock()
		writeError(w, 400, "invalid_request", "API keys are changed only when saving settings.")
		return
	}
	if input.Use && input.Action != "validate" {
		h.harness.mu.Unlock()
		writeError(w, 400, "invalid_request", "Only a test can use the model once it passes.")
		return
	}
	// commit persists a change of this agent's choice, or restores the previous one.
	commit := func(change func()) error {
		previous := *agent
		change()
		if err := h.saveHarnessLocked(); err != nil {
			*agent = previous
			return err
		}
		return nil
	}
	// replace changes the newest choice's state. An operator's change ends any automatic check of it.
	replace := func(next HarnessSettings) {
		agent.settings = next
		agent.reconfirm, agent.useOncePassed, agent.workerLeft, agent.recheck = agent.usedOncePassed(), false, false, recheckPlan{}
	}
	switch input.Action {
	case "save":
		// Without a provider and model the agent runs on its harness's own.
		ownModel := input.Provider == "" && input.Model == ""
		if !ownModel && (!ValidHarnessChoice(input.Provider) || !ValidHarnessChoice(input.Model)) {
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "Provider and model must be bounded IDs, not URLs or commands.")
			return
		}
		if !ownModel && agent.created.worker != "" {
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "This agent uses the model its program is set up with on its computer.")
			return
		}
		saveFor := input.Provider
		if ownModel {
			if problem := h.ownModelProblemLocked(agent); problem != "" {
				h.harness.mu.Unlock()
				writeError(w, 409, "conflict", problem)
				return
			}
			saveFor = harness.OwnProvider(agent.adapter)
		}
		switch {
		case changeKey && saveFor == "":
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "Without a chosen model this program uses only the keys on its computer.")
			return
		case changeKey && h.harness.keyStore == nil:
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "This server cannot store API keys.")
			return
		case input.APIKey != "" && input.RemoveKey:
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "Save or remove the API key, not both.")
			return
		case input.APIKey != "" && !validModelKey(input.APIKey):
			h.harness.mu.Unlock()
			writeError(w, 400, "invalid_request", "That does not look like an API key. Paste the whole key, with no spaces.")
			return
		}
		next := HarnessSettings{Revision: s.Revision + 1, Provider: input.Provider, Model: input.Model, Status: "unvalidated"}
		keyChanged := ""
		if changeKey {
			keyChanged = saveFor
		}
		if err := commit(func() { agent.choose(next, keyChanged) }); err != nil {
			h.harness.mu.Unlock()
			writeError(w, 503, "unavailable", "Settings could not be saved.")
			return
		}
		if changeKey {
			// The new revision is saved first, so the Worker checks the model
			// again before it uses a changed key for work.
			keys := make(map[string]modelKey, len(h.harness.keys)+1)
			for provider, key := range h.harness.keys {
				keys[provider] = key
			}
			if input.RemoveKey {
				delete(keys, saveFor)
			} else {
				keys[saveFor] = modelKey{value: input.APIKey, savedAt: h.now().UTC()}
			}
			if err := h.harness.keyStore.save(keys); err != nil {
				h.harness.mu.Unlock()
				writeError(w, 503, "unavailable", "Your model choice was saved, but the API key could not be saved. Try again.")
				return
			}
			h.harness.keys = keys
			h.recheckSharedKeyLocked(agent, saveFor)
		}
		if agent.usedOncePassed() {
			agent.recheck = recheckPlan{}
			h.startRevalidationLocked(agent)
		}
	case "validate":
		if s.Revision == 0 {
			h.harness.mu.Unlock()
			writeError(w, 409, "conflict", "Save settings first.")
			return
		}
		if s.Status == "pending" && h.now().Sub(agent.validationStarted) < 30*time.Second {
			agent.useOncePassed = agent.useOncePassed || input.Use
			running := agent.settingsView()
			h.harness.mu.Unlock()
			writeJSON(w, 200, running)
			return
		}
		pending := s
		pending.Validation = h.nextValidationLocked(agent)
		pending.Status = "pending"
		pending.Confirmed = false
		pending.CheckedAt = nil
		pending.FailureReason = ""
		if err := commit(func() { replace(pending) }); err != nil {
			h.harness.mu.Unlock()
			writeError(w, 503, "unavailable", "Settings could not be saved.")
			return
		}
		agent.validationStarted = h.now()
		agent.useOncePassed = input.Use
	case "confirm":
		if input.Validation != s.Validation || !h.checkedLocked(agent) {
			h.harness.mu.Unlock()
			writeError(w, 409, "not_ready", "Test this model first, with Factory's helper connected.")
			return
		}
		confirmed := s
		confirmed.Confirmed = true
		if err := commit(func() { replace(confirmed); agent.inUse = nil }); err != nil {
			h.harness.mu.Unlock()
			writeError(w, 503, "unavailable", "Settings could not be saved.")
			return
		}
	default:
		h.harness.mu.Unlock()
		writeError(w, 400, "invalid_request", "Unsupported settings action.")
		return
	}
	saved := agent.settingsView()
	h.harness.mu.Unlock()
	writeJSON(w, 200, saved)
}
