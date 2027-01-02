package restapi

import (
	"slices"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// Capability contains only the public part of a declaration and its last result.
type Capability struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Label string `json:"label"`
	State string `json:"state"`
}

type capabilityReport struct {
	Items       []Capability `json:"items,omitempty"`
	ReportedAt  time.Time    `json:"reported_at,omitzero"`
	RemainingMS int64        `json:"remaining_ms"`
	Stale       bool         `json:"stale"`
}

func validCapabilities(agent harnessAgentReport) bool {
	if len(agent.Capabilities) == 0 {
		return true
	}
	if agent.Harness != "" || len(agent.Capabilities) > restserver.MaxCapabilities {
		return false
	}
	seen := map[string]bool{}
	for _, item := range agent.Capabilities {
		if seen[item.ID] || !restserver.ValidCapability(item.ID, item.Kind, item.Label) {
			return false
		}
		seen[item.ID] = true
		switch item.State {
		case "reported", "unknown", "available", "missing":
		default:
			return false
		}
	}
	return true
}

// Look up the current binding, never an agent's last run. A built-in agent
// offered on more than one compute has no single execution environment.
func (h *Handler) capabilitiesLocked(name string) *capabilityReport {
	agent := h.harness.agents[name]
	binding := agent.created
	var setup harnessSetup
	var found bool
	if binding.worker != "" {
		setup, found = h.harness.isolation[binding.worker].setups[binding.harness]
	} else {
		for _, worker := range h.harness.isolation {
			if candidate, ok := worker.setups[name]; ok && !worker.silent(h.now()) {
				if found {
					return &capabilityReport{Stale: true}
				}
				setup, found = candidate, true
			}
		}
	}
	if !found || setup.adapter != agent.adapter {
		return &capabilityReport{Stale: true}
	}
	report := setup.capabilities
	if report == nil {
		return nil
	}
	age := max(0, h.now().Sub(report.ReportedAt))
	if age < workerFreshness {
		fresh := *report
		fresh.RemainingMS = (workerFreshness - age).Milliseconds()
		return &fresh
	}
	stale := &capabilityReport{ReportedAt: report.ReportedAt, Stale: true, Items: slices.Clone(report.Items)}
	for i := range stale.Items {
		stale.Items[i].State = "unknown"
	}
	return stale
}
