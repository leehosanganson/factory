package restapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// An agent that a person connected, such as their own Claude, acts as that person: it sees what they see. It may do
// less. A route is closed to it unless route.agents or agentNotebookRoutes opens it, and what a person has to decide,
// above all whether a result is good, stays closed. The person can limit an agent further, to reading or to one project.
// A limited agent gets only what agentReadRoutes or agentProjectRoutes lists, so a new route stays closed to it.

// ActingAgent is the connected agent a request comes from.
type ActingAgent struct {
	ID   string // of its key
	Name string
	// ReadOnly allows it no change.
	ReadOnly bool
	// MemoryOnly closes all REST routes. The memory tools use AgentMemory and Remember directly.
	MemoryOnly bool
	// Project is the ID of the only project it works in, or empty for all that its person may open.
	Project string

	person restserver.Principal // whom it acts for, set by ServeAgent
}

// agentScope is the one project that an agent works in. person decides, with their real role, what of it can be seen.
type agentScope struct {
	person  restserver.Principal
	project string
}

func (agent ActingAgent) scope() *agentScope {
	if agent.Project == "" {
		return nil
	}
	return &agentScope{person: agent.person, project: agent.Project}
}

type actingAgentContextKey struct{}

// WithAgent marks a request as coming from a person's connected agent. It only takes rights away.
func WithAgent(ctx context.Context, agent ActingAgent) context.Context {
	return context.WithValue(ctx, actingAgentContextKey{}, agent)
}

func actingAgent(r *http.Request) (ActingAgent, bool) {
	agent, ok := r.Context().Value(actingAgentContextKey{}).(ActingAgent)
	return agent, ok
}

// agentNotebookRoutes opens notebook routes to connected agents: the methods by the pattern in notebookRoutes.
var agentNotebookRoutes = map[string]string{
	"":                    "GET, POST",
	"search":              "GET",
	"{name}/pages":        "GET",
	"{name}/pages/{file}": "GET, PUT",
}

// agentReadRoutes are the routes of an agent that may only read.
var agentReadRoutes = map[string]string{
	"/v1/threads/{id}/blockers":                "GET",
	"/v1/notifications":                        "GET",
	"/v1/people":                               "GET",
	"/v1/digest":                               "GET",
	"/v1/project-groups":                       "GET",
	"/v1/goals":                                "GET",
	"/v1/goals/{id}":                           "GET",
	"/v1/calendar":                             "GET",
	"/v1/events/{id}":                          "GET",
	"/v1/schedules":                            "GET",
	"/v1/schedules/{id}":                       "GET",
	"/v1/schedules/{id}/runs":                  "GET",
	"/v1/threads":                              "GET",
	"/v1/threads/{id}":                         "GET",
	"/v1/threads/{id}/tasks":                   "GET",
	threadEntriesPath:                          "GET",
	"/v1/threads/{id}/proof/{key}":             "GET",
	"/v1/jobs/{id}":                            "GET",
	"/v1/folder/notebooks":                     "GET",
	"/v1/folder/notebooks/search":              "GET",
	"/v1/folder/notebooks/{name}/pages":        "GET",
	"/v1/folder/notebooks/{name}/pages/{file}": "GET",
}

// agentProjectRoutes are the routes of an agent that works in one project. Each reads and changes through a viewer,
// which holds the agent to its project. Left out is what answers about several projects at once, and what makes or
// moves a project or a notebook.
var agentProjectRoutes = map[string]string{
	"/v1/threads/{id}/blockers":                "GET",
	"/v1/threads/{id}/blockers/{blocker_id}":   "PUT, DELETE",
	"/v1/people":                               "GET",
	"/v1/project-groups":                       "GET",
	"/v1/goals":                                "GET, POST",
	"/v1/goals/{id}":                           "GET, PUT",
	"/v1/threads":                              "GET, POST",
	"/v1/threads/{id}":                         "GET",
	"/v1/threads/{id}/tasks":                   "GET, POST",
	"/v1/threads/{id}/tasks/start":             "POST",
	"/v1/threads/{id}/tasks/stop":              "POST",
	"/v1/threads/{id}/tasks/{task}/retry":      "POST",
	threadEntriesPath:                          "GET",
	"/v1/threads/{id}/proof/{key}":             "GET",
	"/v1/threads/{id}/comments":                "POST",
	"/v1/threads/{id}/complete":                "POST",
	"/v1/threads/{id}/goal":                    "PUT",
	"/v1/threads/{id}/owner":                   "PUT",
	"/v1/threads/{id}/agent":                   "PUT",
	"/v1/threads/{id}/due-date":                "PUT",
	"/v1/threads/{id}/position":                "PUT",
	"/v1/threads/{id}/priority":                "PUT",
	"/v1/threads/{id}/labels":                  "PUT",
	"/v1/threads/{id}/criteria":                "POST",
	"/v1/threads/{id}/criteria/{cid}":          "PUT, DELETE",
	"/v1/threads/{id}/criteria/{cid}/position": "PUT",
	"/v1/threads/{id}/assets/{asset_id}":       "PUT, DELETE",
	"/v1/jobs/{id}":                            "GET",
	"/v1/jobs/{id}/cancel":                     "POST",
	"/v1/folder/notebooks":                     "GET",
	"/v1/folder/notebooks/search":              "GET",
	"/v1/folder/notebooks/{name}/pages":        "GET",
	"/v1/folder/notebooks/{name}/pages/{file}": "GET, PUT",
}

