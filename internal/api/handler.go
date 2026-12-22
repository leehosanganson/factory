// Package restapi implements the authenticated, executor-independent REST API.
package restapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/server"
)

// Config contains request bounds and the configured repository aliases exposed
// to callers. Ready must report whether the server is accepting requests; a nil
// callback is not ready.
const (
	maxRequestBodyBytes     = 2 << 20
	maxTaskBytes            = 256 << 10
	eventStreamConcurrency  = 16
	eventStreamPollInterval = 250 * time.Millisecond
	eventStreamHeartbeat    = 15 * time.Second
	eventStreamMaxLifetime  = 25 * time.Second
	eventStreamWriteTimeout = 2 * time.Second
	submitterCursorTTL      = 15 * time.Minute
	submitterCursorCapacity = 10000
)

// Config bounds requests and exposes only operator-approved repository aliases.
type Config struct {
	HarnessSettingsFile string
	// HelperInProcess is true when this server runs its own workers, which send no harness reports.
	HelperInProcess bool
	// ModelKeysFile stores browser-entered API keys sealed with ModelKeySecret.
	ModelKeysFile  string
	ModelKeySecret restserver.ModelKeySecret
	// PhoneAlertsFile stores the operator's alert link, sealed with ModelKeySecret.
	PhoneAlertsFile string
	// BrowserPushFile stores browser push subscriptions and the server's push
	// signing key, sealed with ModelKeySecret.
	BrowserPushFile string
	// GitHubTokenFile stores the operator's GitHub token sealed with
	// ModelKeySecret. GitHubProjectsFile lists the repositories connected from
	// the browser; set both or neither.
	GitHubTokenFile    string
	GitHubProjectsFile string
	// GitLinkProjectsFile lists public repositories added from an https link.
	// It needs no token, so it is set on its own; empty turns the feature off.
	GitLinkProjectsFile string
	// GitHubProjectsRemote offers connected projects only when a remote Worker
	// can claim them. Set it when the remote Worker API is enabled and the
	// in-process executor is off, so no Worker is left without a way to run them.
	GitHubProjectsRemote bool
	// DownloadsDir keeps the zip of each change the Worker sends for a
	// project without GitHub, so its owner can download it.
	DownloadsDir           string
	MaxRequestBodyBytes    int
	MaxTaskBytes           int
	RepositoryAliases      map[string]struct{}
	Ready                  func() bool
	ExecutionReady         func() bool
	RequireWorkerReadiness bool
	ReadyError             func(context.Context) error
	ReconcileProvider      func(context.Context, string) error
	ResolveInterrupted     func(context.Context, string, restjobs.InterruptedDisposition) error
	CancelJob              func(context.Context, string) (restjobs.Snapshot, error)
	DashboardOperatorID    string
	ProviderBackend        string
	GitHubReviewer         *restprovider.GitHubPublisher
	GitHubWebhook          GitHubWebhookConfig
	RemoteWorkerAPI        *RemoteWorkerAPIConfig
	WorkerMappingStatus    func() restserver.WorkerMappingStatus

	// People names the configured principals. Owners are chosen from the enabled
	// submitters and operators here, and their names are shown to teammates.
	People []Person
	// LivePeople, when set, returns the current people instead of People, for
	// accounts that change while the server runs.
	LivePeople func() []Person
}

// Handler serves the REST API using the supplied manager and immutable API key.
// GitHubWebhookConfig is the runtime-validated issue webhook admission policy.
type GitHubWebhookConfig struct {
	Secret       []byte
	TriggerLabel string
	Sources      map[string]string
	Owners       map[string]string
	Generations  map[string]int64
}

// RemoteWorkerAPIConfig enables the separate shared-secret Worker pull API.
type RemoteWorkerAPIConfig struct {
	PublicationPolicies map[string]restjobs.RemotePublicationPolicy
	Secret              []byte
	Authenticate        func(string) bool
	Store               RemoteWorkerStore
}

type Handler struct {
	commentRate commentLimiter
	// combineMu serializes combine admissions, so the run count and the admission of a new run
	// happen together. One Controller admits all combine jobs, so one lock is enough.
	combineMu sync.Mutex

	harness  harnessState
	alerts   *phoneAlerts
	push     *browserPush
	github   *githubConnect
	gitLinks *gitLinks
	folders  *folderRegistry
	// notebooks holds the calls the Worker runs against notebook folders.
	notebooks *notebookRegistry
	// pages reads and writes notebook pages; it runs through notebooks unless a test replaces it.
	pages notebookPages
	// live holds the live sessions of the pages people have open.
	live *livePages
	// results reads agent results for delegations; nil runs through the Worker.
	results delegationResults
	// projectAddMu serializes adding a GitHub or link project, so two adds
	// cannot pick the same alias.
	projectAddMu     sync.Mutex
	downloads        *jobDownloads
	manager          restjobs.Manager
	key              restserver.APIKey
	config           Config
	readiness        *readinessGate
	eventStreams     chan struct{}
	cursorMu         sync.Mutex
	cursors          map[string]submitterCursor
	cursorKeys       map[submitterCursorKey]string
	now              func() time.Time
	workerReadyMu    sync.Mutex
	workerReadyUntil time.Time
	// merging holds the Threads with a merge in flight, so one Approve runs at a time per Thread.
	mergeMu sync.Mutex
	merging map[string]struct{}
}

type submitterCursorKey struct {
	principalID string
	kind        string
	after       uint64
	snapshot    uint64
}

type submitterCursor struct {
	principalID string
	kind        string
	after       uint64
	snapshot    uint64
	expiresAt   time.Time
}

type submitterJobPage struct {
	Jobs       []restjobs.JobSummary `json:"jobs"`
	HasMore    bool                  `json:"has_more"`
	NextCursor string                `json:"next_cursor"`
}

type workerSessionPageResponse struct {
	Sessions      []restjobs.WorkerSessionSummary `json:"sessions"`
	HasMore       bool                            `json:"has_more"`
	NextCreatedAt *time.Time                      `json:"next_created_at,omitempty"`
	NextID        string                          `json:"next_id,omitempty"`
}

var _ http.Handler = (*Handler)(nil)

// New validates the injectable handler configuration and constructs a handler.
func New(manager restjobs.Manager, key restserver.APIKey, config Config) (*Handler, error) {
	if manager == nil || config.MaxRequestBodyBytes < 1 || config.MaxRequestBodyBytes > maxRequestBodyBytes || config.MaxTaskBytes < 1 || config.MaxTaskBytes > maxTaskBytes || config.MaxTaskBytes > config.MaxRequestBodyBytes || len(config.RepositoryAliases) == 0 {
		return nil, errors.New("invalid REST API handler configuration")
	}
	if config.RemoteWorkerAPI != nil && (config.RemoteWorkerAPI.Store == nil || config.RemoteWorkerAPI.Authenticate == nil && len(config.RemoteWorkerAPI.Secret) < 32) {
		return nil, errors.New("invalid remote Worker API configuration")
	}
	aliases := make(map[string]struct{}, len(config.RepositoryAliases))
	for alias := range config.RepositoryAliases {
		if strings.TrimSpace(alias) != alias || alias == "" {
			return nil, errors.New("invalid REST API handler configuration")
		}
		aliases[alias] = struct{}{}
	}
	config.RepositoryAliases = aliases
	h := &Handler{manager: manager, key: key, config: config, eventStreams: make(chan struct{}, eventStreamConcurrency), cursors: make(map[string]submitterCursor), cursorKeys: make(map[submitterCursorKey]string), now: time.Now, folders: newFolderRegistry(time.Now), notebooks: newNotebookRegistry(time.Now)}
	h.pages = workerPages{h: h}
	h.live = newLivePages(systemLiveClock{})
	if store, ok := manager.(restjobs.LivePageStore); ok {
		h.live.store = store
	}
	h.readiness = newReadinessGate(h.probeReadiness)
	if err := h.loadHarnessSettings(); err != nil {
		return nil, err
	}
	if config.ModelKeysFile != "" {
		secret, ok := config.ModelKeySecret.Key()
		if !ok {
			return nil, errors.New("model keys need a model key secret")
		}
		store, err := newModelKeyStore(config.ModelKeysFile, secret)
		if err != nil {
			return nil, err
		}
		keys, err := store.load()
		if err != nil {
			return nil, err
		}
		h.harness.keyStore, h.harness.keys = store, keys
	}
	if config.PhoneAlertsFile != "" {
		secret, ok := config.ModelKeySecret.Key()
		if !ok {
			return nil, errors.New("phone alerts need a model key secret")
		}
		alerts, err := newPhoneAlerts(config.PhoneAlertsFile, secret)
		if err != nil {
			return nil, err
		}
		h.alerts = alerts
	}
	if config.BrowserPushFile != "" {
		secret, ok := config.ModelKeySecret.Key()
		if !ok {
			return nil, errors.New("browser notifications need a model key secret")
		}
		push, err := newBrowserPush(config.BrowserPushFile, secret)
		if err != nil {
			return nil, err
		}
		h.push = push
	}
	if (config.GitHubTokenFile == "") != (config.GitHubProjectsFile == "") {
		return nil, errors.New("GitHub token and project files must be set together")
	}
	if config.GitHubTokenFile != "" {
		secret, ok := config.ModelKeySecret.Key()
		if !ok {
			return nil, errors.New("GitHub connection needs a model key secret")
		}
		github, err := newGitHubConnect(config.GitHubTokenFile, config.GitHubProjectsFile, secret, aliases)
		if err != nil {
			return nil, err
		}
		h.github = github
	}
	if config.GitLinkProjectsFile != "" {
		links, err := newGitLinks(config.GitLinkProjectsFile)
		if err != nil {
			return nil, err
		}
		h.gitLinks = links
	}
	if config.DownloadsDir != "" {
		downloads, err := newJobDownloads(config.DownloadsDir)
		if err != nil {
			return nil, err
		}
		h.downloads = downloads
	}
	if err := h.restoreLiveDelegations(); err != nil {
		return nil, err
	}
	return h, nil
}

