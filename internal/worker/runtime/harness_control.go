package runtime

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/harness/claude"
)

const maxHarnessModels = 200

// harnessAgentRun is one native agent's check state on this Worker: a
// configured setup, or an agent an admin made of one.
// The control loop and claims both read it, so it is guarded by harnessMu.
type harnessAgentRun struct {
	native nativeHarness
	// harness names the setup of an agent an admin made; it is empty for the setup itself.
	harness              string
	revision, validation uint64
	result, reason       string
	models               []restapi.HarnessModel
	listing              bool // a model list runs now
	settings             restapi.HarnessSettings
	// key is the saved API key for settings.Provider, when that provider is one this agent uses.
	key                                    string
	attemptedRevision, attemptedValidation uint64
	// checks are a setup's last completed tool and skill results, and checkedAt is when that check began.
	checks    []restapi.Capability
	checkedAt time.Time
}

// harnessAgentReport is one agent in a Worker harness report. Its fields
// mirror the single-agent report, one agent at a time.
type harnessAgentReport struct {
	Capabilities []restapi.Capability   `json:"capabilities,omitempty"`
	Name         string                 `json:"name"`
	Adapter      string                 `json:"adapter"`
	Revision     uint64                 `json:"revision"`
	Validation   uint64                 `json:"validation"`
	Result       string                 `json:"result"`
	Reason       string                 `json:"reason,omitempty"`
	Models       []restapi.HarnessModel `json:"models,omitempty"`
	KeyUsers     []string               `json:"api_key_providers,omitempty"`
	Isolation    string                 `json:"isolation,omitempty"`
	Harness      string                 `json:"harness,omitempty"`
	NeedsModel   bool                   `json:"needs_model,omitempty"`
}

// newHarnessRuns creates one run per native agent. A Worker with no native
// agent keeps the single legacy run, whose zero native reads Pi credentials as before.
func newHarnessRuns(natives map[string]nativeHarness) map[string]*harnessAgentRun {
	runs := make(map[string]*harnessAgentRun, len(natives))
	for name, native := range natives {
		runs[name] = &harnessAgentRun{native: native}
	}
	if len(runs) == 0 {
		runs[""] = &harnessAgentRun{}
	}
	return runs
}