func listsMethod(methods, method string) bool {
	return methods != "" && slices.Contains(strings.Split(methods, ", "), method)
}

// refusal says why the agent may not use a route that is open to other connected agents, or is empty when it may.
func (agent ActingAgent) refusal(path, method string, caller restserver.Principal) string {
	switch {
	case agent.MemoryOnly:
		return "This agent may only use project memory."
	case agent.ReadOnly && !listsMethod(agentReadRoutes[path], method):
		return "This agent may only read."
	case agent.Project != "" && (caller.Role != "submitter" || !listsMethod(agentProjectRoutes[path], method)):
		return "This agent works in one project and cannot do this."
	}
	return ""
}

// callerFor is who the API answers for the agent. In one project that is never an admin: an admin's reads look at no
// project access, and so would not stop at the project.
func (h *Handler) callerFor(person restserver.Principal, agent ActingAgent) restserver.Principal {
	if person.Role == "operator" {
		person.ID = h.config.DashboardOperatorID
	}
	if agent.Project != "" {
		person.Role = "submitter"
	}
	return person
}

// ServeAgent answers a request of the person's connected agent, within the limits the person gave it.
func (h *Handler) ServeAgent(w http.ResponseWriter, r *http.Request, person restserver.Principal, agent ActingAgent) {
	agent.person = person
	r = r.WithContext(WithAgent(r.Context(), agent))
	if caller := h.callerFor(person, agent); caller.Role == "operator" {
		h.ServeAsDashboardOperator(w, r)
	} else {
		h.ServeAsDashboardSubmitter(w, r, caller)
	}
}

func (route route) agentTakes(method string) bool {
	return listsMethod(route.agents, method)
}

func writeAgentRefusal(w http.ResponseWriter, message string) {
	writeError(w, http.StatusForbidden, "agent_not_allowed", message)
}

// agentMayComplete reports whether a connected agent may close the ticket. Closing one with a result accepts it, which
// a person does. It returns the last run it looked at, so that a run started meanwhile stops the closing. A refusal is
// written here.
func (h *Handler) agentMayComplete(w http.ResponseWriter, person viewer, threadID string) (latest string, ok bool) {
	snapshot, err := person.OwnThread(threadID)
	if err != nil {
		h.writeManagerError(w, err)
		return "", false
	}
	if slices.ContainsFunc(snapshot.Jobs, func(job restjobs.Snapshot) bool {
		return !job.Status.Terminal() || job.Status == restjobs.StatusSucceeded
	}) {
		writeAgentRefusal(w, "This ticket has work on it. A person decides about its result in Factory.")
		return "", false
	}
	if len(snapshot.Jobs) == 0 {
		return restjobs.NoRun, true
	}
	return snapshot.Jobs[len(snapshot.Jobs)-1].ID, true
}

type proposedPageResponse struct {
	// Suggested is how many changes now wait on the page for a person.
	Suggested int `json:"suggested"`
}

// agentPage saves what a connected agent wrote. It makes a new page at once. Its change to a page that exists becomes
// suggestions, which a person keeps or drops on the page.
func (h *Handler) agentPage(w http.ResponseWriter, r *http.Request, name, pagePath, content, baseHash string, caller restserver.Principal, agent ActingAgent) {
	author := livepage.User{ID: "connected-" + agent.ID, Name: agent.Name, Kind: livepage.KindAgent}
	if person := h.PersonName(caller.ID); person != caller.ID {
		// A page's history keeps no name with these marks.
		author.Name += ", for " + strings.Join(strings.Fields(strings.NewReplacer("@", " ", "<", " ", ">", " ").Replace(person)), " ")
	}
	if baseHash == "" {
		data, err := h.newAgentPage(r.Context(), name, pagePath, content, caller.ID, agent)
		h.writePage(w, name, data, err)
		return
	}
	if !h.live.canEdit(caller.ID) {
		writeLiveError(w, liveError(livepage.CodeReadOnly, "You may read this page but not edit it."))
		return
	}
	key, err := h.livePageKey(r.Context(), name, pagePath)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	live, err := h.live.ensure(r.Context(), h.pages, name, key)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	h.live.clock.AfterFunc(liveDropAfter, func() { h.dropLiveIfIdle(live) })
	// What people typed since the last save is saved first, so the agent never proposes over text it did not read.
	if _, err := h.checkpointLive(r.Context(), live, false); err != nil {
		writeLiveError(w, err)
		return
	}
	base, hash, err := readLivePage(r.Context(), h.pages, name, key)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	if hash != baseHash {
		writePageAnswer(w, nil, projectsfolder.ErrPageChanged)
		return
	}
	inputs := livepage.LineSuggestions(base, content)
	var added []livepage.Suggestion
	rev, found := live.session.SavedRev(textHash(base))
	if found {
		added, err = live.session.AddSuggestions(author, "", rev, inputs)
	}
	if !found || err != nil && !errors.Is(err, livepage.ErrTooManySuggestions) {
		added, err = live.session.AddSuggestionsOnText(author, "", base, inputs)
	}
	if errors.Is(err, livepage.ErrTooManySuggestions) {
		writeError(w, http.StatusConflict, "too_many_suggestions", "This page already has many suggestions. Someone has to decide about them first.")
		return
	}
	if err != nil {
		writeLiveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, proposedPageResponse{Suggested: len(added)})
}
