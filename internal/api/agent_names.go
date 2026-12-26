package restapi

import (
	"encoding/json"
	"log"
	"net/http"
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
	maxAgentNames = maxHarnessAgents + 8
)

// agentName is what the admin calls one agent. An empty field means the default: the program's own name, and
// initials made from the name.
type agentName struct {
	Name     string `json:"name,omitempty"`
	Initials string `json:"initials,omitempty"`
}

// wordsForNoAgent are the words the app shows where it means no certain agent.
var wordsForNoAgent = []string{"Any agent", "Automatic", "Coding agent", "Factory"}

// cleanAgentName trims a typed name and its initials, and reports why they cannot be used, or "".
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

// agentLabelLocked is the one name of an agent people see: the admin's, or else its program's.
func (h *Handler) agentLabelLocked(name string) string {
	if chosen := h.harness.names[name].Name; chosen != "" {
		return chosen
	}
	return h.agentProgramLabelLocked(name)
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
		if other != agent && (same(other) || same(h.agentLabelLocked(other))) {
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
		if label != own && same(label) {
			return "This is the name of another program."
		}
	}
	for _, word := range wordsForNoAgent {
		if same(word) {
			return "Factory uses this name already."
		}
	}
	for _, person := range people {
		if same(person) {
			return "A teammate has this name."
		}
	}
	return ""
}

// serveAgentName gives one agent a name and initials. It changes nothing else, so it takes no revision and never
// disturbs the agent's model, confirmation or running check.
func (h *Handler) serveAgentName(w http.ResponseWriter, agent string, typed agentName) {
	chosen, problem := cleanAgentName(typed)
	if problem != "" {
		writeError(w, 400, "invalid_request", problem)
		return
	}
	// People have their own lock, so they are read before this one.
	people := make([]string, 0, 8)
	for _, person := range h.people() {
		people = append(people, person.ID, person.Name, person.AccountName)
	}
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	if _, known := h.harness.agents[agent]; !known || agent == "" {
		writeError(w, 400, "invalid_request", "Unknown agent.")
		return
	}
	if strings.EqualFold(chosen.Name, h.agentProgramLabelLocked(agent)) {
		chosen.Name = ""
	}
	if problem := h.agentNameTakenLocked(agent, chosen, people); problem != "" {
		writeError(w, 409, "name_taken", problem)
		return
	}
	previous := h.harness.names
	next := make(map[string]agentName, len(previous)+1)
	for name, value := range previous {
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
	h.harness.names = next
	if err := h.saveHarnessLocked(); err != nil {
		h.harness.names = previous
		writeError(w, 503, "unavailable", "The name could not be saved.")
		return
	}
	writeJSON(w, 200, map[string]string{"label": h.agentLabelLocked(agent), "initials": chosen.Initials})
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
			entry, problem = cleanAgentName(entry)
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