func sortedRunNames(runs map[string]*harnessAgentRun) []string {
	names := make([]string, 0, len(runs))
	for name := range runs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// reportHarnessExecutionFailure tells the Controller that a claimed agent's run
// failed, so it re-checks that agent before more work starts.
func (c *remoteWorkerClient) reportHarnessExecutionFailure(ctx context.Context, agent string, settings restapi.HarnessSettings) {
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result restapi.WorkerHarnessReply
	if agent == "" {
		// A claim without a named agent uses the single-agent report shape.
		legacy := map[string]any{"worker_id": c.workerID, "boot_id": c.bootID, "revision": settings.Revision, "validation": settings.Validation, "result": "execution_failed"}
		_, _ = c.do(requestCtx, http.MethodPost, "/v1/worker/harness", legacy, &result)
		return
	}
	c.harnessMu.Lock()
	run, ok := c.harnessRuns[agent]
	if !ok || !run.native.programAvailable() {
		c.harnessMu.Unlock()
		return
	}
	report := c.agentReportLocked()
	for i := range report.Agents {
		if report.Agents[i].Name == agent {
			report.Agents[i].Revision, report.Agents[i].Validation = settings.Revision, settings.Validation
			report.Agents[i].Result = "execution_failed"
			report.Agents[i].Reason = ""
		}
	}
	// The Controller may already have asked for a new check; its result must not
	// be replaced by the failure of a run that started before it.
	if run.revision == settings.Revision && run.validation == settings.Validation {
		run.result, run.reason = "execution_failed", ""
	}
	c.harnessMu.Unlock()
	_ = c.sendAgentReport(requestCtx, report, &result)
}

// createdAgentsPause is how long a Worker leaves created_agents, agent_briefs, hand_in or past_tickets out after a Controller refused it.
const createdAgentsPause = 10 * time.Minute

// sendAgentReport posts a report. An older Controller rejects a field it does
// not know with a 400, so the report is sent once more without the newest one,
// and then without the one before. Later reports leave out what was rejected.
func (c *remoteWorkerClient) sendAgentReport(ctx context.Context, report harnessAgentsReport, reply *restapi.WorkerHarnessReply) error {
	omitted := c.isolationRejected.Load()
	if time.Since(time.Unix(c.createdAgentsRejected.Load(), 0)) < createdAgentsPause {
		report = report.withoutCreatedAgents()
	}
	if omitted {
		report = report.withoutIsolation()
	}
	if time.Since(time.Unix(c.capabilitiesRejected.Load(), 0)) < createdAgentsPause {
		report = report.withoutCapabilities()
	}
	hasCapabilities := slices.ContainsFunc(report.Agents, func(agent harnessAgentReport) bool { return len(agent.Capabilities) > 0 })
	hasNewReason := slices.ContainsFunc(report.Agents, func(agent harnessAgentReport) bool {
		return agent.Reason == harness.ReasonQuotaExhausted || agent.Reason == harness.ReasonProgramMissing
	})
	status, err := c.do(ctx, http.MethodPost, "/v1/worker/harness", report, reply)
	if hasNewReason && err != nil && status == http.StatusBadRequest {
		report = report.withoutNewReasons()
		*reply = restapi.WorkerHarnessReply{}
		status, err = c.do(ctx, http.MethodPost, "/v1/worker/harness", report, reply)
	}
	rejectedCapabilities := hasCapabilities && err != nil && status == http.StatusBadRequest
	if rejectedCapabilities {
		report = report.withoutCapabilities()
		*reply = restapi.WorkerHarnessReply{}
		status, err = c.do(ctx, http.MethodPost, "/v1/worker/harness", report, reply)
	}
	rejectedCreated := err != nil && report.CreatedAgents && status == http.StatusBadRequest
	if rejectedCreated {
		*reply = restapi.WorkerHarnessReply{}
		report = report.withoutCreatedAgents()
		status, err = c.do(ctx, http.MethodPost, "/v1/worker/harness", report, reply)
	}
	if err != nil && !omitted && status == http.StatusBadRequest {
		*reply = restapi.WorkerHarnessReply{}
		_, err = c.do(ctx, http.MethodPost, "/v1/worker/harness", report.withoutIsolation(), reply)
		if err == nil {
			c.isolationRejected.Store(true)
		}
	}
	if err == nil && rejectedCapabilities {
		c.capabilitiesRejected.Store(time.Now().Unix())
	}
	if err == nil && rejectedCreated {
		c.createdAgentsRejected.Store(time.Now().Unix())
	}
	return err
}

// agentReportLocked builds a report of every native agent's current state.
func (c *remoteWorkerClient) agentReportLocked() harnessAgentsReport {
	report := harnessAgentsReport{WorkerID: c.workerID, BootID: c.bootID, CreatedAgents: true, Agents: []harnessAgentReport{}}
	for _, name := range sortedRunNames(c.harnessRuns) {
		run := c.harnessRuns[name]
		if name == "" {
			continue
		}
		// Without credential checks the Worker asks for no saved key, so the
		// Controller sends none; the agent uses the Worker's own setup.
		var keyUsers []string
		if c.requireCredentials {
			keyUsers = run.native.apiKeyProviders()
		}
		report.Agents = append(report.Agents, harnessAgentReport{Name: name, Adapter: run.native.adapter, Revision: run.revision, Validation: run.validation, Result: nonEmpty(run.result, "idle"), Reason: run.reason, Models: run.models, KeyUsers: keyUsers, Isolation: run.native.isolation(), Harness: run.harness, NeedsModel: run.harness == "" && run.native.needsModel()})
		// A missing file is not a failed model check. Keep the check for when it returns.
		if !run.native.programAvailable() {
			a := &report.Agents[len(report.Agents)-1]
			a.Result, a.Reason = "idle", harness.ReasonProgramMissing
		}
		if run.harness == "" && len(run.native.declarations) > 0 {
			report.Agents[len(report.Agents)-1].Capabilities = run.capabilities()
		}
	}
	return report
}

func nonEmpty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// harnessAgentsReport is the Worker's report when it runs named native agents.
type harnessAgentsReport struct {
	WorkerID string               `json:"worker_id"`
	BootID   string               `json:"boot_id"`
	Agents   []harnessAgentReport `json:"agents"`
	// CreatedAgents asks the Controller for the agents an admin made of this Worker's setups.
	CreatedAgents bool `json:"created_agents,omitempty"`
}

// withoutCreatedAgents is the report for a Controller that knows only a Worker's own setups.
func (r harnessAgentsReport) withoutCreatedAgents() harnessAgentsReport {
	r.CreatedAgents = false
	r.Agents = slices.DeleteFunc(slices.Clone(r.Agents), func(agent harnessAgentReport) bool { return agent.Harness != "" })
	for i := range r.Agents {
		r.Agents[i].NeedsModel = false
	}
	return r
}

func (r harnessAgentsReport) withoutCapabilities() harnessAgentsReport {
	r.Agents = slices.Clone(r.Agents)
	for i := range r.Agents {
		r.Agents[i].Capabilities = nil
	}
	return r
}

func (r harnessAgentsReport) withoutIsolation() harnessAgentsReport {
	r.Agents = slices.Clone(r.Agents)
	for i := range r.Agents {
		r.Agents[i].Isolation = ""
	}
	return r
}

func (r harnessAgentsReport) withoutNewReasons() harnessAgentsReport {
	r.Agents = slices.Clone(r.Agents)
	for i := range r.Agents {
		switch r.Agents[i].Reason {
		case harness.ReasonProgramMissing:
			r.Agents[i].Reason = ""
		case harness.ReasonQuotaExhausted:
			r.Agents[i].Reason = harness.ReasonUnknown
		}
	}
	return r
}

// readyAgents lists the native agents this Worker can run now. Without
// required credentials every installed agent is offered, except a sandboxed
// one with an operator login, which is offered only while that login is usable.
func (c *remoteWorkerClient) readyAgents() []string {
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	var ready []string
	for _, name := range sortedRunNames(c.harnessRuns) {
		run := c.harnessRuns[name]
		if name == "" || !run.native.programAvailable() {
			continue
		}
		if !c.requireCredentials && !run.native.hasOperatorLogin() || c.runCredentialsReadyLocked(run) {
			ready = append(ready, name)
		}
	}
	return ready
}

// runCredentialsReadyLocked reports whether a saved key or the agent's own login is available.
func (c *remoteWorkerClient) runCredentialsReadyLocked(run *harnessAgentRun) bool {
	return run.key != "" || run.native.credentialsReady()
}

// parseHarnessModels reads the rows after Pi's model table header, skipping blank lines and any ID the controller would reject.
func parseHarnessModels(output string) []restapi.HarnessModel {
	models := []restapi.HarnessModel{}
	inTable := false
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "provider" && fields[1] == "model" {
			inTable = true
			continue
		}
		if !inTable || len(fields) < 2 || !restapi.ValidHarnessChoice(fields[0]) || !restapi.ValidHarnessChoice(fields[1]) {
			continue
		}
		models = append(models, restapi.HarnessModel{Provider: fields[0], Model: fields[1]})
		if len(models) == maxHarnessModels {
			break
		}
	}
	return models
}

