package restweb

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/agentmcp"
	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// A person can connect their own agent, such as Claude. Factory gives them a key for it, which works only at
// agentMCPPath and which they can remove. The agent then acts as that person, within the limits in
// internal/api/agent_access.go. The person can also limit it to reading, or to one project.

const (
	agentsPath      = "/ui/api/v1/account/agents"
	agentRemovePath = "/ui/api/v1/account/agents/remove"
	agentMCPPath    = "/ui/api/mcp"

	agentKeyPrefix = "factory_"
	// limitedKeyPrefix starts the key of an agent with a limit. A Factory from before the limits does not know them and
	// would let the agent do everything; it refuses this key because of its length.
	limitedKeyPrefix = "factory_limited_"
	memoryKeyPrefix  = "factory_memory_" // Distinct length: older servers refuse this key before lookup.
	agentSecretSize  = 43
	// maxAgentCalls is how many requests a connected agent may send in a minute.
	maxAgentCalls = 120
	// agentUseStep is how old the saved time of the last use may get, so that not every call writes it.
	agentUseStep = time.Minute
)

// KeepAgentKeys lets people connect their agents and keeps the keys in store.
func (h *Handler) KeepAgentKeys(store restjobs.AgentKeyStore) { h.agentKeys = store }

func (h *Handler) removeAgentKeys(ctx context.Context, username string) error {
	if h.agentKeys == nil || username == "" {
		return nil
	}
	return h.agentKeys.RemoveAgentKeys(ctx, username)
}

// tidyAgentKeys removes the keys of an account whose keys already do not work.
func (h *Handler) tidyAgentKeys(ctx context.Context, username string) {
	if err := h.removeAgentKeys(ctx, username); err != nil {
		h.logf("the agent keys of account %s were not deleted: %v", h.accountDigest(username), err)
	}
}

type agentView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	// Access is memory, read or write.
	Access string `json:"access"`
	// Project is the only project the agent works in. It is left out for an agent of all projects, and when the person
	// cannot see that project now, which ProjectUnavailable says.
	Project            *agentProject `json:"project,omitempty"`
	ProjectUnavailable bool          `json:"project_unavailable,omitempty"`
	// LastUsedAt is left out until the agent has called Factory.
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

type agentProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// viewAgent shows a key to its owner. projects are the names of the projects they see now, by ID.
func viewAgent(key restjobs.AgentKey, projects map[string]string) agentView {
	view := agentView{ID: key.ID, Name: key.Name, CreatedAt: key.CreatedAt.UTC(), Access: key.Access}
	if key.Project != "" {
		if name, found := projects[key.Project]; found {
			view.Project = &agentProject{ID: key.Project, Name: name}
		} else {
			view.ProjectUnavailable = true
		}
	}
	if !key.LastUsedAt.IsZero() {
		used := key.LastUsedAt.UTC()
		view.LastUsedAt = &used
	}
	return view
}

// serveAgents lists, connects and disconnects the signed-in person's own agents.
func (h *Handler) serveAgents(w http.ResponseWriter, r *http.Request) {
	current, err := h.getSession(r)
	switch {
	case errors.Is(err, errSessionsUnavailable):
		writeAccountError(w, http.StatusServiceUnavailable, "session_unavailable", "Factory cannot check your sign-in right now. Try again.")
		return
	case err != nil:
		writeAccountError(w, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
		return
	case r.URL.RawQuery != "":
		http.NotFound(w, r)
		return
	case r.Method != http.MethodGet && (!validCSRF(r, current) || !sameOrigin(r)):
		writeAccountError(w, http.StatusForbidden, "request_rejected", "Request rejected.")
		return
	case h.mustChangePassword(current):
		writeAccountError(w, http.StatusForbidden, "password_change_required", "Choose a new password before using Factory.")
		return
	case current.kind == signInToken:
		writeAccountError(w, http.StatusForbidden, "account_required", "Sign in with your account to connect an agent.")
		return
	case h.agentKeys == nil:
		writeAccountError(w, http.StatusServiceUnavailable, "durable_store_required", "Connecting an agent needs a server that saves to SQLite or PostgreSQL.")
		return
	}
	switch {
	case r.URL.Path == agentsPath && r.Method == http.MethodGet:
		h.listAgents(w, r, current)
	case r.URL.Path == agentsPath && r.Method == http.MethodPost:
		h.connectAgent(w, r, current)
	case r.URL.Path == agentRemovePath && r.Method == http.MethodPost:
		h.disconnectAgent(w, r, current)
	default:
		http.NotFound(w, r)
	}
}

func writeAgentsUnavailable(w http.ResponseWriter) {
	writeAccountError(w, http.StatusServiceUnavailable, "agents_unavailable", "Factory cannot reach the connected agents right now. Try again.")
}

func (h *Handler) listAgents(w http.ResponseWriter, r *http.Request, current session) {
	keys, err := h.agentKeys.AgentKeys(r.Context(), current.principal.ID)
	if err != nil {
		writeAgentsUnavailable(w)
		return
	}
	var projects map[string]string
	if slices.ContainsFunc(keys, func(key restjobs.AgentKey) bool { return key.Project != "" }) {
		// Without the names the list still shows every agent, so that a person can always disconnect one.
		projects, _ = h.api.ProjectGroupTitles(r.Context(), current.principal)
	}
	agents := []agentView{}
	for _, key := range keys {
		agents = append(agents, viewAgent(key, projects))
	}
	// limits tells the web app that this server keeps to access and project_id.
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents, "limits": true})
}