// readinessError reports why a request must be refused, or nil when the server
// is ready. See readinessGate for how concurrent checks share one probe.
func (h *Handler) readinessError(ctx context.Context) error {
	if h.config.Ready == nil {
		return nil
	}
	if !h.config.Ready() {
		return errors.New("server not ready")
	}
	return h.readiness.Check(ctx)
}

func (h *Handler) probeReadiness(ctx context.Context) error {
	if h.config.ReadyError != nil {
		return h.config.ReadyError(ctx)
	}
	return nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.config.RemoteWorkerAPI != nil && isRemoteWorkerPath(r.URL.Path) {
		h.serveRemoteWorkerHTTP(w, r)
		return
	}
	h.serveHTTP(w, r, nil)
}

// ServeAsDashboardOperator serves the allowlisted embedded dashboard routes.
func (h *Handler) ServeAsDashboardOperator(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/operations" && (r.URL.RawQuery != "" || r.URL.ForceQuery) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if h.config.DashboardOperatorID == "" || r.URL.EscapedPath() != r.URL.Path || isThreadsPath(r.URL.Path) && r.URL.RawQuery != "" && r.URL.Path != "/v1/threads" && !IsEntriesPath(r.URL.Path) || !dashboardRoute(r.URL.Path, r.Method) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), dashboardOperatorContextKey{}, true))
	h.serveHTTP(w, r, &restserver.Principal{ID: h.config.DashboardOperatorID, Role: "operator"})
}

// ServeAsDashboardSubmitter dispatches the browser's user-work allowlist as a
// trusted named submitter. The caller must resolve identity before invoking it.
func (h *Handler) ServeAsDashboardSubmitter(w http.ResponseWriter, r *http.Request, principal restserver.Principal) {
	if principal.ID == "" || principal.Role != "submitter" || r.URL.EscapedPath() != r.URL.Path || !dashboardSubmitterRoute(r.URL.Path, r.Method) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), dashboardSubmitterContextKey{}, true))
	h.serveHTTP(w, r, &principal)
}

type dashboardSubmitterContextKey struct{}

func isDashboardSubmitter(r *http.Request) bool {
	value, _ := r.Context().Value(dashboardSubmitterContextKey{}).(bool)
	return value
}

func dashboardSubmitterRoute(path, method string) bool {
	if isNotebookPath(path) {
		return notebookRouteAllowed(path, method)
	}
	if isTemplatesPath(path) {
		return templateRouteAllowed(path, method)
	}
	if isGoalsPath(path) || isThreadGoalPath(path) {
		return goalRouteAllowed(path, method)
	}
	if path == "/v1/threads" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if path == "/v1/digest" {
		return method == http.MethodGet
	}
	if path == "/v1/people" {
		return method == http.MethodGet
	}
	if path == "/v1/notifications" {
		return method == http.MethodGet
	}
	if path == "/v1/browser-push" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/v1/threads/") {
		parts := strings.Split(strings.TrimPrefix(path, "/v1/threads/"), "/")
		return len(parts) == 1 && parts[0] != "" && method == http.MethodGet ||
			DiscussionRoute(parts, method) || len(parts) == 2 && parts[0] != "" && (parts[1] == "jobs" || parts[1] == "merge") && method == http.MethodPost ||
			len(parts) == 2 && parts[0] != "" && (parts[1] == "owner" || parts[1] == "due-date" || parts[1] == "agent") && method == http.MethodPut
	}
	if strings.HasPrefix(path, "/v1/jobs/") {
		parts := strings.Split(strings.TrimPrefix(path, "/v1/jobs/"), "/")
		if method == http.MethodPost {
			return len(parts) == 2 && parts[0] != "" && parts[1] == "cancel"
		}
		return method == http.MethodGet && (len(parts) == 1 && parts[0] != "" || len(parts) == 2 && parts[0] != "" && (parts[1] == "download" || parts[1] == "files"))
	}
	return false
}

type dashboardOperatorContextKey struct{}

func isDashboardOperator(r *http.Request) bool {
	value, _ := r.Context().Value(dashboardOperatorContextKey{}).(bool)
	return value
}

func dashboardRoute(path, method string) bool {
	if isProjectChecksPath(path) {
		return projectChecksRoute(path, method)
	}
	if isGitHubPath(path) {
		return githubDashboardRoute(path, method)
	}
	if isGitLinkPath(path) {
		return gitLinkDashboardRoute(path, method)
	}
	if isFolderPath(path) {
		return folderDashboardRoute(path, method)
	}
	if isIntakePath(path) {
		return intakeDashboardRoute(path, method)
	}
	if path == "/v1/harness" || path == "/v1/phone-alerts" || path == "/v1/browser-push" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if path == "/v1/worker-sessions" || path == "/v1/operations" || path == "/v1/digest" || path == "/v1/people" || path == "/v1/notifications" {
		return method == http.MethodGet
	}
	if isTemplatesPath(path) {
		return templateRouteAllowed(path, method)
	}
	if isGoalsPath(path) || isThreadGoalPath(path) {
		return goalRouteAllowed(path, method)
	}
	if path == "/v1/schedules" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/v1/schedules/") {
		parts := strings.Split(strings.TrimPrefix(path, "/v1/schedules/"), "/")
		if len(parts) == 1 && parts[0] != "" {
			return method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete
		}
		return len(parts) == 2 && parts[0] != "" && (parts[1] == "runs" && method == http.MethodGet || parts[1] == "run" && method == http.MethodPost)
	}
	if path == "/v1/jobs" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if path == "/v1/threads" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/v1/threads/") {
		parts := strings.Split(strings.TrimPrefix(path, "/v1/threads/"), "/")
		return (len(parts) == 1 && parts[0] != "" && method == http.MethodGet) ||
			DiscussionRoute(parts, method) || (len(parts) == 2 && parts[0] != "" && (parts[1] == "jobs" || parts[1] == "complete" || parts[1] == "merge") && method == http.MethodPost) ||
			(len(parts) == 2 && parts[0] != "" && (parts[1] == "owner" || parts[1] == "due-date" || parts[1] == "agent") && method == http.MethodPut)
	}
	if !strings.HasPrefix(path, "/v1/jobs/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, "/v1/jobs/"), "/")
	if len(parts) == 1 && parts[0] != "" {
		return method == http.MethodGet
	}
	return len(parts) == 2 && parts[0] != "" && ((parts[1] == "history" || parts[1] == "events" || parts[1] == "download" || parts[1] == "files") && method == http.MethodGet || parts[1] == "cancel" && method == http.MethodPost)
}