// startModelList reads one agent's choices from its own CLI or catalog in the background, because a slow program must not
// hold back the reports of the other agents. It reports false when an earlier list of this agent still runs.
func (c *remoteWorkerClient) startModelList(ctx context.Context, name string) bool {
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	run := c.harnessRuns[name]
	if run == nil || run.harness != "" || !run.native.programAvailable() {
		return true // No model is chosen for an agent an admin made, so none is listed.
	}
	if run.listing {
		return false
	}
	run.listing = true
	native := run.native
	c.modelLists.Go(func() {
		models := native.models(ctx)
		c.harnessMu.Lock()
		defer c.harnessMu.Unlock()
		run.models, run.listing = models, false
	})
	return true
}

// logHarnessFailure logs the bounded reason and, when the check could not run
// at all, such as a sandbox whose image is gone, the error that stopped it.
// Harness diagnostics are never retained: a harness's own failure is a
// ValidationError, which carries only its reason.
func (c *remoteWorkerClient) logHarnessFailure(settings restapi.HarnessSettings, reason string, cause error) {
	if settings.Model == "" {
		settings.Provider, settings.Model = "its own", "its own"
	}
	if cause != nil {
		log.Printf("harness readiness check failed: provider=%s model=%s reason=%s: %v", settings.Provider, settings.Model, reason, cause)
		return
	}
	log.Printf("harness readiness check failed: provider=%s model=%s reason=%s", settings.Provider, settings.Model, reason)
}

