package restapi

import "errors"

// An agent that has a tested model keeps working with it while an admin tries another one. agentHarness.inUse then holds
// the old choice with its own checks, and the agent itself is the newest choice. A Worker knows one choice per agent, so
// it is shown the new one only for as long as it has to check it; see shownTo.

// harnessSettingsView is the newest choice as an admin sees it. InUse names the choice that takes new work meanwhile,
// when that is another one. It is left out while that choice is being checked again. Workers refuse a field they do not
// know, so it is not part of HarnessSettings.
type harnessSettingsView struct {
	HarnessSettings
	InUse *HarnessModel `json:"in_use,omitempty"`
}

func (a *agentHarness) settingsView() harnessSettingsView {
	view := harnessSettingsView{HarnessSettings: a.settings}
	if a.inUse != nil && a.inUse.settings.Confirmed {
		view.InUse = &HarnessModel{Provider: a.inUse.settings.Provider, Model: a.inUse.settings.Model}
	}
	return view
}

// harnessFileChoice is the choice in use in the settings file, beside a newer one that is not. It was confirmed. A
// Controller from before it reads only the newer one, which then has to be tested before the agent works.
type harnessFileChoice struct {
	Revision uint64 `json:"revision"`
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

// fileInUse is what the settings file keeps of the choice in use, or nil when the newest one is it.
func (a *agentHarness) fileInUse() *harnessFileChoice {
	if a.inUse == nil || a.standsConfirmed() || !a.inUse.standsConfirmed() {
		return nil
	}
	s := a.inUse.settings
	return &harnessFileChoice{Revision: s.Revision, Provider: s.Provider, Model: s.Model}
}

// loadInUseLocked restores the choice in use of a loaded agent. Like any confirmed choice, it is checked again first.
func (h *Handler) loadInUseLocked(agent *agentHarness, stored *harnessFileChoice) error {
	if stored == nil {
		return nil
	}
	ownModel := stored.Provider == "" && stored.Model == ""
	if agent.standsConfirmed() || stored.Revision == 0 || stored.Revision >= agent.settings.Revision || !ownModel && (!ValidHarnessChoice(stored.Provider) || !ValidHarnessChoice(stored.Model)) {
		return errors.New("invalid harness settings")
	}
	agent.inUse = &agentHarness{adapter: agent.adapter, settings: HarnessSettings{Revision: stored.Revision, Provider: stored.Provider, Model: stored.Model}}
	h.startRevalidationLocked(agent.inUse)
	return nil
}

// current is the choice that runs the agent's work: the one in use, or the newest one when there is no other.
func (a *agentHarness) current() *agentHarness {
	if a.inUse != nil {
		return a.inUse
	}
	return a
}

// choices lists the newest choice and, when it is another one, the choice in use.
func (a *agentHarness) choices() []*agentHarness {
	if a.inUse != nil {
		return []*agentHarness{a, a.inUse}
	}
	return []*agentHarness{a}
}

// answeredBy reports whether a Worker's report is about this choice and its present check there. Going back to a choice
// gives it a new revision but no new check, so runs that started before it still count.
func (a *agentHarness) answeredBy(workerID string, r harnessAgentReport) bool {
	c := a.check(workerID)
	first := a.settings.Revision
	if a.since != 0 {
		first = a.since
	}
	return c != nil && c.validation == r.Validation && first <= r.Revision && r.Revision <= a.settings.Revision
}

// needsCheckOn reports whether the Worker still has to check this choice.
func (a *agentHarness) needsCheckOn(workerID string) bool {
	c := a.check(workerID)
	return c != nil && c.status == "pending" && (a.settings.Status == "pending" || a.settings.Status == "passed")
}

// shownTo is the choice that a Worker is told now. The one in use comes first, so that the agent can work, then a new one
// that waits for its check. After that the Worker goes back to the one in use, because it says that an agent can run only
// while it has a login or key for the choice it was told.
func (a *agentHarness) shownTo(workerID string) *agentHarness {
	if a.inUse != nil && !a.inUse.needsCheckOn(workerID) && a.needsCheckOn(workerID) {
		return a
	}
	return a.current()
}

// testsNewChoiceLocked reports whether a Worker may be busy with the check of a new choice while another one is in use.
func (h *Handler) testsNewChoiceLocked(workerID string) bool {
	for _, agent := range h.harness.agents {
		if agent.inUse != nil && agent.needsCheckOn(workerID) {
			return true
		}
	}
	return false
}

// choose makes next the agent's newest choice. A confirmed choice stays in use beside it, unless its own API key changes:
// keyChanged is the provider whose key does. Choosing what is in use again drops the choice made since, and needs no test.
func (a *agentHarness) choose(next HarnessSettings, keyChanged string) {
	standing := a.current()
	if !standing.standsConfirmed() || keyChanged != "" && keyChanged == keyProvider(standing.adapter, standing.settings) {
		standing = nil
	}
	if standing != nil && standing.settings.Provider == next.Provider && standing.settings.Model == next.Model {
		back := *standing
		if back.since == 0 {
			back.since = back.settings.Revision
		}
		back.checks = make(map[string]*workerCheck, len(standing.checks))
		for id := range standing.checks {
			c := *standing.check(id)
			c.revision = next.Revision
			back.checks[id] = &c
		}
		back.settings.Revision = next.Revision
		back.created, back.present, back.models, back.keyProviders, back.inUse = a.created, a.present, a.models, a.keyProviders, nil
		*a = back
		return
	}
	if standing == a {
		kept := *a
		standing = &kept
	}
	// The new choice starts without any result, and leaves those of the one in use alone.
	checks := make(map[string]*workerCheck, len(a.checks))
	for id, c := range a.checks {
		checks[id] = &workerCheck{programMissing: c.programMissing, models: c.models, keyProviders: c.keyProviders, needsModel: c.needsModel}
	}
	*a = agentHarness{adapter: a.adapter, created: a.created, moved: a.moved, present: a.present, models: a.models, keyProviders: a.keyProviders, settings: next, checks: checks, inUse: standing}
}