func (h *Handler) serveHTTP(w http.ResponseWriter, r *http.Request, authenticated *restserver.Principal) {
	if r.URL.Path == "/healthz" && r.URL.EscapedPath() == "/healthz" {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	if r.URL.Path == "/readyz" && r.URL.EscapedPath() == "/readyz" {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if h.config.Ready == nil || h.readinessError(r.Context()) != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
		} else {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
		}
		return
	}
	if h.readinessError(r.Context()) != nil {
		writeError(w, http.StatusServiceUnavailable, "not_ready", "The server is not accepting requests.")
		return
	}

	if r.URL.Path == githubIssueWebhookPath {
		if r.URL.EscapedPath() != r.URL.Path {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
			return
		}
		h.receiveGitHubIssueWebhook(w, r)
		return
	}
	if !isJobsPath(r.URL.Path) && !isThreadsPath(r.URL.Path) && !isSchedulesPath(r.URL.Path) && !isTemplatesPath(r.URL.Path) && !isGoalsPath(r.URL.Path) && r.URL.Path != "/v1/operations" && r.URL.Path != "/v1/digest" && r.URL.Path != "/v1/people" && r.URL.Path != "/v1/notifications" && r.URL.Path != "/v1/worker-sessions" && r.URL.Path != "/v1/harness" && r.URL.Path != "/v1/phone-alerts" && r.URL.Path != "/v1/browser-push" && !isGitHubPath(r.URL.Path) && !isGitLinkPath(r.URL.Path) && !isFolderPath(r.URL.Path) && !isIntakePath(r.URL.Path) && !isProjectChecksPath(r.URL.Path) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	var caller restserver.Principal
	if authenticated != nil {
		caller = *authenticated
	} else {
		var ok bool
		caller, ok = h.authenticate(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "Authentication is required.")
			return
		}
	}
	if r.URL.EscapedPath() != r.URL.Path {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}

	path := r.URL.Path
	if caller.Role == "submitter" && (!submitterRoute(path, r.Method) || path == "/v1/worker-sessions") || caller.Role == "operator" && strings.HasPrefix(path, "/v1/schedules") && !operatorScheduleRoute(path) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if !h.executionReady() && r.Method == http.MethodPost && (path == "/v1/jobs" || path == "/v1/threads" || strings.HasSuffix(path, "/jobs") || path == "/v1/schedules" || isScheduleRunPath(path)) {
		writeError(w, http.StatusServiceUnavailable, "execution_not_ready", "Configure and validate Worker credentials before submitting work.")
		return
	}
	switch {
	case isGitHubPath(path):
		if !isDashboardOperator(r) {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		h.serveGitHub(w, r)
	case isGitLinkPath(path):
		if !isDashboardOperator(r) {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		h.serveGitLinks(w, r)
	case isFolderPath(path):
		if !isDashboardOperator(r) && !(isDashboardSubmitter(r) && isNotebookPath(path)) {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		h.serveFolder(w, r, caller.ID)
	case isProjectChecksPath(path):
		alias, ok := projectChecksAlias(path)
		if !ok || !isDashboardOperator(r) {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		h.serveProjectChecks(w, r, alias)
	case isIntakePath(path):
		if !isDashboardOperator(r) {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		h.serveIntake(w, r)
	case path == "/v1/harness":
		if caller.Role != "operator" {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		h.serveHarnessSettings(w, r)
	case path == "/v1/phone-alerts":
		if caller.Role != "operator" {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		h.servePhoneAlerts(w, r, caller.ID)
	case path == "/v1/browser-push":
		// Push subscriptions belong to the dashboard; API tokens have no browser.
		if !isDashboardOperator(r) && !isDashboardSubmitter(r) {
			writeError(w, 404, "not_found", "Resource not found.")
			return
		}
		h.serveBrowserPush(w, r, caller.ID)
	case path == "/v1/worker-sessions":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		h.listWorkerSessions(w, r)
	case path == "/v1/notifications":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		h.listNotifications(w, r, caller.ID)
	case path == "/v1/operations":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		h.getOperations(w, r)
	case path == "/v1/digest":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		h.getDigest(w, r, caller)
	case path == "/v1/people":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		h.listPeople(w)
	case path == "/v1/threads":
		if r.Method == http.MethodGet {
			if caller.Role == "submitter" {
				h.listThreadsForPrincipal(w, r, caller.ID)
			} else {
				h.listThreads(w, r, caller)
			}
			return
		}
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
			return
		}
		h.createThread(w, r, caller)
	case strings.HasPrefix(path, "/v1/threads/"):
		tail := strings.TrimPrefix(path, "/v1/threads/")
		parts := strings.Split(tail, "/")
		if len(parts) == 1 && parts[0] != "" {
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			h.getThread(w, r, parts[0], caller)
			return
		}
		if len(parts) == 2 && parts[0] != "" && (parts[1] == "entries" || parts[1] == "comments") {
			h.discussion(w, r, parts[0], parts[1], caller)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "jobs" {
			if r.Method != http.MethodPost {
				methodNotAllowed(w, http.MethodPost)
				return
			}
			h.addThreadJob(w, r, parts[0], caller)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "goal" {
			if r.Method != http.MethodPut {
				methodNotAllowed(w, http.MethodPut)
				return
			}
			h.setThreadGoal(w, r, parts[0], caller)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "owner" {
			if r.Method != http.MethodPut {
				methodNotAllowed(w, http.MethodPut)
				return
			}
			h.assignThreadOwner(w, r, parts[0], caller)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "agent" {
			if r.Method != http.MethodPut {
				methodNotAllowed(w, http.MethodPut)
				return
			}
			h.assignThreadAgent(w, r, parts[0], caller)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "due-date" {
			if r.Method != http.MethodPut {
				methodNotAllowed(w, http.MethodPut)
				return
			}
			h.setThreadDueDate(w, r, parts[0], caller)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "complete" {
			if r.Method != http.MethodPost {
				methodNotAllowed(w, http.MethodPost)
				return
			}
			h.completeThread(w, r, parts[0], caller)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "merge" {
			if r.Method != http.MethodPost {
				methodNotAllowed(w, http.MethodPost)
				return
			}
			h.mergeThread(w, r, parts[0], caller)
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	case isGoalsPath(path):
		h.serveGoals(w, r, caller)
	case isTemplatesPath(path):
		h.serveTemplates(w, r, caller)
	case path == "/v1/schedules":
		if isDashboardOperator(r) {
			h.handleDashboardScheduleList(w, r)
			return
		}
		h.handleSchedules(w, r, caller)
	case strings.HasPrefix(path, "/v1/schedules/"):
		tail := strings.TrimPrefix(path, "/v1/schedules/")
		parts := strings.Split(tail, "/")
		if isDashboardOperator(r) && len(parts) == 2 && parts[1] == "runs" {
			h.handleDashboardScheduleRuns(w, r, parts[0])
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "history" {
			h.handleScheduleHistory(w, r, parts[0], caller)
		} else if len(parts) == 2 && parts[0] != "" && parts[1] == "run" {
			h.handleScheduleRun(w, r, parts[0], caller)
		} else if len(parts) == 2 && parts[0] != "" && parts[1] == "runs" {
			h.handleScheduleRuns(w, r, parts[0], caller)
		} else if len(parts) == 1 && parts[0] != "" {
			h.handleSchedule(w, r, parts[0], caller)
		} else {
			writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		}
	case path == "/v1/jobs":
		if r.Method == http.MethodGet {
			if caller.Role == "submitter" {
				h.listJobsForPrincipal(w, r, caller.ID)
			} else {
				h.listJobs(w, r, caller.ID)
			}
			return
		}
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodGet+", "+http.MethodPost)
			return
		}
		h.createJob(w, r, caller)
	case strings.HasPrefix(path, "/v1/jobs/"):
		tail := strings.TrimPrefix(path, "/v1/jobs/")
		parts := strings.Split(tail, "/")
		if len(parts) == 1 && parts[0] != "" {
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			if caller.Role == "submitter" {
				h.getJobForPrincipal(w, r, parts[0], caller.ID)
			} else {
				h.getJob(w, r, parts[0], caller.ID)
			}
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "download" {
			// Only the person who asked for the change can download it.
			h.serveJobDownload(w, r, parts[0], caller.ID)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "files" {
			// Only the person who asked for the change can preview its files.
			h.serveJobFile(w, r, parts[0], caller.ID)
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "provider-recovery" {
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			h.getProviderRecovery(w, parts[0])
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "issue-provenance" {
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			if caller.Role == "submitter" {
				h.getIssueProvenanceForPrincipal(w, parts[0], caller.ID)
			} else {
				h.getIssueProvenance(w, parts[0])
			}
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "history" {
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			if caller.Role == "submitter" {
				h.getHistoryForPrincipal(w, parts[0], caller.ID)
			} else {
				h.getHistory(w, parts[0])
			}
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "events" {
			if r.Method != http.MethodGet {
				methodNotAllowed(w, http.MethodGet)
				return
			}
			if caller.Role == "submitter" {
				h.streamEventsForPrincipal(w, r, parts[0], caller.ID)
			} else {
				h.streamEvents(w, r, parts[0])
			}
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "cancel" {
			if r.Method != http.MethodPost {
				methodNotAllowed(w, http.MethodPost)
				return
			}
			if caller.Role == "submitter" {
				h.cancelJob(w, r, parts[0], caller.ID)
			} else {
				h.cancelJob(w, r, parts[0], "")
			}
			return
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] == "reconcile" {
			if r.Method != http.MethodPost {
				methodNotAllowed(w, http.MethodPost)
				return
			}
			h.reconcileProvider(w, r, parts[0])
			return
		}
		if len(parts) == 3 && parts[0] != "" && parts[1] == "disposition" {
			if r.Method != http.MethodPost {
				methodNotAllowed(w, http.MethodPost)
				return
			}
			h.resolveInterrupted(w, r, parts[0], parts[2])
			return
		}
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	default:
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	}
}

func operatorScheduleRoute(path string) bool {
	if path == "/v1/schedules" {
		return true
	}
	if !strings.HasPrefix(path, "/v1/schedules/") {
		return false
	}
	tail := strings.TrimPrefix(path, "/v1/schedules/")
	parts := strings.Split(tail, "/")
	if len(parts) == 1 && parts[0] != "" {
		return true
	}
	return len(parts) == 2 && parts[0] != "" && (parts[1] == "history" || parts[1] == "runs" || parts[1] == "run")
}

func isScheduleRunPath(path string) bool {
	return strings.HasPrefix(path, "/v1/schedules/") && strings.HasSuffix(path, "/run") && strings.Count(path, "/") == 4
}

func submitterRoute(path, method string) bool {
	if isNotebookPath(path) {
		return notebookRouteAllowed(path, method)
	}
	if isTemplatesPath(path) {
		return templateRouteAllowed(path, method)
	}
	if isGoalsPath(path) || isThreadGoalPath(path) {
		return goalRouteAllowed(path, method)
	}
	if path == "/v1/schedules" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if strings.HasPrefix(path, "/v1/schedules/") {
		tail := strings.TrimPrefix(path, "/v1/schedules/")
		parts := strings.Split(tail, "/")
		return len(parts) == 1 && parts[0] != "" && (method == http.MethodGet || method == http.MethodPatch || method == http.MethodDelete) || len(parts) == 2 && parts[0] != "" && (parts[1] == "history" || parts[1] == "runs") && method == http.MethodGet || len(parts) == 2 && parts[0] != "" && parts[1] == "run" && method == http.MethodPost
	}
	if path == "/v1/notifications" {
		return method == http.MethodGet
	}
	if path == "/v1/browser-push" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if path == "/v1/threads" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if path == "/v1/digest" || path == "/v1/people" {
		return method == http.MethodGet
	}
	if strings.HasPrefix(path, "/v1/threads/") {
		tail := strings.TrimPrefix(path, "/v1/threads/")
		parts := strings.Split(tail, "/")
		return DiscussionRoute(parts, method) || method == http.MethodGet && len(parts) == 1 && parts[0] != "" || method == http.MethodPost && len(parts) == 2 && parts[0] != "" && (parts[1] == "jobs" || parts[1] == "complete" || parts[1] == "merge") || method == http.MethodPut && len(parts) == 2 && parts[0] != "" && (parts[1] == "owner" || parts[1] == "due-date" || parts[1] == "agent")
	}
	if path == "/v1/jobs" {
		return method == http.MethodGet || method == http.MethodPost
	}
	if !strings.HasPrefix(path, "/v1/jobs/") {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(path, "/v1/jobs/"), "/")
	if method == http.MethodPost {
		return len(parts) == 2 && parts[0] != "" && parts[1] == "cancel"
	}
	if method != http.MethodGet {
		return false
	}
	return len(parts) == 1 && parts[0] != "" || len(parts) == 2 && parts[0] != "" && (parts[1] == "history" || parts[1] == "events" || parts[1] == "issue-provenance" || parts[1] == "download" || parts[1] == "files")
}

func (h *Handler) listWorkerSessions(w http.ResponseWriter, r *http.Request) {
	store, ok := h.manager.(restjobs.WorkerSessionListingStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "worker_sessions_unavailable", "Worker session listing is unavailable.")
		return
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	for key, entries := range values {
		if (key != "limit" && key != "before_created_at" && key != "before_id") || len(entries) != 1 || entries[0] == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	limit := restjobs.DefaultWorkerSessionListLimit
	if raw, exists := values["limit"]; exists {
		parsed, parseErr := strconv.Atoi(raw[0])
		if parseErr != nil || parsed < 1 || parsed > restjobs.MaxWorkerSessionListLimit {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		limit = parsed
	}
	var before *time.Time
	var beforeID string
	createdAtValue, hasCreatedAt := values["before_created_at"]
	idValue, hasID := values["before_id"]
	if hasCreatedAt != hasID {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if hasCreatedAt {
		createdAt, parseErr := time.Parse(time.RFC3339Nano, createdAtValue[0])
		if parseErr != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		before, beforeID = &createdAt, idValue[0]
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	page, err := store.ListWorkerSessions(ctx, before, beforeID, limit)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := workerSessionPageResponse{Sessions: page.Sessions, HasMore: page.HasMore}
	if page.HasMore {
		response.NextCreatedAt, response.NextID = page.NextCreatedAt, page.NextID
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *Handler) listJobs(w http.ResponseWriter, r *http.Request, callerID string) {
	query, err := parseJobListQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var page restjobs.JobPage
	if query.newest {
		page, err = h.manager.RecentJobs(ctx, query.limit)
	} else {
		page, err = h.manager.ListJobs(ctx, query.after, query.snapshot, query.limit)
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if isDashboardOperator(r) {
		writeJSON(w, http.StatusOK, h.projectDashboardJobPage(page, callerID))
		return
	}
	writeJSON(w, http.StatusOK, page)
}

type jobListQuery struct {
	after    uint64
	snapshot uint64
	limit    int
	newest   bool
}

func (h *Handler) listJobsForPrincipal(w http.ResponseWriter, r *http.Request, principalID string) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	for key, entries := range values {
		if (key != "limit" && key != "cursor") || len(entries) != 1 || entries[0] == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	limit := restjobs.DefaultJobListLimit
	if value, exists := values["limit"]; exists {
		parsed, parseErr := strconv.Atoi(value[0])
		if parseErr != nil || parsed < 1 || parsed > restjobs.MaxJobListLimit {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		limit = parsed
	}
	var after, snapshot uint64
	if value, exists := values["cursor"]; exists {
		state, ok := h.lookupSubmitterCursor(value[0], principalID)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		after, snapshot = state.after, state.snapshot
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	page, err := h.manager.ListForPrincipal(ctx, principalID, after, snapshot, limit)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	response := submitterJobPage{Jobs: page.Jobs, HasMore: page.HasMore}
	if page.HasMore {
		cursor, ok := h.storeSubmitterCursor(principalID, page.NextSequence, page.SnapshotSequence)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "cursor_capacity", "Pagination capacity is full.")
			return
		}
		response.NextCursor = cursor
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *Handler) lookupSubmitterCursor(cursor, principalID string) (submitterCursor, bool) {
	return h.lookupSubmitterCursorKind(cursor, principalID, "job")
}

func (h *Handler) lookupSubmitterCursorKind(cursor, principalID, kind string) (submitterCursor, bool) {
	now := h.now()
	h.cursorMu.Lock()
	defer h.cursorMu.Unlock()
	h.purgeSubmitterCursorsLocked(now)
	state, ok := h.cursors[cursor]
	if !ok || state.principalID != principalID || state.kind != kind {
		return submitterCursor{}, false
	}
	return state, true
}

func (h *Handler) storeSubmitterCursor(principalID string, after, snapshot uint64) (string, bool) {
	return h.storeSubmitterCursorKind(principalID, "job", after, snapshot)
}

func (h *Handler) storeSubmitterCursorKind(principalID, kind string, after, snapshot uint64) (string, bool) {
	now := h.now()
	h.cursorMu.Lock()
	defer h.cursorMu.Unlock()
	h.purgeSubmitterCursorsLocked(now)
	key := submitterCursorKey{principalID: principalID, kind: kind, after: after, snapshot: snapshot}
	if cursor, exists := h.cursorKeys[key]; exists {
		if state, ok := h.cursors[cursor]; ok && state.principalID == principalID && state.kind == kind && state.after == after && state.snapshot == snapshot {
			return cursor, true
		}
		delete(h.cursorKeys, key)
	}
	if len(h.cursors) >= submitterCursorCapacity {
		return "", false
	}
	for range 3 {
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", false
		}
		cursor := base64.RawURLEncoding.EncodeToString(raw[:])
		if _, exists := h.cursors[cursor]; exists {
			continue
		}
		h.cursors[cursor] = submitterCursor{principalID: principalID, kind: kind, after: after, snapshot: snapshot, expiresAt: now.Add(submitterCursorTTL)}
		h.cursorKeys[key] = cursor
		return cursor, true
	}
	return "", false
}

func (h *Handler) purgeSubmitterCursorsLocked(now time.Time) {
	for cursor, state := range h.cursors {
		if !now.Before(state.expiresAt) {
			delete(h.cursors, cursor)
			key := submitterCursorKey{principalID: state.principalID, kind: state.kind, after: state.after, snapshot: state.snapshot}
			if h.cursorKeys[key] == cursor {
				delete(h.cursorKeys, key)
			}
		}
	}
}

func parseJobListQuery(r *http.Request) (jobListQuery, error) {
	query := jobListQuery{limit: restjobs.DefaultJobListLimit}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return jobListQuery{}, restjobs.ErrInvalidInput
	}
	for key, entries := range values {
		if (key != "limit" && key != "after" && key != "snapshot" && key != "newest") || len(entries) != 1 {
			return jobListQuery{}, restjobs.ErrInvalidInput
		}
	}
	if value, exists := values["limit"]; exists {
		parsed, parseErr := strconv.Atoi(value[0])
		if parseErr != nil || parsed < 1 || parsed > restjobs.MaxJobListLimit {
			return jobListQuery{}, restjobs.ErrInvalidInput
		}
		query.limit = parsed
	}
	for key, target := range map[string]*uint64{"after": &query.after, "snapshot": &query.snapshot} {
		if value, exists := values[key]; exists {
			parsed, parseErr := strconv.ParseUint(value[0], 10, 64)
			if parseErr != nil || parsed == 0 {
				return jobListQuery{}, restjobs.ErrInvalidInput
			}
			*target = parsed
		}
	}
	_, hasAfter := values["after"]
	_, hasSnapshot := values["snapshot"]
	if value, exists := values["newest"]; exists {
		if value[0] != "true" || hasAfter || hasSnapshot {
			return jobListQuery{}, restjobs.ErrInvalidInput
		}
		query.newest = true
	}
	if hasAfter != hasSnapshot || (hasAfter && query.after > query.snapshot) {
		return jobListQuery{}, restjobs.ErrInvalidInput
	}
	return query, nil
}

func (h *Handler) getOperations(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	summary, err := h.manager.OperationalSummary(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "An internal error occurred.")
		return
	}
	if h.config.WorkerMappingStatus != nil {
		mapping := h.config.WorkerMappingStatus()
		summary.WorkerMappingGeneration = &mapping.Generation
		summary.WorkerMappingCount = &mapping.Count
		if mapping.Result != "" {
			summary.WorkerMappingReloadResult = &mapping.Result
		}
		summary.WorkerMappingReloadAt = mapping.At
	}
	writeJSON(w, http.StatusOK, summary)
}

func isJobsPath(path string) bool {
	return path == "/v1/jobs" || strings.HasPrefix(path, "/v1/jobs/")
}

func isSchedulesPath(path string) bool {
	return path == "/v1/schedules" || strings.HasPrefix(path, "/v1/schedules/")
}

func isThreadsPath(path string) bool {
	return path == "/v1/threads" || strings.HasPrefix(path, "/v1/threads/")
}

func (h *Handler) AuthenticateDashboardOperator(token string) bool {
	principal, ok := h.key.Resolve(token)
	return h.config.DashboardOperatorID != "" && ok && principal.ID == h.config.DashboardOperatorID && principal.Role == "operator"
}

// ResolveDashboardSubmitter resolves a configured enabled submitter token to
// an identity. It does not retain or return the token.
func (h *Handler) ResolveDashboardSubmitter(token string) (restserver.Principal, bool) {
	principal, ok := h.key.Resolve(token)
	return principal, ok && principal.ID != "" && principal.Role == "submitter"
}

// DashboardTokenFingerprint identifies the token principal signs in to the dashboard with. It is
// false once that token can no longer sign the principal in.
func (h *Handler) DashboardTokenFingerprint(principal restserver.Principal) (string, bool) {
	if principal.Role != "submitter" && (principal.Role != "operator" || h.config.DashboardOperatorID == "" || principal.ID != h.config.DashboardOperatorID) {
		return "", false
	}
	return h.key.Fingerprint(principal)
}

func (h *Handler) authenticate(r *http.Request) (restserver.Principal, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return restserver.Principal{}, false
	}
	fields := strings.Fields(values[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		return restserver.Principal{}, false
	}
	resolved, ok := h.key.Resolve(fields[1])
	return resolved, ok
}

func (h *Handler) createThread(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	threadStore, ok := h.manager.(restjobs.ThreadStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "thread_unavailable", "Thread operations are unavailable.")
		return
	}
	keyValues := r.Header.Values("Idempotency-Key")
	if len(keyValues) != 1 || strings.TrimSpace(keyValues[0]) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	contentTypes := r.Header.Values("Content-Type")
	mediaType := ""
	var err error
	if len(contentTypes) == 1 {
		mediaType, _, err = mime.ParseMediaType(contentTypes[0])
	} else {
		err = errors.New("invalid Content-Type")
	}
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(h.config.MaxRequestBodyBytes)))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large.")
		} else {
			writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		}
		return
	}
	if !utf8.Valid(body) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if err := validateJSONShape(body); err != nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return
	}
	for name := range fields {
		if name != "repository" && name != "task" && name != "agent" && name != "sources" && name != "web_research" && name != "start" && name != "owner" {
			writeError(w, http.StatusBadRequest, "unknown_field", "Request contains an unsupported field.")
			return
		}
	}
	ticket, ok := h.ticketFields(w, fields)
	if !ok {
		return
	}
	if ticket != nil {
		delete(fields, "start")
		delete(fields, "owner")
		if body, err = json.Marshal(fields); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	var request restjobs.Request
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	request.Repository = strings.TrimSpace(request.Repository)
	if !restjobs.ValidAgentName(request.Agent) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if message := h.agentChoiceError(request.Agent); message != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", message)
		return
	}
	if len(request.Task) > h.config.MaxTaskBytes {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if string(fields["web_research"]) == "null" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Web research must be true or false.")
		return
	}
	if request.WebResearch {
		if message := h.webResearchError(request.Repository); message != "" {
			writeError(w, http.StatusBadRequest, "invalid_request", message)
			return
		}
	}
	allowed, folder := h.repositoryAdmission(request.Repository)
	if !allowed {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if message := h.notebookSourcesError(request); message != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", message)
		return
	}
	sessions := h.config.RemoteWorkerAPI != nil && (folder || isDashboardSubmitter(r) || h.config.RequireWorkerReadiness)
	if ticket != nil {
		h.createTicket(w, r, threadStore, keyValues[0], caller, restjobs.Ticket{Repository: request.Repository, Task: request.Task, Owner: ticket.owner, Sessions: sessions})
		return
	}
	admit := threadStore.AdmitThreadAs
	if sessions {
		sessionStore, ok := threadStore.(interface {
			AdmitSessionThreadAs(string, string, restjobs.Request) (restjobs.ThreadSnapshot, bool, error)
		})
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "thread_unavailable", "Thread operations are unavailable.")
			return
		}
		admit = sessionStore.AdmitSessionThreadAs
	}
	snapshot, replayed, err := admit(keyValues[0], caller.ID, request)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	id := snapshot.Thread.ID
	if isDashboardOperator(r) || isDashboardSubmitter(r) {
		job := projectDashboardThreadJob(snapshot.Jobs[0])
		writeJSON(w, http.StatusAccepted, dashboardThreadCreateResponse{
			Thread: h.projectDashboardThread(snapshot, "", caller.ID), Job: &job, Replayed: replayed,
		})
		return
	}
	writeJSON(w, http.StatusAccepted, struct {
		Thread   restjobs.Thread   `json:"thread"`
		Job      restjobs.Snapshot `json:"job"`
		Replayed bool              `json:"replayed"`
		Links    threadLinksDTO    `json:"links"`
	}{snapshot.Thread, snapshot.Jobs[0], replayed, threadLinksDTO{Self: "/v1/threads/" + id, Job: "/v1/jobs/" + snapshot.Jobs[0].ID}})
}

type threadLinksDTO struct {
	Self string `json:"self"`
	Job  string `json:"job"`
}

func (h *Handler) getThread(w http.ResponseWriter, r *http.Request, id string, caller restserver.Principal) {
	threadStore, ok := h.manager.(restjobs.ThreadStore)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "thread_unavailable", "Thread operations are unavailable.")
		return
	}
	var snapshot restjobs.ThreadSnapshot
	var err error
	teammateView := false
	if caller.Role == "submitter" {
		snapshot, err = threadStore.GetThreadForPrincipal(id, caller.ID)
		if errors.Is(err, restjobs.ErrNotFound) && isDashboardSubmitter(r) {
			// A teammate reads a Thread from a project it may submit to, with no controls.
			snapshot, err = threadStore.GetThreadForRepositories(id, h.readableProjects())
			teammateView = err == nil
			// The store already filtered by project; this repeats the rule at the handler so it stays the gate.
			if teammateView && !h.canReadProject(caller, restjobs.ThreadRepository(snapshot)) {
				err = restjobs.ErrNotFound
				teammateView = false
			}
		}
	} else {
		snapshot, err = threadStore.GetThread(id)
	}
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	goal := h.threadGoalRef(caller, snapshot.Thread.ID)
	if teammateView {
		response := h.projectTeammateThreadDetail(snapshot, caller.ID)
		// The Thread's owner reads it as a teammate does, and may still approve it.
		if last := len(response.Jobs) - 1; last >= 0 && mayApprove(snapshot.Thread, caller) {
			h.loadReview(r.Context(), snapshot.Jobs[last], response.Jobs[last].PullRequest)
			h.markCanMerge(snapshot, caller, response.Jobs[last].PullRequest)
		}
		response.Goal = goal
		writeJSON(w, http.StatusOK, response)
		return
	}
	if isDashboardOperator(r) {
		jobs := projectDashboardOperatorThreadJobs(snapshot.Jobs, caller.ID, h.agentStatuses())
		if last := len(jobs) - 1; last >= 0 {
			switch projected := jobs[last].(type) {
			case submitterThreadJobResponse:
				h.loadReview(r.Context(), snapshot.Jobs[last], projected.PullRequest)
				h.markCanMerge(snapshot, caller, projected.PullRequest)
			case dashboardThreadJobResponse:
				projected.PullRequest = h.approvablePullRequest(r.Context(), snapshot, caller)
				jobs[last] = projected
			}
		}
		writeJSON(w, http.StatusOK, dashboardThreadDetailResponse{
			Thread: h.projectDashboardThread(snapshot, threadTitleFor(snapshot, caller.ID), caller.ID), Jobs: h.markDownloads(h.markInterrupted(jobs, snapshot.Jobs)), Goal: goal,
		})
		return
	}
	if isDashboardSubmitter(r) {
		jobs := make([]submitterThreadJobResponse, 0, len(snapshot.Jobs))
		statuses := h.agentStatuses()
		for _, job := range snapshot.Jobs {
			projected := projectSubmitterThreadJob(job, statuses)
			projected.Download = h.jobHasDownload(job)
			projected.Interrupted = h.interrupted(job)
			jobs = append(jobs, projected)
		}
		if last := len(jobs) - 1; last >= 0 && snapshot.Jobs[last].Submitter == caller.ID {
			h.loadReview(r.Context(), snapshot.Jobs[last], jobs[last].PullRequest)
			h.markCanMerge(snapshot, caller, jobs[last].PullRequest)
		}
		writeJSON(w, http.StatusOK, submitterDashboardJobPageResponse{Thread: h.projectDashboardThread(snapshot, threadTitleFor(snapshot, caller.ID), caller.ID), Jobs: jobs, Goal: goal})
		return
	}
	writeJSON(w, http.StatusOK, threadSnapshotWithGoal{ThreadSnapshot: snapshot, Goal: goal})
}

func (h *Handler) createJob(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	keyValues := r.Header.Values("Idempotency-Key")
	if len(keyValues) != 1 || strings.TrimSpace(keyValues[0]) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	contentTypes := r.Header.Values("Content-Type")
	mediaType := ""
	var err error
	if len(contentTypes) == 1 {
		mediaType, _, err = mime.ParseMediaType(contentTypes[0])
	} else {
		err = errors.New("invalid Content-Type")
	}
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(h.config.MaxRequestBodyBytes)))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large.")
		} else {
			writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		}
		return
	}
	if !utf8.Valid(body) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if err := validateJSONShape(body); err != nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || fields == nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "Request body is invalid.")
		return
	}
	for name := range fields {
		if name != "repository" && name != "task" && name != "issue" && name != "issue_provenance" && name != "agent" {
			writeError(w, http.StatusBadRequest, "unknown_field", "Request contains an unsupported field.")
			return
		}
	}
	var request restjobs.Request
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	request.Repository = strings.TrimSpace(request.Repository)
	if !restjobs.ValidAgentName(request.Agent) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if message := h.agentChoiceError(request.Agent); message != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", message)
		return
	}
	if len(request.Task) > h.config.MaxTaskBytes {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if !h.repositoryAllowed(request.Repository) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if rawIssue, ok := fields["issue"]; ok {
		var issue int
		if err := json.Unmarshal(rawIssue, &issue); err != nil || issue <= 0 {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	if rawProvenance, ok := fields["issue_provenance"]; ok {
		if !validProvenanceShape(rawProvenance) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	snapshot, replayed, err := h.manager.AdmitAs(keyValues[0], caller.ID, request)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	id := snapshot.ID
	writeJSON(w, http.StatusAccepted, struct {
		Job      restjobs.Snapshot `json:"job"`
		Replayed bool              `json:"replayed"`
		Links    linksDTO          `json:"links"`
	}{snapshot, replayed, linksDTO{Self: "/v1/jobs/" + id, History: "/v1/jobs/" + id + "/history"}})
}

type linksDTO struct {
	Self    string `json:"self"`
	History string `json:"history"`
}

type errorDTO struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (h *Handler) resolveInterrupted(w http.ResponseWriter, r *http.Request, id, rawDisposition string) {
	if !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	var disposition restjobs.InterruptedDisposition
	switch rawDisposition {
	case string(restjobs.InterruptedDispositionFailed):
		disposition = restjobs.InterruptedDispositionFailed
	case string(restjobs.InterruptedDispositionCanceled):
		disposition = restjobs.InterruptedDispositionCanceled
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if h.config.ResolveInterrupted == nil {
		writeError(w, http.StatusConflict, "reconciliation_not_allowed", "Job is not eligible for operator disposition.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := h.config.ResolveInterrupted(ctx, id, disposition); err != nil {
		h.writeManagerError(w, err)
		return
	}
	snapshot, err := h.manager.Get(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

// cancelJob requests cancellation. A non-empty submitterID limits the request to
// that submitter's own Jobs; another submitter's Job gets the same not-found as a read.
func (h *Handler) cancelJob(w http.ResponseWriter, r *http.Request, id, submitterID string) {
	if submitterID != "" {
		if _, err := h.manager.GetForPrincipal(id, submitterID); err != nil {
			h.writeManagerError(w, err)
			return
		}
	}
	if !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	var snapshot restjobs.Snapshot
	var err error
	if h.config.CancelJob != nil {
		snapshot, err = h.config.CancelJob(r.Context(), id)
	} else {
		snapshot, err = h.manager.Cancel(id)
	}
	if err != nil {
		if errors.Is(err, restjobs.ErrInvalidTransition) {
			writeError(w, http.StatusConflict, "job_not_cancelable", "Job is not eligible for cancellation.")
		} else {
			h.writeManagerError(w, err)
		}
		return
	}
	status := http.StatusAccepted
	if snapshot.Status == restjobs.StatusCanceled {
		status = http.StatusOK
	}
	if submitterID != "" {
		writeJSON(w, status, projectSubmitterDashboardJob(snapshot, h.agentStatuses()))
		return
	}
	writeJSON(w, status, snapshot)
}

func (h *Handler) reconcileProvider(w http.ResponseWriter, r *http.Request, id string) {
	if !bodyless(r) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if h.config.ReconcileProvider == nil {
		writeError(w, http.StatusConflict, "reconciliation_unavailable", "Provider reconciliation is unavailable.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if err := h.config.ReconcileProvider(ctx, id); err != nil {
		h.writeManagerError(w, err)
		return
	}
	if _, err := h.manager.Get(id); err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeError(w, http.StatusConflict, "reconciliation_not_allowed", "Provider outcome remains unresolved after read-only lookup.")
}

func bodyless(r *http.Request) bool {
	if r.Body == nil || r.Body == http.NoBody {
		return true
	}
	if r.ContentLength > 0 {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1))
	return err == nil && len(body) == 0
}

func (h *Handler) getJobForPrincipal(w http.ResponseWriter, r *http.Request, id, principalID string) {
	snapshot, err := h.manager.GetForPrincipal(id, principalID)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if history, historyErr := h.manager.History(id); historyErr == nil {
		if snapshot.Worker == nil {
			snapshot.Worker = history.Worker
		}
		if snapshot.Progress == nil {
			snapshot.Progress = history.Progress
		}
	}
	if isDashboardSubmitter(r) {
		projected := projectSubmitterDashboardJob(snapshot, h.agentStatuses())
		projected.Download = h.jobHasDownload(snapshot)
		projected.FolderResult = h.folderResultFor(snapshot)
		writeJSON(w, http.StatusOK, projected)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

type issueProvenanceResponse struct {
	JobID      string                   `json:"job_id"`
	Provenance restjobs.IssueProvenance `json:"issue_provenance"`
}

type providerRecoveryStore interface {
	ReadProviderRecovery(string) (restjobs.ProviderRecoveryRead, error)
}

type providerRecoveryResponse struct {
	JobID       string                       `json:"job_id"`
	Status      string                       `json:"status"`
	Attempt     providerRecoveryAttempt      `json:"attempt"`
	Observation *providerRecoveryObservation `json:"observation,omitempty"`
}

type providerRecoveryAttempt struct {
	Provider   string `json:"provider"`
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit"`
	Generation int64  `json:"generation"`
	Uncertain  bool   `json:"uncertain"`
}

type providerRecoveryObservation struct {
	Outcome    providerRecoveryObservedOutcome `json:"outcome"`
	ObservedAt time.Time                       `json:"observed_at"`
}

type providerRecoveryObservedOutcome struct {
	Number int    `json:"number"`
	State  string `json:"state"`
}

func (h *Handler) getProviderRecovery(w http.ResponseWriter, id string) {
	store, ok := h.manager.(providerRecoveryStore)
	if !ok || len(id) > 128 {
		writeError(w, http.StatusConflict, "provider_recovery_unavailable", "Provider recovery details are unavailable or inapplicable.")
		return
	}
	view, err := store.ReadProviderRecovery(id)
	if errors.Is(err, restjobs.ErrNotFound) {
		h.writeManagerError(w, err)
		return
	}
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, restjobs.ErrProviderRecoveryUnavailable) || errors.Is(err, restjobs.ErrInvalidProviderRecovery) {
			status = http.StatusConflict
		}
		writeError(w, status, "provider_recovery_unavailable", "Provider recovery details are unavailable or inapplicable.")
		return
	}
	snapshot, attempt := view.Snapshot, view.Attempt
	if snapshot.Provider != nil || snapshot.Status != restjobs.StatusRunning && snapshot.Status != restjobs.StatusFailed || !safeAttemptRepository(attempt.Provider, attempt.Repository) || len(attempt.Branch) > 256 || attempt.Branch != "factory/job/"+id || !safeProviderCommit(attempt.Commit) || attempt.Generation < 0 {
		writeError(w, http.StatusConflict, "provider_recovery_unavailable", "Provider recovery details are unavailable or inapplicable.")
		return
	}
	response := providerRecoveryResponse{
		JobID:  id,
		Status: "provider_outcome_unresolved",
		Attempt: providerRecoveryAttempt{
			Provider: attempt.Provider, Repository: attempt.Repository, Branch: attempt.Branch,
			Commit: attempt.Commit, Generation: attempt.Generation, Uncertain: attempt.Uncertain,
		},
	}
	if view.Observation != nil {
		observation := *view.Observation
		if observation.Outcome.Provider != attempt.Provider || observation.Outcome.Repository != attempt.Repository || observation.Outcome.Branch != attempt.Branch || observation.Outcome.Commit != attempt.Commit || observation.Outcome.Number <= 0 || observation.Outcome.State != "open" || !safeObservedURL(attempt, observation.Outcome) || observation.ObservedAt.IsZero() {
			writeError(w, http.StatusConflict, "provider_recovery_unavailable", "Provider recovery details are unavailable or inapplicable.")
			return
		}
		response.Observation = &providerRecoveryObservation{
			Outcome:    providerRecoveryObservedOutcome{Number: observation.Outcome.Number, State: observation.Outcome.State},
			ObservedAt: observation.ObservedAt,
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func safeAttemptRepository(provider, repository string) bool {
	switch provider {
	case restjobs.ProviderGitHub:
		return safeProviderRepository(repository)
	case restjobs.ProviderGitLab:
		return restjobs.ValidGitLabProjectPath(repository)
	}
	return false
}

// safeObservedURL keeps the exact GitHub pull request check and, for GitLab,
// accepts only the canonical merge request address of the attempt's project.
func safeObservedURL(attempt restjobs.ProviderAttempt, outcome restjobs.ProviderOutcome) bool {
	if attempt.Provider == restjobs.ProviderGitHub {
		return outcome.URL == fmt.Sprintf("https://github.com/%s/pull/%d", attempt.Repository, outcome.Number)
	}
	return restjobs.ProviderOutcomeURLMatches(attempt.Provider, attempt.Repository, outcome.Number, outcome.URL)
}

func safeProviderRepository(value string) bool {
	parts := strings.Split(value, "/")
	if len(value) > 256 || len(parts) != 2 || parts[0] == "" || parts[1] == "" || strings.Contains(value, "..") {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == '/') {
			return false
		}
	}
	return true
}

func safeProviderCommit(value string) bool {
	if len(value) < 7 || len(value) > 64 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

func (h *Handler) getIssueProvenanceForPrincipal(w http.ResponseWriter, id, principalID string) {
	snapshot, err := h.manager.GetForPrincipal(id, principalID)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeIssueProvenance(w, snapshot)
}

func (h *Handler) getIssueProvenance(w http.ResponseWriter, id string) {
	snapshot, err := h.manager.Get(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	writeIssueProvenance(w, snapshot)
}

func writeIssueProvenance(w http.ResponseWriter, snapshot restjobs.Snapshot) {
	if snapshot.Request.IssueProvenance == nil {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	writeJSON(w, http.StatusOK, issueProvenanceResponse{JobID: snapshot.ID, Provenance: *snapshot.Request.IssueProvenance})
}

func (h *Handler) getHistoryForPrincipal(w http.ResponseWriter, id, principalID string) {
	if _, err := h.manager.GetForPrincipal(id, principalID); err != nil {
		h.writeManagerError(w, err)
		return
	}
	h.getHistory(w, id)
}

func (h *Handler) getJob(w http.ResponseWriter, r *http.Request, id, callerID string) {
	snapshot, err := h.manager.Get(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if history, historyErr := h.manager.History(id); historyErr == nil {
		if snapshot.Worker == nil {
			snapshot.Worker = history.Worker
		}
		if snapshot.Progress == nil {
			snapshot.Progress = history.Progress
		}
	}
	if isDashboardOperator(r) {
		h.writeDashboardJob(w, r.Context(), snapshot, callerID)
		return
	}
	writeJSON(w, http.StatusOK, jobSnapshotView{Snapshot: snapshot, FolderResult: h.folderResultFor(snapshot)})
}

func cloneWorkerSummary(worker *restjobs.WorkerSummary) *restjobs.WorkerSummary {
	if worker == nil {
		return nil
	}
	copy := *worker
	return &copy
}

func latestProgress(events []restjobs.Event) *restjobs.ProgressSummary {
	for index := len(events) - 1; index >= 0; index-- {
		if events[index].Type == "stage_progress" {
			progress, ok := restjobs.ParseProgressEvent(events[index].Message)
			if ok {
				return progress
			}
		}
	}
	return nil
}

func (h *Handler) getHistory(w http.ResponseWriter, id string) {
	history, err := h.manager.History(id)
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if progress := latestProgress(history.Events); progress != nil {
		history.Progress = progress
	}
	history.Worker = cloneWorkerSummary(history.Worker)
	safeEvents := make([]restjobs.Event, 0, len(history.Events))
	for _, event := range history.Events {
		if !safeEventType(event.Type) {
			continue
		}
		if !safeEventMessage(event.Type, event.Message) {
			event.Message = ""
		}
		safeEvents = append(safeEvents, event)
	}
	history.Events = safeEvents
	writeJSON(w, http.StatusOK, history)
}

func (h *Handler) streamEventsForPrincipal(w http.ResponseWriter, r *http.Request, id, principalID string) {
	if _, err := h.manager.GetForPrincipal(id, principalID); err != nil {
		h.writeManagerError(w, err)
		return
	}
	h.streamEvents(w, r, id)
}

func (h *Handler) streamEvents(w http.ResponseWriter, r *http.Request, id string) {
	if r.URL.RawQuery != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	values := r.Header.Values("Last-Event-ID")
	if len(values) > 1 {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	var cursor uint64
	hasCursor := len(values) == 1
	if hasCursor {
		parsed, err := strconv.ParseUint(values[0], 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
		cursor = parsed
	}
	select {
	case h.eventStreams <- struct{}{}:
		defer func() { <-h.eventStreams }()
	default:
		writeError(w, http.StatusServiceUnavailable, "stream_capacity", "Event stream capacity is full.")
		return
	}
	readCtx, cancel := context.WithTimeout(r.Context(), eventStreamWriteTimeout)
	initial, err := h.readStreamState(readCtx, id)
	cancel()
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	if (hasCursor && staleEventCursor(initial.History, cursor) != "") || (!hasCursor && initial.History.Truncated && !initial.Snapshot.Status.Terminal()) {
		writeError(w, http.StatusConflict, "cursor_expired", "Event history is incomplete; fetch job status and history before reconnecting.")
		return
	}
	if hasCursor && cursor > initial.History.LatestSequence {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	controller := http.NewResponseController(w)
	streamDeadline := time.Now().Add(eventStreamMaxLifetime)
	deadline := time.NewTimer(time.Until(streamDeadline))
	defer deadline.Stop()
	if err := setStreamWriteDeadline(controller, streamDeadline); err != nil {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if err := controller.Flush(); err != nil {
		return
	}
	if err := clearStreamWriteDeadline(controller); err != nil {
		return
	}
	ticker := time.NewTicker(eventStreamPollInterval)
	defer ticker.Stop()
	heartbeat := time.NewTicker(eventStreamHeartbeat)
	defer heartbeat.Stop()
	sentTerminalEvent := false
	var lastProgress *restjobs.ProgressSummary
	for {
		state := initial
		if state.Snapshot.Progress != nil && !sameProgress(lastProgress, state.Snapshot.Progress) {
			if writeStreamProgress(w, controller, streamDeadline, *state.Snapshot.Progress) != nil {
				return
			}
			lastProgress = state.Snapshot.Progress
		}
		initial = streamState{}
		for _, event := range state.History.Events {
			if event.Sequence <= cursor {
				continue
			}
			if safeEventType(event.Type) {
				if err := writeStreamEvent(w, controller, streamDeadline, event); err != nil {
					return
				}
				if event.Type == string(state.Snapshot.Status) {
					sentTerminalEvent = true
				}
			}
			cursor = event.Sequence
		}
		if state.Snapshot.Status.Terminal() {
			if !sentTerminalEvent {
				data := fmt.Sprintf(`{"status":%q}`, state.Snapshot.Status)
				if err := writeStreamControl(w, controller, streamDeadline, "terminal_snapshot", data); err != nil {
					return
				}
			}
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			return
		case <-heartbeat.C:
			if err := writeStreamHeartbeat(w, controller, streamDeadline); err != nil {
				return
			}
		case <-ticker.C:
			pollCtx, cancel := context.WithTimeout(r.Context(), eventStreamWriteTimeout)
			state, err = h.readStreamState(pollCtx, id)
			cancel()
			if err != nil {
				return
			}
			if (cursor != 0 && staleEventCursor(state.History, cursor) != "") || (cursor == 0 && state.History.Truncated && !state.Snapshot.Status.Terminal()) {
				if writeStreamControl(w, controller, streamDeadline, "reset", `{"reason":"cursor_expired","fallback":"GET status and history"}`) != nil {
					return
				}
				return
			}
			initial = state
			if state.Snapshot.Progress != nil && !sameProgress(lastProgress, state.Snapshot.Progress) {
				if writeStreamProgress(w, controller, streamDeadline, *state.Snapshot.Progress) != nil {
					return
				}
				lastProgress = state.Snapshot.Progress
			}
			if state.Snapshot.Status.Terminal() {
				for _, event := range state.History.Events {
					if event.Sequence <= cursor {
						continue
					}
					if safeEventType(event.Type) {
						if err := writeStreamEvent(w, controller, streamDeadline, event); err != nil {
							return
						}
						if event.Type == string(state.Snapshot.Status) {
							sentTerminalEvent = true
						}
					}
					cursor = event.Sequence
				}
				if !sentTerminalEvent {
					data := fmt.Sprintf(`{"status":%q}`, state.Snapshot.Status)
					if err := writeStreamControl(w, controller, streamDeadline, "terminal_snapshot", data); err != nil {
						return
					}
				}
				return
			}
		}
	}
}

type streamState struct {
	Snapshot restjobs.Snapshot
	History  restjobs.History
}

func (h *Handler) readStreamState(ctx context.Context, id string) (streamState, error) {
	readCtx, cancel := context.WithTimeout(ctx, eventStreamWriteTimeout)
	defer cancel()
	snapshot, history, err := h.manager.EventStreamState(readCtx, id)
	if err != nil {
		return streamState{}, err
	}
	return streamState{Snapshot: snapshot, History: history}, nil
}

func staleEventCursor(history restjobs.History, cursor uint64) string {
	if len(history.Events) > 0 && cursor < history.Events[0].Sequence-1 {
		return "expired"
	}
	if history.Truncated && len(history.Events) == 0 && cursor < history.LatestSequence {
		return "expired"
	}
	return ""
}

func writeStreamEvent(w http.ResponseWriter, controller *http.ResponseController, streamDeadline time.Time, event restjobs.Event) error {
	data := fmt.Sprintf("{\"at\":%q,\"type\":%q}", event.At.UTC().Format(time.RFC3339Nano), event.Type)
	if event.Type == "stage_progress" {
		progress, ok := restjobs.ParseProgressEvent(event.Message)
		if !ok {
			return nil
		}
		data = fmt.Sprintf("{\"at\":%q,\"type\":%q,\"stage\":%q,\"state\":%q}", event.At.UTC().Format(time.RFC3339Nano), event.Type, progress.Stage, progress.State)
	}
	return writeStreamFrame(w, controller, streamDeadline, fmt.Sprintf("id: %d\nevent: %s\ndata: %s\n\n", event.Sequence, event.Type, data))
}

func sameProgress(left, right *restjobs.ProgressSummary) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func writeStreamProgress(w http.ResponseWriter, controller *http.ResponseController, streamDeadline time.Time, progress restjobs.ProgressSummary) error {
	data := fmt.Sprintf(`{"stage":%q,"state":%q}`, progress.Stage, progress.State)
	return writeStreamControl(w, controller, streamDeadline, "workflow_progress", data)
}

func safeEventType(value string) bool {
	switch value {
	case "queued", "running", "succeeded", "failed", "canceled", "cancel_requested", "provider_observed", "operator_disposition", "stage_progress":
		return true
	default:
		return false
	}
}

func safeEventMessage(eventType, message string) bool {
	return message == "" || (eventType == "queued" && message == "Job admitted") || (eventType == "running" && message == "Job started") || (eventType == "cancel_requested" && message == "Cancellation requested") || (eventType == "canceled" && message == "Job canceled before start") || (eventType == "provider_observed" && message == "Matching pull request observed; outcome unresolved") || (eventType == "operator_disposition" && (message == "failed" || message == "canceled")) || ((eventType == "succeeded" || eventType == "failed" || eventType == "canceled") && message == "Job finished")
}

func validProvenanceShape(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil || len(fields) != 6 {
		return false
	}
	for _, name := range []string{"tracker", "source_repository", "issue_number", "version", "url", "title"} {
		if _, ok := fields[name]; !ok {
			return false
		}
	}
	var typed struct {
		Tracker          *string `json:"tracker"`
		SourceRepository *string `json:"source_repository"`
		IssueNumber      *int    `json:"issue_number"`
		Version          *string `json:"version"`
		URL              *string `json:"url"`
		Title            *string `json:"title"`
	}
	if json.Unmarshal(raw, &typed) != nil {
		return false
	}
	return typed.Tracker != nil && typed.SourceRepository != nil && typed.IssueNumber != nil && typed.Version != nil && typed.URL != nil && typed.Title != nil
}

func (h *Handler) writeManagerError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, restjobs.ErrGoalForbidden):
		writeError(w, http.StatusForbidden, "goal_forbidden", "Only the person who created this goal, or an operator, can change it.")
	case errors.Is(err, restjobs.ErrGoalLimit):
		writeError(w, http.StatusConflict, "goal_limit", "Factory already holds the most goals or requests it can keep here.")
	case errors.Is(err, restjobs.ErrGoalClosed):
		writeError(w, http.StatusConflict, "goal_closed", "This goal is closed. Reopen it before adding requests.")
	case errors.Is(err, restjobs.ErrGoalProjectMismatch):
		writeError(w, http.StatusConflict, "goal_project_mismatch", "A request can only join a goal in its own project.")
	case errors.Is(err, restjobs.ErrRequestTemplateForbidden):
		writeError(w, http.StatusForbidden, "forbidden", "Only the person who saved this request, or an operator, can change it.")
	case errors.Is(err, restjobs.ErrRequestTemplateLimit):
		writeError(w, http.StatusConflict, "template_limit", "Factory already holds the most saved requests it can keep. Delete one you no longer need.")
	case errors.Is(err, restjobs.ErrScheduleTransition):
		writeError(w, http.StatusConflict, "schedule_not_mutable", "Schedule state does not allow this mutation.")
	case errors.Is(err, restjobs.ErrScheduleConflict):
		writeError(w, http.StatusConflict, "revision_conflict", "Schedule revision does not match the current revision.")
	case errors.Is(err, restjobs.ErrScheduleIDConflict):
		writeError(w, http.StatusConflict, "idempotency_conflict", "Idempotency key conflicts with an existing schedule request.")
	case errors.Is(err, restjobs.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
	case errors.Is(err, restjobs.ErrIdempotencyConflict):
		writeError(w, http.StatusConflict, "idempotency_conflict", "Idempotency key conflicts with an existing request.")
	case errors.Is(err, restjobs.ErrProvenanceConflict):
		writeError(w, http.StatusConflict, "issue_provenance_conflict", "Issue provenance conflicts with an existing request.")
	case errors.Is(err, restjobs.ErrQueueFull):
		writeError(w, http.StatusServiceUnavailable, "queue_full", "Job queue is full.")
	case errors.Is(err, restjobs.ErrRegistryFull):
		writeError(w, http.StatusServiceUnavailable, "registry_full", "Job registry is full.")
	case errors.Is(err, restjobs.ErrManagerClosed):
		writeError(w, http.StatusServiceUnavailable, "server_shutting_down", "The server is shutting down.")
	case errors.Is(err, restjobs.ErrGitHubWebhookUnavailable):
		writeError(w, http.StatusServiceUnavailable, "webhook_unavailable", "GitHub webhook admission is unavailable for this persistence backend.")
	case errors.Is(err, restjobs.ErrInvalidTransition):
		writeError(w, http.StatusConflict, "reconciliation_not_allowed", "Job is not eligible for provider reconciliation.")
	case errors.Is(err, restjobs.ErrThreadClosed):
		writeError(w, http.StatusConflict, "thread_closed", "Thread is already completed.")
	case errors.Is(err, restjobs.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
	default:
		writeError(w, http.StatusInternalServerError, "internal_error", "An internal error occurred.")
	}
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]errorDTO{"error": {Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// validateJSONShape rejects duplicate keys (including nested object keys),
// malformed input, and trailing JSON values before typed decoding.
func validateJSONShape(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := consumeJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("expected one JSON value")
	}
	return nil
}

func consumeJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("invalid JSON object key")
			}
			if _, exists := seen[key]; exists {
				return fmt.Errorf("duplicate JSON object key")
			}
			seen[key] = struct{}{}
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	case '[':
		for decoder.More() {
			if err := consumeJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	default:
		return fmt.Errorf("invalid JSON delimiter")
	}
}
