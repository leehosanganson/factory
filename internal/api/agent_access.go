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
// above all whether a result is good, stays closed.

// ActingAgent is the connected agent a request comes from.
type ActingAgent struct {
	ID   string // of its key
	Name string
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

func (route route) agentTakes(method string) bool {
	return route.agents != "" && slices.Contains(strings.Split(route.agents, ", "), method)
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
		credit := h.contribution(caller.ID, "")
		credit.Agent, credit.Label, credit.Direct = author.ID, agent.Name, true
		data, err := h.pages.Save(r.Context(), name, pagePath, content, "", projectsfolder.EncodeContributors([]projectsfolder.Contribution{credit}))
		h.writePage(w, name, data, err)
		return
	}
	if !h.live.canEdit(caller.ID) {
		writeLiveError(w, liveError(livepage.CodeReadOnly, "You may read this page but not edit it."))
		return
	}
	live, err := h.live.ensure(r.Context(), h.pages, name, pagePath)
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
	base, hash, err := readLivePage(r.Context(), h.pages, name, pagePath)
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