func (h *Handler) connectAgent(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		Name string `json:"name"`
		// Access is read when it is left out.
		Access    string `json:"access"`
		ProjectID string `json:"project_id"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if !restjobs.ValidAgentKeyName(name) {
		writeAccountError(w, http.StatusBadRequest, "invalid_name", "Use a name of 1 to 40 characters, without a comma, @, < or >.")
		return
	}
	access := cmp.Or(input.Access, restjobs.AgentKeyRead)
	if access != restjobs.AgentKeyMemory && access != restjobs.AgentKeyRead && access != restjobs.AgentKeyWrite {
		writeAccountError(w, http.StatusBadRequest, "invalid_access", "Choose memory, read or write.")
		return
	}
	var projects map[string]string
	if input.ProjectID != "" {
		var err error
		if projects, err = h.api.ProjectGroupTitles(r.Context(), current.principal); err != nil {
			writeAgentsUnavailable(w)
			return
		}
		if _, found := projects[input.ProjectID]; !found {
			writeAccountError(w, http.StatusBadRequest, "project_unavailable", "This project is not available. Choose another one.")
			return
		}
	}
	id, idErr := randomValue()
	secret, secretErr := randomValue()
	if idErr != nil || secretErr != nil {
		writeAgentsUnavailable(w)
		return
	}
	text := agentKeyPrefix + secret
	if access == restjobs.AgentKeyMemory {
		text = memoryKeyPrefix + secret
	} else if access != restjobs.AgentKeyWrite || input.ProjectID != "" {
		text = limitedKeyPrefix + secret
	}
	key := restjobs.AgentKey{
		ID: id, Name: name, KeyHash: sessionHash(text), Kind: string(current.kind),
		PrincipalID: current.principal.ID, Username: current.username, Access: access, Project: input.ProjectID, CreatedAt: h.now().UTC(),
	}
	if current.kind == signInPassword {
		key.Credential = current.credential
	}
	err := h.agentKeys.CreateAgentKey(r.Context(), key)
	if errors.Is(err, restjobs.ErrAgentKeysFull) {
		writeAccountError(w, http.StatusConflict, "too_many_agents", "You have 10 connected agents. Disconnect one first.")
		return
	}
	if err != nil {
		writeAgentsUnavailable(w)
		return
	}
	// A reset removes the keys after it changed the account. One that this key slipped past shows here.
	if _, err := h.getSession(r); err != nil {
		if err := h.agentKeys.RemoveAgentKey(r.Context(), key.PrincipalID, key.ID); err != nil && !errors.Is(err, restjobs.ErrNotFound) {
			h.logf("the agent key of an ended sign-in was not deleted: %v", err)
		}
		writeAccountError(w, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
		return
	}
	h.logf("agent connected: account %s", h.accountDigest(current.username))
	// This is the only time the key itself is shown.
	writeJSON(w, http.StatusCreated, map[string]any{"agent": viewAgent(key, projects), "key": text})
}

func (h *Handler) disconnectAgent(w http.ResponseWriter, r *http.Request, current session) {
	var input struct {
		ID string `json:"id"`
	}
	if !decodeAccountBody(w, r, &input) {
		return
	}
	err := h.agentKeys.RemoveAgentKey(r.Context(), current.principal.ID, input.ID)
	if err != nil && !errors.Is(err, restjobs.ErrNotFound) {
		writeAgentsUnavailable(w)
		return
	}
	// An agent that is already gone is what the person asked for.
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}

// serveAgentMCP answers a connected agent. Its key is the only way in: cookies are not looked at.
func (h *Handler) serveAgentMCP(w http.ResponseWriter, r *http.Request) {
	// A web page that another site opened must not reach this, whatever key it holds.
	if len(r.Header.Values("Origin")) > 0 && !sameOrigin(r) {
		writeAccountError(w, http.StatusForbidden, "request_rejected", "Request rejected.")
		return
	}
	key, principal, err := h.agentCaller(r)
	if errors.Is(err, errSessionsUnavailable) {
		writeAccountError(w, http.StatusServiceUnavailable, "agents_unavailable", "Factory cannot check the key right now. Try again.")
		return
	}
	if err != nil {
		// Without WWW-Authenticate, which would send the agent looking for a sign-in page that Factory does not have.
		writeAccountError(w, http.StatusUnauthorized, "unauthorized", "This key does not work. Connect the agent again in Factory, under Your account.")
		return
	}
	if !h.countAgentCall(key.ID) {
		w.Header().Set("Retry-After", "60")
		writeAccountError(w, http.StatusTooManyRequests, "too_many_requests", "Too many requests. Wait a minute.")
		return
	}
	if now := h.now(); now.Sub(key.LastUsedAt) >= agentUseStep {
		if err := h.agentKeys.UseAgentKey(r.Context(), key.ID, now); err != nil {
			h.logf("the last use of a connected agent was not saved: %v", err)
		}
	}
	agentmcp.Serve(w, r, h.factoryFor(r, key, principal))
}

// agentCaller finds the key of a request and who its owner is now. The account is read at every request, so a key
// ends with it and never does more than its owner may do.
func (h *Handler) agentCaller(r *http.Request) (restjobs.AgentKey, restserver.Principal, error) {
	none, nobody := restjobs.AgentKey{}, restserver.Principal{}
	given := r.Header.Values("Authorization")
	if len(given) != 1 || h.agentKeys == nil {
		return none, nobody, errNoSession
	}
	scheme, text, _ := strings.Cut(given[0], " ")
	if !strings.EqualFold(scheme, "Bearer") || !agentKeyShape(text) {
		return none, nobody, errNoSession
	}
	key, err := h.agentKeys.AgentKey(r.Context(), sessionHash(text))
	if errors.Is(err, restjobs.ErrNotFound) {
		return none, nobody, errNoSession
	}
	if err != nil {
		return none, nobody, errSessionsUnavailable
	}
	// A key whose stored limits are unknown, or do not fit its form, allows nothing.
	prefix := limitedKeyPrefix
	switch key.Access {
	case restjobs.AgentKeyMemory:
		prefix = memoryKeyPrefix
	case restjobs.AgentKeyWrite:
		if key.Project == "" {
			prefix = agentKeyPrefix
		}
	case restjobs.AgentKeyRead:
	default:
		return none, nobody, errNoSession
	}
	if len(text) != len(prefix)+agentSecretSize || !strings.HasPrefix(text, prefix) {
		return none, nobody, errNoSession
	}
	principal, found := nobody, false
	switch signInKind(key.Kind) {
	case signInAccount:
		if h.accounts != nil {
			principal, found = h.accounts.Principal(key.Username)
		}
	case signInPassword:
		// A new password in the file is the only reset that this way of signing in has.
		if accounts := h.passwordAccounts(); accounts.CredentialCurrent(key.Username, key.Credential) {
			principal, found = accounts.Principal(key.Username)
		}
	case signInOff:
		principal, found = restserver.Principal{ID: h.operatorID, Role: "operator"}, h.front.opensWithoutSignIn(r)
	}
	if !found || principal.ID != key.PrincipalID {
		return none, nobody, errNoSession
	}
	return key, principal, nil
}

// agentKeyShape reports whether the text can be a key. The length tells the forms apart.
func agentKeyShape(text string) bool {
	return len(text) == len(memoryKeyPrefix)+agentSecretSize && strings.HasPrefix(text, memoryKeyPrefix) ||
		len(text) == len(agentKeyPrefix)+agentSecretSize && strings.HasPrefix(text, agentKeyPrefix) ||
		len(text) == len(limitedKeyPrefix)+agentSecretSize && strings.HasPrefix(text, limitedKeyPrefix)
}

// countAgentCall reports whether the agent may still call in this minute.
func (h *Handler) countAgentCall(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if minute := h.now().Truncate(time.Minute); h.agentCalls == nil || !minute.Equal(h.agentMinute) {
		h.agentCalls, h.agentMinute = map[string]int{}, minute
	}
	h.agentCalls[id]++
	return h.agentCalls[id] <= maxAgentCalls
}

func actingAgent(key restjobs.AgentKey) restapi.ActingAgent {
	return restapi.ActingAgent{ID: key.ID, Name: key.Name, MemoryOnly: key.Access == restjobs.AgentKeyMemory, ReadOnly: key.Access != restjobs.AgentKeyWrite, Project: key.Project}
}

// factoryFor is what the tools use for one request r. One tool can call the API many times, and each time the key is
// checked again, so an agent that was disconnected in between stops there.
func (h *Handler) factoryFor(r *http.Request, key restjobs.AgentKey, principal restserver.Principal) agentmcp.Factory {
	factory := agentmcp.Factory{
		// An agent of one project reads as a member, also for an admin.
		Person: principal.ID, Admin: principal.Role == "operator" && key.Project == "", Address: "https://" + r.Host + "/ui",
		ReadOnly: key.Access != restjobs.AgentKeyWrite, OneProject: key.Project != "", MemoryOnly: key.Access == restjobs.AgentKeyMemory,
		Memory: func(ctx context.Context, repository, project, query, id string) (string, error) {
			key, principal, err := h.agentCaller(r)
			if err != nil {
				return "", err
			}
			return h.api.AgentMemory(ctx, principal, actingAgent(key), restapi.MemoryRequest{Repository: repository, Project: project, Query: query, ID: id})
		},
		Remember: func(ctx context.Context, repository, project, title, text, replaces string) (string, bool, error) {
			// A Worker can be slow, so the key is looked up again before the page is made.
			caller := func() (restserver.Principal, restapi.ActingAgent, error) {
				key, principal, err := h.agentCaller(r)
				return principal, actingAgent(key), err
			}
			answer, kept, err := h.api.Remember(ctx, caller, restapi.Decision{Repository: repository, Project: project, Title: title, Text: text, Replaces: replaces})
			if errors.Is(err, errNoSession) {
				return "Not kept. This agent is not connected any more.", false, nil
			}
			return answer, kept, err
		},
		Folders: func() ([]string, error) {
			key, principal, err := h.agentCaller(r)
			if err != nil {
				return nil, err
			}
			return h.api.AgentFolders(principal, actingAgent(key))
		},
		Ticket: func(ctx context.Context, id string) (func(context.Context, string) error, int) {
			key, principal, err := h.agentCaller(r)
			if err != nil {
				return nil, keyRefusal(err)
			}
			link, err := h.api.AgentTicket(ctx, principal, actingAgent(key), id)
			switch {
			case errors.Is(err, restjobs.ErrNotFound):
				return nil, http.StatusNotFound
			case err != nil:
				return nil, http.StatusServiceUnavailable
			}
			return func(ctx context.Context, assetID string) error {
				if _, _, err := h.agentCaller(r); err != nil {
					return err
				}
				return link(ctx, assetID)
			}, 0
		},
		Call: func(ctx context.Context, method, path string, query url.Values, body any, revision int64) (int, []byte) {
			key, principal, err := h.agentCaller(r)
			if err != nil {
				return keyRefusal(err), []byte(`{"error":{"code":"key_refused","message":"Factory no longer accepts this key, or cannot check it now."}}`)
			}
			return h.callAsAgent(ctx, key, principal, method, path, query, body, revision)
		},
	}
	for _, agent := range h.api.AgentChoices() {
		factory.Agents = append(factory.Agents, agentmcp.Agent{Name: agent.Name, Label: agent.Label, Ready: agent.Ready})
	}
	return factory
}

func keyRefusal(err error) int {
	if errors.Is(err, errSessionsUnavailable) {
		return http.StatusServiceUnavailable
	}
	return http.StatusUnauthorized
}

// callAsAgent sends one request to the API inside this process, as the key's owner and marked as the agent's.
func (h *Handler) callAsAgent(ctx context.Context, key restjobs.AgentKey, principal restserver.Principal, method, path string, query url.Values, body any, revision int64) (int, []byte) {
	var sent bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&sent).Encode(body); err != nil {
			return http.StatusBadRequest, nil
		}
	}
	r, err := http.NewRequestWithContext(ctx, method, "/", &sent)
	if err != nil {
		return http.StatusBadRequest, nil
	}
	r.URL = &url.URL{Path: path, RawQuery: query.Encode()}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet {
		once, err := randomValue()
		if err != nil {
			return http.StatusServiceUnavailable, nil
		}
		r.Header.Set("Idempotency-Key", once)
	}
	if revision > 0 {
		r.Header.Set("If-Match", `"`+strconv.FormatInt(revision, 10)+`"`)
	}
	answer := &agentAnswer{header: http.Header{}}
	h.api.ServeAgent(answer, r, principal, actingAgent(key))
	if answer.status == 0 {
		answer.status = http.StatusOK
	}
	return answer.status, answer.body.Bytes()
}

// agentAnswer keeps what the API answers, for a tool to read.
type agentAnswer struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (a *agentAnswer) Header() http.Header { return a.header }

func (a *agentAnswer) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
}

func (a *agentAnswer) Write(data []byte) (int, error) {
	a.WriteHeader(http.StatusOK)
	return a.body.Write(data)
}
