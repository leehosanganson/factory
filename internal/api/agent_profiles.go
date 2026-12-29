package restapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	maxAgentRoleRunes         = 80
	maxAgentInstructionsRunes = 4000
)

// agentTexts is what an admin's request says about an agent's responsibility and behaviour. A text that is nil stays as
// it is.
type agentTexts struct {
	Role         *string `json:"role,omitempty"`
	Instructions *string `json:"instructions,omitempty"`
	// Revision is the profile_revision the texts were read with.
	Revision string `json:"profile_revision,omitempty"`
}

// clean trims the texts, and reports why they cannot be used, or "".
func (t agentTexts) clean() string {
	if t.Role != nil {
		*t.Role = strings.TrimSpace(*t.Role)
		if utf8.RuneCountInString(*t.Role) > maxAgentRoleRunes || strings.ContainsFunc(*t.Role, hiddenRune) {
			return "Use a responsibility of up to 80 characters on one line."
		}
	}
	if t.Instructions != nil {
		text := strings.TrimSpace(strings.ReplaceAll(*t.Instructions, "\r\n", "\n"))
		if utf8.RuneCountInString(text) > maxAgentInstructionsRunes || strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && r != '\t' && hiddenRune(r) }) {
			return "Use instructions of up to 4000 characters of plain text."
		}
		*t.Instructions = text
	}
	return ""
}

// hiddenRune finds what breaks a line, or changes how people read the text without being seen: the controls that turn the
// direction around. Other invisible characters stay, because emoji and some languages need them.
func hiddenRune(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069'
}

// revision changes with every change of the name or a text. It is made from them, so it needs no counter in the file and
// is the same after a restart.
func (n agentName) revision() string {
	data, _ := json.Marshal(n) // Four strings always encode.
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// agentProfile is what every signed-in person can read about one agent.
type agentProfile struct {
	Capabilities    *capabilityReport `json:"capabilities,omitempty"`
	Name            string            `json:"name"`
	Label           string            `json:"label"`
	Initials        string            `json:"initials,omitempty"`
	Program         string            `json:"program,omitempty"`
	Compute         string            `json:"compute,omitempty"`
	Role            string            `json:"role,omitempty"`
	Instructions    string            `json:"instructions,omitempty"`
	ProfileRevision string            `json:"profile_revision"`
}

func (h *Handler) agentProfileLocked(name string) agentProfile {
	about := h.harness.names[name]
	worker := h.harness.agents[name].created.worker
	compute := h.harness.compute[worker].name
	if compute == "" {
		compute = worker
	}
	return agentProfile{Capabilities: h.capabilitiesLocked(name), Compute: compute, Name: name, Label: h.agentLabelLocked(name), Initials: about.Initials, Program: agentProgram(h.harness.agents[name].adapter), Role: about.Role, Instructions: about.Instructions, ProfileRevision: about.revision()}
}

// getAgent shows one agent with its instructions, because work with agents is open to the whole team.
func (h *Handler) getAgent(w http.ResponseWriter, name string) {
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	if name == "" || h.harness.agents[name] == nil {
		writeNotFound(w)
		return
	}
	writeJSON(w, http.StatusOK, h.agentProfileLocked(name))
}

// agentBriefLocked is what a run of this agent is told about it.
func (h *Handler) agentBriefLocked(name string) restjobs.AgentBrief {
	about := h.harness.names[name]
	if about.Role == "" && about.Instructions == "" {
		return restjobs.AgentBrief{}
	}
	return restjobs.AgentBrief{Name: h.agentLabelLocked(name), Role: about.Role, Instructions: about.Instructions}
}