// applyAgentReplyLocked stores the Controller's settings and key for each agent in the reply. The reply lists every
// agent an admin made of this Worker's setups, so one that is missing is gone.
func (c *remoteWorkerClient) applyAgentReplyLocked(reply restapi.WorkerHarnessReply) {
	for name, run := range c.harnessRuns {
		if run.harness != "" && reply.Agents[name].Harness != run.harness {
			delete(c.harnessRuns, name)
		}
	}
	for name, agent := range reply.Agents {
		setup := c.harnessRuns[agent.Harness]
		if agent.Harness == "" || setup == nil || setup.harness != "" || c.harnessRuns[name] != nil {
			continue
		}
		c.harnessRuns[name] = &harnessAgentRun{native: setup.native, harness: agent.Harness}
	}
	for name, agentReply := range reply.Agents {
		run, ok := c.harnessRuns[name]
		if !ok || name == "" {
			continue
		}
		settings := agentReply.HarnessSettings
		key := agentReply.APIKey
		if !run.native.takesKey(settings.Provider) {
			key = ""
		}
		run.settings, run.key = settings, key
		if run.revision != settings.Revision || run.validation != settings.Validation {
			run.result, run.reason = "idle", ""
		}
		run.revision, run.validation = settings.Revision, settings.Validation
	}
}

// validateRun runs one agent's readiness probe. Only the trusted local
// executable runs; the settings are data flags.
func (c *remoteWorkerClient) validateRun(ctx context.Context, name string) {
	c.harnessMu.Lock()
	run := c.harnessRuns[name]
	if run == nil || !run.native.programAvailable() {
		c.harnessMu.Unlock()
		return
	}
	settings, key, native := run.settings, run.key, run.native
	run.attemptedRevision, run.attemptedValidation = settings.Revision, settings.Validation
	// Another agent's failure report can send this state while the check still runs.
	run.result, run.reason = "idle", ""
	ready := c.runCredentialsReadyLocked(run)
	c.harnessMu.Unlock()
	c.startModelList(ctx, name)
	result, reason := "failed", harness.ReasonUnknown
	var cause error
	// An unknown provider is named first: a key is never kept for one, so a
	// misspelled service would otherwise read as a missing key.
	if settings.Model == "" && native.needsModel() {
		reason = harness.ReasonModelUnavailable
	} else if native.unknownProvider(settings.Provider) {
		reason = harness.ReasonUnknownProvider
	} else if (c.requireCredentials || native.hasOperatorLogin()) && !ready {
		reason = harness.ReasonCredentialsUnavailable
	} else if err := native.validate(ctx, settings, key); err == nil {
		result, reason = "passed", ""
	} else if failure, ok := err.(harness.ValidationError); ok {
		reason = failure.Reason
	} else {
		cause = err
	}
	if native.host != nil && native.adapter == "claude" && (reason == harness.ReasonCredentialsUnavailable || reason == harness.ReasonAuthenticationRejected) {
		cause = errors.New(claude.SandboxSignInFix)
	}
	c.harnessMu.Lock()
	run.result, run.reason = result, reason
	c.harnessMu.Unlock()
	if result == "failed" {
		c.logHarnessFailure(settings, reason, cause)
	}
}

