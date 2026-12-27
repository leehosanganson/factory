package restapi

import (
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

const (
	maxAgentNameRunes = 40
	maxInitialsRunes  = 2
	// maxAgentNames bounds the stored names. It leaves room for agents whose Worker is away.
	maxAgentNames = maxHarnessAgents + maxCreatedAgents + 8
)

// agentName is what the admin calls one agent and wrote about it. An empty name means agentDefaultLabelLocked, and empty
// initials are made from the name. Everyone reads the responsibility and the instructions, and the agent's runs get them.
type agentName struct {
	Name         string `json:"name,omitempty"`
	Initials     string `json:"initials,omitempty"`
	Role         string `json:"role,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

// wordsForNoAgent are the words the app shows where it means no certain agent.
var wordsForNoAgent = []string{"Any agent", "Automatic", "Coding agent", "Factory"}

// cleanAgentName trims a typed name and its initials, and reports why they cannot be used, or "". It leaves the other
// texts out; see agentTexts.
func cleanAgentName(typed agentName) (agentName, string) {
	name, initials := strings.TrimSpace(typed.Name), strings.ToUpper(strings.TrimSpace(typed.Initials))
	// A name also stands in the history of notes, which has its own rules.
	if name != "" && (utf8.RuneCountInString(name) > maxAgentNameRunes || !strings.ContainsFunc(name, letterOrDigit) || !projectsfolder.ValidHistoryName(name)) {
		return agentName{}, "Use a name of up to 40 characters on one line, with a letter or number and without @, < or >."
	}
	if utf8.RuneCountInString(initials) > maxInitialsRunes || strings.ContainsFunc(initials, func(r rune) bool { return !letterOrDigit(r) }) {
		return agentName{}, "Use one or two letters or numbers for the initials."
	}
	return agentName{Name: name, Initials: initials}, ""
}

func letterOrDigit(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// agentLabelLocked is the one name of an agent people see: the admin's, or else its default.
func (h *Handler) agentLabelLocked(name string) string {
	if chosen := h.harness.names[name].Name; chosen != "" {
		return chosen
	}
	return h.agentDefaultLabelLocked(name)
}

// agentDefaultLabelLocked is an agent's name before the admin gives it one: its program's name. When several agents run
// one program, only the agent whose ID is the program's own keeps that name, and the others go by their IDs. An agent an
// admin made always has a name; the end of its ID stands in when the stored one was lost.
func (h *Handler) agentDefaultLabelLocked(name string) string {
	label := h.agentProgramLabelLocked(name)
	if agent := h.harness.agents[name]; agent != nil && agent.created.worker != "" {
		return label + " " + name[max(0, len(name)-4):]
	}
	if name == "" || h.harness.agents[name] == nil || h.harness.agents[name].adapter == "" || slices.Contains(agentPreference, name) && HarnessAgentLabel(name) == label {
		return label
	}
	for other, agent := range h.harness.agents {
		if other != name && agent.created.worker == "" && agent.adapter != "" && HarnessAgentLabel(agent.adapter) == label {
			return name
		}
	}
	return label
}

func (h *Handler) agentProgramLabelLocked(name string) string {
	adapter := ""
	if agent := h.harness.agents[name]; agent != nil {
		adapter = agent.adapter
	}
	return HarnessAgentLabel(adapter)
}

// agentProgram is the program's own name, or "" until a Worker says which one the agent runs.
func agentProgram(adapter string) string { return harnessAgentLabels[adapter] }

// agentNameTakenLocked says why an agent cannot have this name, or "". A mention finds an agent by its ID and by its
// name, and every program's name is the default of some agent, so those count too. people are the teammates' names.
func (h *Handler) agentNameTakenLocked(agent string, chosen agentName, people []string) string {
	const taken = "Another agent has this name."
	same := func(other string) bool { return chosen.Name != "" && strings.EqualFold(chosen.Name, other) }
	own := h.agentProgramLabelLocked(agent)
	for other := range h.harness.agents {
		if other != agent && (same(other) || same(h.agentLabelLocked(other)) || same(h.agentDefaultLabelLocked(other))) {
			return taken
		}
	}
	for other, name := range h.harness.names {
		if other == agent {
			continue
		}
		if same(other) || same(name.Name) {
			return taken
		}
		if chosen.Initials != "" && strings.EqualFold(chosen.Initials, name.Initials) {
			return "Another agent has these initials."
		}
	}
	for _, label := range harnessAgentLabels {
		if !same(label) {
			continue
		}
		if label == own {
			return "This is the name of the program."
		}
		return "This is the name of another program."
	}
	for _, word := range wordsForNoAgent {
		if same(word) {
			return "Factory uses this name already."
		}
	}
	for _, person := range people {
		if same(person) {
			return "A person has this name."
		}
	}
	return ""
}

// serveAgentName gives one agent a name and initials, and its texts when change has them. It changes nothing else, so
// it never disturbs the agent's model, confirmation or running check. The texts need the revision they were read with,
// so that nobody overwrites what someone else just wrote. A name alone does not, as in browsers from before the texts.
func (h *Handler) serveAgentName(w http.ResponseWriter, agent string, typed agentName, change agentTexts) {
	chosen, problem := cleanAgentName(typed)
	if problem == "" {
		problem = change.clean()
	}
	if problem != "" {
		writeError(w, 400, "invalid_request", problem)
		return
	}
	if change.Revision == "" && (change.Role != nil || change.Instructions != nil) {
		writeError(w, 400, "invalid_request", "Send the profile_revision of the agent with its responsibility or instructions.")
		return
	}
	people := h.peopleNames()
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	entry := h.harness.agents[agent]
	if entry == nil || agent == "" {
		writeError(w, 400, "invalid_request", "Unknown agent.")
		return
	}
	if entry.created.worker != "" && chosen.Name == "" {
		writeError(w, 400, "invalid_request", "Give the agent a name.")
		return
	}
	if strings.EqualFold(chosen.Name, h.agentDefaultLabelLocked(agent)) {
		chosen.Name = ""
	}
	if problem := h.agentNameTakenLocked(agent, chosen, people); problem != "" {
		writeError(w, 409, "name_taken", problem)
		return
	}
	previous := h.harness.names
	if change.Revision != "" && change.Revision != previous[agent].revision() {
		writeError(w, 409, "conflict", "Someone else changed this agent. Reload before trying again.")
		return
	}
	chosen.Role, chosen.Instructions = previous[agent].Role, previous[agent].Instructions
	if change.Role != nil {
		chosen.Role = *change.Role
	}
	if change.Instructions != nil {
		chosen.Instructions = *change.Instructions
	}
	h.harness.names = h.namesWithLocked(agent, chosen)
	if err := h.saveHarnessLocked(); err != nil {
		h.harness.names = previous
		writeError(w, 503, "unavailable", "The agent could not be saved.")
		return
	}
	writeJSON(w, 200, h.agentProfileLocked(agent))
}

// peopleNames lists what the teammates are called. People have their own lock, so read them before the harness lock.
func (h *Handler) peopleNames() []string {
	names := make([]string, 0, 8)
	for _, person := range h.people() {
		names = append(names, person.ID, person.Name, person.AccountName)
	}
	return names
}

// namesWithLocked returns the names with one agent's changed.
func (h *Handler) namesWithLocked(agent string, chosen agentName) map[string]agentName {
	next := make(map[string]agentName, len(h.harness.names)+1)
	for name, value := range h.harness.names {
		next[name] = value
	}
	if chosen == (agentName{}) {
		delete(next, agent)
	} else {
		next[agent] = chosen
	}
	// Names outlive an agent whose Worker is away. Only when there are too many do the unknown ones go.
	for name := range next {
		if _, known := h.harness.agents[name]; !known && len(next) > maxAgentNames {
			delete(next, name)
		}
	}
	return next
}

// readAgentNames reads the stored names. A name is only decoration, so an entry this version cannot use is left out
// instead of stopping the server.
func readAgentNames(data json.RawMessage) map[string]agentName {
	var stored map[string]json.RawMessage
	if len(data) > 0 && json.Unmarshal(data, &stored) != nil {
		log.Printf("harness: the stored agent names cannot be read, so the default names are used")
		return nil
	}
	agents := make([]string, 0, len(stored))
	for agent := range stored {
		agents = append(agents, agent)
	}
	sort.Strings(agents)
	names := make(map[string]agentName, len(stored))
	usedNames, usedInitials := map[string]bool{}, map[string]bool{}
	for _, agent := range agents {
		var entry agentName
		problem := "invalid entry"
		if json.Unmarshal(stored[agent], &entry) == nil {
			texts := agentTexts{Role: &entry.Role, Instructions: &entry.Instructions}
			if texts.clean() != "" {
				log.Printf("harness: a stored responsibility or instructions of an agent was left out because it cannot be used")
				entry.Role, entry.Instructions = "", ""
			}
			role, instructions := entry.Role, entry.Instructions
			entry, problem = cleanAgentName(entry)
			entry.Role, entry.Instructions = role, instructions
		}
		name := strings.ToLower(entry.Name)
		if problem != "" || agent == "" || !validAgentName(agent) || len(names) == maxAgentNames || usedNames[name] || usedInitials[entry.Initials] {
			log.Printf("harness: a stored agent name was left out because it cannot be used")
			continue
		}
		if entry == (agentName{}) {
			continue
		}
		usedNames[name], usedInitials[entry.Initials] = name != "", entry.Initials != ""
		names[agent] = entry
	}
	return names
}