// A Type=notify service is ready only after the Controller accepts its agents.
func notifyWorkerConnected() {
	path := os.Getenv("NOTIFY_SOCKET")
	if path == "" {
		return
	}
	conn, err := net.DialTimeout("unixgram", path, time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = fmt.Fprintf(conn, "READY=1\nSTATUS=Connected %d", time.Now().Unix())
}

// runHarnessControl keeps each configured agent's choice checked. However many agents are due, one check runs at a
// time, and its result is reported at once, so an agent never waits for the checks of the others.
func (c *remoteWorkerClient) runHarnessControl(ctx context.Context) {
	if !c.hasNativeRuns() {
		c.runLegacyHarnessControl(ctx)
		return
	}
	c.startCapabilityChecks(ctx)
	defer c.modelLists.Wait()
	listed := map[string]bool{}
	for ctx.Err() == nil {
		// A program that was missing and is there now can offer other models.
		for _, name := range c.runNames() {
			c.harnessMu.Lock()
			run := c.harnessRuns[name]
			available := run != nil && run.native.programAvailable()
			c.harnessMu.Unlock()
			listed[name] = available && (listed[name] || c.startModelList(ctx, name))
		}
		if c.syncAgents(ctx) == nil {
			for _, name := range c.runNames() {
				c.harnessMu.Lock()
				run := c.harnessRuns[name]
				due := run != nil && run.settings.Status == "pending" && (run.attemptedRevision != run.revision || run.attemptedValidation != run.validation)
				c.harnessMu.Unlock()
				if due {
					c.validateRun(ctx, name)
					// The next round repeats a report that did not arrive.
					_ = c.syncAgents(ctx)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// syncAgents reports every agent and takes the Controller's settings from its reply.
func (c *remoteWorkerClient) syncAgents(ctx context.Context) error {
	c.harnessMu.Lock()
	report := c.agentReportLocked()
	c.harnessMu.Unlock()
	var reply restapi.WorkerHarnessReply
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.sendAgentReport(requestCtx, report, &reply); err != nil {
		return err
	}
	c.harnessMu.Lock()
	c.applyAgentReplyLocked(reply)
	c.harnessMu.Unlock()
	notifyWorkerConnected()
	return nil
}

func (c *remoteWorkerClient) hasNativeRuns() bool {
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	for name := range c.harnessRuns {
		if name != "" {
			return true
		}
	}
	return false
}

func (c *remoteWorkerClient) runNames() []string {
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	return sortedRunNames(c.harnessRuns)
}

// runLegacyHarnessControl serves a Worker with no native agent, which keeps the single-agent report shape.
func (c *remoteWorkerClient) runLegacyHarnessControl(ctx context.Context) {
	report := struct {
		WorkerID   string                 `json:"worker_id"`
		BootID     string                 `json:"boot_id"`
		Revision   uint64                 `json:"revision"`
		Validation uint64                 `json:"validation"`
		Result     string                 `json:"result"`
		Reason     string                 `json:"reason,omitempty"`
		Models     []restapi.HarnessModel `json:"models,omitempty"`
		KeyUsers   []string               `json:"api_key_providers,omitempty"`
	}{WorkerID: c.workerID, BootID: c.bootID, Result: "idle"}
	var attemptedRevision, attemptedValidation uint64
	for ctx.Err() == nil {
		var reply restapi.WorkerHarnessReply
		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := c.do(requestCtx, http.MethodPost, "/v1/worker/harness", report, &reply)
		cancel()
		if err == nil {
			settings := reply.HarnessSettings
			// The legacy Worker never uses a saved key, as before named agents.
			c.harnessMu.Lock()
			c.harnessRuns[""].settings, c.harnessRuns[""].key = settings, ""
			c.harnessMu.Unlock()
			if report.Revision != settings.Revision || report.Validation != settings.Validation {
				report.Result = "idle"
				report.Reason = ""
			}
			report.Revision = settings.Revision
			report.Validation = settings.Validation
			if settings.Status == "pending" && (attemptedRevision != settings.Revision || attemptedValidation != settings.Validation) {
				attemptedRevision, attemptedValidation = settings.Revision, settings.Validation
				report.Result = "failed"
				report.Reason = harness.ReasonUnknown
				c.logHarnessFailure(settings, report.Reason, nil)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
