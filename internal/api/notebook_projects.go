package restapi

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	// notebookSyncPath is the Worker's notebook endpoint. Notebook calls get their own
	// channel because the folder action queue holds one action at a time.
	notebookSyncPath = "/v1/worker/notebook/sync"
	// notebookWorkerTTL is how recently a Worker must have synced to take a notebook call.
	notebookWorkerTTL = 60 * time.Second
	// notebookHotWindow asks the Worker to sync every second after a call arrives.
	notebookHotWindow = 30 * time.Second
	// notebookOpExpiry drops a call no Worker claimed in time. The Worker drops older calls too.
	notebookOpExpiry          = 15 * time.Second
	maxNotebookOps            = 64
	maxNotebookOpsPerNotebook = 8
	maxNotebookSyncBytes      = 2 << 20
	maxNotebookResults        = 64
	maxNotebookDataBytes      = 1 << 20
	maxNotebookCodeBytes      = 32
	maxNotebookRequestBytes   = 1 << 20
	notebookTitleReportMax    = 120
	notebookDefaultTemplate   = "blank"
	notebookTimeoutMessage    = "Factory couldn't reach your notebook folder in time. Try again."
	notebookBusyMessage       = "Factory is still working on this notebook. Try again in a moment."
	notebookUnavailable       = "Factory cannot reach its notebooks now. Ask an admin to check that Factory's helper is running."
	notebookFailedMessage     = "Factory couldn't finish this. Try again."
)

// notebookDeliverBytes bounds the calls one sync hands the Worker, below the 512 KB the Worker reads of an
// answer. A call larger than this alone, such as a piece of a file, still goes on its own.
const notebookDeliverBytes = 384 << 10

var (
	// notebookWaitTimeout is how long a browser request waits for its call's result. It is a
	// variable so tests can shorten it.
	notebookWaitTimeout    = 10 * time.Second
	errNotebookUnavailable = errors.New("no Worker has taken notebook calls recently")
	errNotebookBusy        = errors.New("too many notebook calls are waiting")
	sha256HexPattern       = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// notebookOp is one call the Controller hands to the Worker: a notebook operation the
// Worker runs against the projects folder and answers with a result.
type notebookOp struct {
	worker    string // Only this Worker may take and answer a partition of a search.
	taker     string // The Worker that got the call. Only it can answer.
	id        string
	kind      string
	notebook  string
	args      json.RawMessage
	createdAt time.Time
	claimed   bool
	done      chan struct{}
	result    notebookOpResult
}

type notebookOpResult struct {
	ok      bool
	code    string
	message string
	data    json.RawMessage
}

// notebookRegistry holds pending notebook calls in memory. Nothing is persisted: the
// notebook folder is the source of truth, and each call is answered once.
type notebookRegistry struct {
	move       sync.Mutex
	transfers  map[string]transferStatus
	tries      map[string]*moveTry
	retry      *time.Timer
	mu         sync.Mutex
	now        func() time.Time
	reportedAt time.Time
	hotUntil   time.Time
	ops        []*notebookOp
	// makers holds the Worker that made a notebook, until the notebook is in the folder list.
	makers map[string]string
	// combines maps a combine request's idempotency key to the job it admitted, so a retry
	// returns that job without running the Worker's checks again. It is kept in memory only.
	combines map[combineKey]combineReplay
	// chooses maps a hand choice's idempotency key to the answer it got, so a retry gets it again.
	chooses map[combineKey]chooseReplay
}

func newNotebookRegistry(now func() time.Time) *notebookRegistry {
	return &notebookRegistry{now: now}
}

// enqueue adds a call for the Worker. It refuses when no Worker has synced recently or
// when too many calls are already waiting, in total or for one notebook.
func (n *notebookRegistry) enqueue(kind, notebook string, args json.RawMessage) (*notebookOp, error) {
	return n.enqueueFor("", kind, notebook, args)
}

func (n *notebookRegistry) enqueueFor(worker, kind, notebook string, args json.RawMessage) (*notebookOp, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	n.expireLocked(now)
	if n.reportedAt.IsZero() || now.Sub(n.reportedAt) > notebookWorkerTTL {
		return nil, errNotebookUnavailable
	}
	// Pieces of pictures have their own places, so a page full of pictures never keeps out a page someone saves.
	pictures := n.pictureReadsLocked()
	if kind == notebookReadPictureKind {
		if pictures >= maxPictureReads {
			return nil, errNotebookBusy
		}
	} else if len(n.ops)-pictures >= maxNotebookOps || n.pendingForLocked(worker, kind, notebook) >= maxNotebookOpsPerNotebook {
		return nil, errNotebookBusy
	}
	id, err := randomHex()
	if err != nil {
		return nil, errNotebookUnavailable
	}
	op := &notebookOp{worker: worker, id: id, kind: kind, notebook: notebook, args: args, createdAt: now, done: make(chan struct{})}
	n.ops = append(n.ops, op)
	n.hotUntil = now.Add(notebookHotWindow)
	return op, nil
}

// Searches have their own quota per Worker, separate from notebook creation.
func (n *notebookRegistry) pendingForLocked(worker, kind, notebook string) int {
	count := 0
	for _, op := range n.ops {
		if op.worker == worker && op.kind != notebookReadPictureKind && op.notebook == notebook && (kind == "search_pages") == (op.kind == "search_pages") {
			count++
		}
	}
	return count
}

func (n *notebookRegistry) pictureReadsLocked() int {
	count := 0
	for _, op := range n.ops {
		if op.kind == notebookReadPictureKind {
			count++
		}
	}
	return count
}

// expireLocked drops calls no Worker claimed within notebookOpExpiry.
func (n *notebookRegistry) expireLocked(now time.Time) {
	n.ops = slices.DeleteFunc(n.ops, func(op *notebookOp) bool {
		return !op.claimed && now.Sub(op.createdAt) > notebookOpExpiry
	})
}

// abandon removes a call whose browser request gave up waiting, so a late result is ignored.
func (n *notebookRegistry) abandon(op *notebookOp) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.ops = slices.DeleteFunc(n.ops, func(other *notebookOp) bool { return other == op })
}

// notebookSyncRequest is what the Worker sends on each notebook sync.
type notebookSyncRequest struct {
	WorkerID string              `json:"worker_id"`
	BootID   string              `json:"boot_id"`
	Results  []notebookResultDTO `json:"results"`
}

type notebookResultDTO struct {
	ID      string          `json:"id"`
	OK      bool            `json:"ok"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type notebookSyncResponse struct {
	Hot bool                `json:"hot"`
	Ops []notebookOpDeliver `json:"ops"`
}

type notebookOpDeliver struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Notebook string          `json:"notebook"`
	Args     json.RawMessage `json:"args"`
	QueuedMS int64           `json:"queued_ms"`
}

// takeMaker returns the Worker that made a notebook, once.
func (n *notebookRegistry) takeMaker(notebook string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	worker := n.makers[notebook]
	delete(n.makers, notebook)
	return worker
}

// syncNotebooks answers one notebook sync. Each call goes to the Worker that has the notebook.
func (h *Handler) syncNotebooks(req notebookSyncRequest) notebookSyncResponse {
	h.folders.reports.RLock()
	h.folders.mu.Lock()
	if watch := h.folders.transfer; watch != nil && watch.owner.worker == req.WorkerID && watch.owner.boot != req.BootID {
		watch.reason = moveChanged
	}
	h.folders.mu.Unlock()
	h.folders.reports.RUnlock()
	return h.notebooks.sync(req, h.folders.mayTake)
}

// sync records the Worker's answers, and hands the Worker every call that is not yet claimed and not another Worker's.
func (n *notebookRegistry) sync(req notebookSyncRequest, mayTake func(worker, notebook string) bool) notebookSyncResponse {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := n.now()
	n.reportedAt = now
	for _, result := range req.Results {
		for i, op := range n.ops {
			if op.id != result.ID || !op.claimed || op.taker != req.WorkerID {
				continue
			}
			op.result = notebookOpResult{ok: result.OK, code: result.Code, message: clipMessage(result.Message), data: result.Data}
			var made notebookSummary
			if op.kind == "create" || op.kind == notebookCreateNamedKind {
				if result.OK && json.Unmarshal(result.Data, &made) == nil && made.Name != "" {
					if n.makers == nil {
						n.makers = map[string]string{}
					}
					n.makers[made.Name] = req.WorkerID
				}
			}
			close(op.done)
			n.ops = slices.Delete(n.ops, i, i+1)
			break
		}
	}
	n.expireLocked(now)
	response := notebookSyncResponse{Hot: now.Before(n.hotUntil), Ops: []notebookOpDeliver{}}
	// Send at most one scan per batch, behind ordinary reads and writes.
	var search *notebookOp
	// Pieces of pictures go last. They ask for little and are few.
	var pictures []*notebookOp
	delivered := 0
	for _, op := range n.ops {
		if op.claimed {
			continue
		}
		where := op.notebook
		if op.kind == notebookCreateNamedKind {
			where = "" // It does not exist yet, so nobody has it.
		}
		if op.worker != "" {
			if op.worker != req.WorkerID {
				continue
			}
		} else if !mayTake(req.WorkerID, where) {
			continue
		}
		if op.kind == "search_pages" {
			if search == nil {
				search = op
			}
			continue
		}
		if op.kind == notebookReadPictureKind {
			pictures = append(pictures, op)
			continue
		}
		if len(response.Ops) > 0 && delivered+len(op.args) > notebookDeliverBytes {
			break
		}
		delivered += len(op.args)
		op.claimed, op.taker = true, req.WorkerID
		response.Ops = append(response.Ops, notebookOpDeliver{ID: op.id, Kind: op.kind, Notebook: op.notebook, Args: op.args, QueuedMS: now.Sub(op.createdAt).Milliseconds()})
	}
	if search != nil && delivered+len(search.args) <= notebookDeliverBytes {
		search.claimed, search.taker = true, req.WorkerID
		response.Ops = append(response.Ops, notebookOpDeliver{ID: search.id, Kind: search.kind, Args: search.args, QueuedMS: now.Sub(search.createdAt).Milliseconds()})
	}
	for _, op := range pictures {
		op.claimed, op.taker = true, req.WorkerID
		response.Ops = append(response.Ops, notebookOpDeliver{ID: op.id, Kind: op.kind, Notebook: op.notebook, Args: op.args, QueuedMS: now.Sub(op.createdAt).Milliseconds()})
	}
	return response
}

// validReportedNotebookTitle accepts a notebook title the Worker reports: 120 characters or
// fewer, with no control characters.
func validReportedNotebookTitle(title string) bool {
	if !utf8.ValidString(title) || utf8.RuneCountInString(title) > notebookTitleReportMax {
		return false
	}
	for _, r := range title {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// remoteNotebookSync is the Worker's notebook endpoint.
func (h *Handler) remoteNotebookSync(w http.ResponseWriter, r *http.Request) {
	var request notebookSyncRequest
	if !decodeRemoteWorkerJSON(w, r, &request, maxNotebookSyncBytes) {
		return
	}
	if !remoteWorkerIDPattern.MatchString(request.WorkerID) || !remoteWorkerIDPattern.MatchString(request.BootID) || len(request.Results) > maxNotebookResults {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	for _, result := range request.Results {
		if !folderActionIDPattern.MatchString(result.ID) || len(result.Code) > maxNotebookCodeBytes || len(result.Data) > maxNotebookDataBytes {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
			return
		}
	}
	writeJSON(w, http.StatusOK, h.syncNotebooks(request))
}

// notebookRoute is a parsed /v1/folder/notebooks path.
type notebookRoute struct {
	root bool
	name string
	// file is the page's base name, such as plan.md. It is empty for the page list.
	file string
	// history is set for a page's version list. version names one version of the page, and
	// restore is set for restoring that version.
	history bool
	version string
	restore bool
	// result is the job ID of an agent result in the notebook. resultAction is empty for the
	// review, and otherwise one of keep, discard or restore-before.
	result       string
	resultAction string
	// working is set for the list of hand-offs an agent is working on or that wait for review.
	working bool
	// search is set for the search of every notebook's pages, and links for the pages that link to file.
	search bool
	links  bool
	// download is set for the notebook's zip of its pages.
	download bool
	// docx is set for one page as a Word file, at download/<page>.docx. file is then the page's .md name.
	docx bool
	// sources is set for the list of files in the notebook's sources folder.
	sources bool
	// pictures is set for the pictures beside the pages: adding one, or reading the one picture names. With result,
	// picture is one the job left, or one it found when before is set.
	pictures bool
	picture  string
	before   bool
	// live names a live page route: open, events, steps, presence, save, or a suggestion decision
	// (keep, drop, keep-all, drop-all), or a comment route. suggestion is the suggestion ID of a single
	// keep or drop.
	live       string
	suggestion string
	// comment and message name a page comment and one of its messages, for the comment routes: comment,
	// reply, resolve, reopen and delete-message.
	comment string
	message string
	// delegations is set for the delegation routes. delegation is a delegation's ID, empty to create
	// one; cancel is set for its cancel.
	delegations bool
	delegation  string
	cancel      bool
}

// notebookResultActions are the actions on a result, after its review route.
var notebookResultActions = []string{"keep", "discard", "restore-before", "combine", "choose", "decide"}

func isNotebookPath(path string) bool {
	return path == "/v1/folder/notebooks" || strings.HasPrefix(path, "/v1/folder/notebooks/")
}

// notebookRouteSpec is one notebook route: its path after /v1/folder/notebooks, the methods it takes,
// and the notebookRoute it parses to. matchPath says what each {name} in a pattern matches.
type notebookRouteSpec struct {
	pattern string
	methods []string
	route   func(params map[string]string) notebookRoute
}

// notebookRoutes is the one list of notebook routes. It is part of routes, so a new route is added here only.
var notebookRoutes = []notebookRouteSpec{
	{"", []string{http.MethodGet, http.MethodPost}, func(map[string]string) notebookRoute { return notebookRoute{root: true} }},
	{"search", []string{http.MethodGet}, func(map[string]string) notebookRoute { return notebookRoute{search: true} }},
	{"working", []string{http.MethodGet}, func(map[string]string) notebookRoute { return notebookRoute{working: true} }},
	{"{name}/pages", []string{http.MethodGet}, func(p map[string]string) notebookRoute { return notebookRoute{name: p["name"]} }},
	{"{name}/download", []string{http.MethodGet}, func(p map[string]string) notebookRoute { return notebookRoute{name: p["name"], download: true} }},
	{"{name}/download/{docx}", []string{http.MethodGet}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], file: strings.TrimSuffix(p["docx"], ".docx") + ".md", docx: true}
	}},
	{"{name}/sources", []string{http.MethodGet, http.MethodPost}, func(p map[string]string) notebookRoute { return notebookRoute{name: p["name"], sources: true} }},
	{"{name}/pictures", []string{http.MethodPost}, func(p map[string]string) notebookRoute { return notebookRoute{name: p["name"], pictures: true} }},
	{"{name}/pictures/{file}", []string{http.MethodGet}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], pictures: true, picture: p["file"]}
	}},
	{"{name}/pages/{file}", []string{http.MethodGet, http.MethodPut}, func(p map[string]string) notebookRoute { return notebookRoute{name: p["name"], file: p["file"]} }},
	{"{name}/pages/{file}/links", []string{http.MethodGet}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], file: p["file"], links: true}
	}},
	{"{name}/pages/{file}/history", []string{http.MethodGet}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], file: p["file"], history: true}
	}},
	{"{name}/pages/{file}/history/{version}", []string{http.MethodGet}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], file: p["file"], version: p["version"]}
	}},
	{"{name}/pages/{file}/history/{version}/restore", []string{http.MethodPost}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], file: p["file"], version: p["version"], restore: true}
	}},
	{"{name}/pages/{file}/live", []string{http.MethodGet}, liveRoute("open")},
	{"{name}/pages/{file}/live/events", []string{http.MethodGet}, liveRoute("events")},
	{"{name}/pages/{file}/live/steps", []string{http.MethodPost}, liveRoute("steps")},
	{"{name}/pages/{file}/live/presence", []string{http.MethodPost}, liveRoute("presence")},
	{"{name}/pages/{file}/live/save", []string{http.MethodPost}, liveRoute("save")},
	{"{name}/pages/{file}/live/suggestions/keep-all", []string{http.MethodPost}, liveRoute("keep-all")},
	{"{name}/pages/{file}/live/suggestions/drop-all", []string{http.MethodPost}, liveRoute("drop-all")},
	{"{name}/pages/{file}/live/suggestions/{suggestion}/{decision}", []string{http.MethodPost}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], file: p["file"], live: p["decision"], suggestion: p["suggestion"]}
	}},
	{"{name}/pages/{file}/live/comments", []string{http.MethodPost}, liveRoute("comment")},
	{"{name}/pages/{file}/live/comments/{comment}/replies", []string{http.MethodPost}, liveRoute("reply")},
	{"{name}/pages/{file}/live/comments/{comment}/resolve", []string{http.MethodPost}, liveRoute("resolve")},
	{"{name}/pages/{file}/live/comments/{comment}/reopen", []string{http.MethodPost}, liveRoute("reopen")},
	{"{name}/pages/{file}/live/comments/{comment}/messages/{message}", []string{http.MethodDelete}, liveRoute("delete-message")},
	{"{name}/delegations", []string{http.MethodPost}, func(p map[string]string) notebookRoute { return notebookRoute{name: p["name"], delegations: true} }},
	{"{name}/delegations/{delegation}", []string{http.MethodGet}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], delegations: true, delegation: p["delegation"]}
	}},
	{"{name}/delegations/{delegation}/cancel", []string{http.MethodPost}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], delegations: true, delegation: p["delegation"], cancel: true}
	}},
	{"{name}/results/{result}", []string{http.MethodGet}, func(p map[string]string) notebookRoute { return notebookRoute{name: p["name"], result: p["result"]} }},
	{"{name}/results/{result}/pictures/before/{file}", []string{http.MethodGet}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], result: p["result"], picture: p["file"], before: true}
	}},
	{"{name}/results/{result}/pictures/after/{file}", []string{http.MethodGet}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], result: p["result"], picture: p["file"]}
	}},
	{"{name}/results/{result}/{action}", []string{http.MethodPost}, func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], result: p["result"], resultAction: p["action"]}
	}},
}

func liveRoute(live string) func(map[string]string) notebookRoute {
	return func(p map[string]string) notebookRoute {
		return notebookRoute{name: p["name"], file: p["file"], live: live, comment: p["comment"], message: p["message"]}
	}
}

// notebookTypingRoutes are the patterns of the routes with route.typing set.
var notebookTypingRoutes = []string{"{name}/pages/{file}/live/steps", "{name}/pages/{file}/live/presence"}

// notebookRouteQueries lists, by pattern, the routes that take query parameters and the parameters
// each takes. Every other notebook route takes none.
var notebookRouteQueries = map[string][]string{
	"search":                          {"q"},
	"{name}/sources":                  {"file", "download"},
	"{name}/pages":                    {"links"},
	"{name}/pages/{file}/history":     {"latest"},
	"{name}/pages/{file}/live/events": {"client_id", "epoch", "from_seq"},
}

// path returns the route's whole path pattern; see matchPath.
func (spec notebookRouteSpec) path() string {
	if spec.pattern == "" {
		return "/v1/folder/notebooks"
	}
	return "/v1/folder/notebooks/" + spec.pattern
}

// findNotebookRoute returns the route spec a notebook path matches and its parsed route.
func findNotebookRoute(path string) (notebookRouteSpec, notebookRoute, bool) {
	for _, spec := range notebookRoutes {
		if params, ok := matchPath(spec.path(), path); ok {
			return spec, spec.route(params), true
		}
	}
	return notebookRouteSpec{}, notebookRoute{}, false
}

// PathEncodingAllowed reports whether u's path is written as the API takes it: as plain text, with no part encoded. Only
// the page or picture in a notebook's address may be, because it has a name such as Opening hours.md. The dashboard proxy
// and the API both use it.
func PathEncodingAllowed(u *url.URL) bool {
	written, path := u.EscapedPath(), u.Path
	if written == path {
		return true
	}
	apiPath := strings.TrimPrefix(path, "/ui/api")
	route, ok := parseNotebookRoute(apiPath)
	if !ok || !projectsfolder.ValidPagePath("pages/"+route.file) && !projectsfolder.ValidPictureName(route.picture) {
		return false
	}
	// A page or picture stands after the notebook's name and one more part, as in /v1/folder/notebooks/{name}/pages/{file}.
	// A result's picture stands last.
	page := strings.Count(path[:len(path)-len(apiPath)]+"/v1/folder/notebooks/{name}/pages/", "/")
	if route.result != "" {
		page = strings.Count(path, "/")
	}
	writtenParts, parts := strings.Split(written, "/"), strings.Split(path, "/")
	if len(writtenParts) != len(parts) {
		return false
	}
	writtenParts[page] = parts[page]
	return slices.Equal(writtenParts, parts)
}

func parseNotebookRoute(path string) (notebookRoute, bool) {
	_, route, ok := findNotebookRoute(path)
	return route, ok
}

// NotebookRouteAllowed reports whether method on path, an API path, is a notebook route. The dashboard
// proxy uses it, so the proxy allows exactly the routes the API serves.
func NotebookRouteAllowed(path, method string) bool {
	return isNotebookPath(path) && notebookRouteAllowed(path, method)
}

// NotebookResultActions returns a copy so the proxy contract test covers new actions automatically.
func NotebookResultActions() []string {
	return slices.Clone(notebookResultActions)
}

func notebookRouteAllowed(path, method string) bool {
	spec, _, ok := findNotebookRoute(path)
	return ok && slices.Contains(spec.methods, method)
}

// NotebookRouteQueryAllowed reports whether query, already parsed, fits method on path, an API
// notebook path: each parameter is one the route takes, given once and not empty. The dashboard
// proxy and the API both use it, so they admit the same query parameters.
func NotebookRouteQueryAllowed(path, method string, query url.Values) bool {
	if !isNotebookPath(path) {
		return false
	}
	spec, _, ok := findNotebookRoute(path)
	if !ok || !slices.Contains(spec.methods, method) {
		return false
	}
	if spec.pattern == "{name}/sources" && len(query) > 0 && (method != http.MethodGet || !query.Has("file") || query.Has("download") && query.Get("download") != "true") {
		return false
	}
	allowed := notebookRouteQueries[spec.pattern]
	for key, values := range query {
		if !slices.Contains(allowed, key) || len(values) != 1 || values[0] == "" {
			return false
		}
	}
	return true
}

func (h *Handler) serveNotebook(w http.ResponseWriter, r *http.Request, caller restserver.Principal) {
	principal, person := caller.ID, h.viewer(r, caller)
	route, ok := parseNotebookRoute(r.URL.Path)
	if !ok || !notebookRouteAllowed(r.URL.Path, r.Method) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if route.search {
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		if !projectsfolder.ValidPageQuery(q) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Enter 1 to 200 characters to search pages.")
			return
		}
		if data, ok := h.awaitNotebookCall(w, r, "search_pages", "", person.pageSearch(q)); ok {
			writeNotebookAnswer(w, h.withPageIDs("", person.OpenPages(data)))
		}
		return
	}
	if route.working {
		h.listWorkingHandOffs(w, r, caller)
		return
	}
	if route.root {
		if r.Method == http.MethodGet {
			listNotebooks(w, person)
			return
		}
		h.createNotebook(w, r, person)
		return
	}
	// Every route below reads or changes this one notebook, so this is the gate for all of them.
	if !projectsfolder.ValidName(route.name) || !person.CanOpen(route.name) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if !route.inDatabase() {
		if err := h.refuseInDatabase(r.Context(), route.name); err != nil {
			writePageAnswer(w, nil, err)
			return
		}
	}
	if route.result != "" {
		h.serveNotebookResult(w, r, route, caller)
		return
	}
	if route.delegations {
		h.serveDelegations(w, r, route, principal)
		return
	}
	if route.download {
		h.downloadNotebook(w, r, route.name, person)
		return
	}
	if route.docx {
		if !projectsfolder.ValidPagePath("pages/" + route.file) {
			writeError(w, http.StatusBadRequest, "invalid_request", projectsfolder.ErrBadPageName.Error())
			return
		}
		h.downloadPageDocx(w, r, route.name, route.file)
		return
	}
	if (route.pictures || route.sources) && r.Method == http.MethodPost {
		h.addNotebookFile(w, r, route, person)
		return
	}
	if route.pictures {
		h.servePicture(w, r, person, pictureKey{notebook: route.name, file: route.picture})
		return
	}
	if route.sources && r.URL.Query().Has("file") {
		h.serveSource(w, r, route.name, person)
		return
	}
	if route.sources {
		data, ok := h.awaitNotebookCall(w, r, "list_sources", route.name, map[string]string{})
		if !ok {
			return
		}
		if homes, err := notebookHomes(r.Context(), h.notes, route.name); err != nil {
			writePageAnswer(w, nil, err)
			return
		} else if len(homes) > 0 && !homes[0].Copying {
			writeNotebookAnswer(w, withReviewField(data, "web_research", h.webResearchError(r.Context(), route.name) == ""))
			return
		}
		data = withReviewField(data, "web_research", h.webResearchError(r.Context(), route.name) == "")
		// The folder is named as the launcher shows it, so the page can say where to put source files.
		writeNotebookAnswer(w, withReviewField(data, "folder", path.Join(h.folders.display, route.name, projectsfolder.SourcesDir)))
		return
	}
	if route.file == "" {
		args := map[string]string{}
		if r.URL.Query().Get("links") == "true" {
			args["links"] = "true"
		}
		if data, ok := h.awaitNotebookCall(w, r, "list_pages", route.name, args); ok {
			writeNotebookAnswer(w, h.withPageIDs(route.name, data))
		}
		return
	}
	pagePath := "pages/" + route.file
	if !projectsfolder.ValidPagePath(pagePath) {
		writeError(w, http.StatusBadRequest, "invalid_request", projectsfolder.ErrBadPageName.Error())
		return
	}
	if route.links {
		h.notebookCall(w, r, http.StatusOK, "page_links", route.name, map[string]string{"path": pagePath})
		return
	}
	if route.live != "" {
		h.serveLive(w, r, route, pagePath, person)
		return
	}
	if route.history || route.version != "" {
		if route.version != "" && !projectsfolder.ValidVersionID(route.version) {
			writeError(w, http.StatusNotFound, "not_found", projectsfolder.ErrVersionNotFound.Error())
			return
		}
		h.serveHistory(w, r, route, pagePath, principal)
		return
	}
	if r.Method == http.MethodGet {
		data, err := h.pages.Read(r.Context(), route.name, pagePath)
		h.writePage(w, route.name, data, err)
		return
	}
	h.savePage(w, r, route.name, pagePath, caller)
}

// serveNotebookResult answers the review of an agent result in a notebook, and its Keep,
// Discard and restore-before actions. The job must be a succeeded job of this notebook. The
// current home checks the saved result itself.
func (h *Handler) serveNotebookResult(w http.ResponseWriter, r *http.Request, route notebookRoute, caller restserver.Principal) {
	principal := caller.ID
	if !remoteJobIDPattern.MatchString(route.result) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	person := h.viewer(r, caller)
	job, err := person.Job(route.result)
	if err != nil || job.ID != route.result || job.Request.Repository != route.name || job.Status != restjobs.StatusSucceeded ||
		(caller.Role == "submitter" && job.Submitter != principal) {
		writeError(w, http.StatusNotFound, "not_found", "Resource not found.")
		return
	}
	if route.resultAction == "" || route.resultAction == "decide" {
		homes, err := notebookHomes(r.Context(), h.notes, route.name)
		if err != nil {
			writePageAnswer(w, nil, err)
			return
		}
		if len(homes) > 0 {
			if homes[0].Copying {
				writePageAnswer(w, nil, errNotebookMoving)
				return
			}
			if route.resultAction == "decide" {
				h.decideDatabaseResult(w, r, job, person)
				return
			}
			h.reviewDatabaseResult(w, r, route, job, person)
			return
		}
	}
	if route.picture != "" {
		h.servePicture(w, r, person, pictureKey{notebook: route.name, file: route.picture, result: route.result[:8], before: route.before})
		return
	}
	if r.Method != http.MethodGet {
		defer h.notebooks.retryMove(route.name)
	}
	args := map[string]any{"short_id": route.result[:8]}
	switch route.resultAction {
	case "decide":
		writeNotFound(w)
	case "":
		h.reviewResult(w, r, route.name, job, args)
	case "keep":
		kind, ok := readKeep(w, r, args)
		if !ok {
			return
		}
		keepArgs(job, args)
		if job.ClaimedAgent != "" {
			args["credits"] = h.pageCredits(principal, job.ClaimedAgent)
		}
		h.settleResult(w, r, kind, job, args, "result_kept", person)
	case "discard":
		h.notebookCall(w, r, http.StatusOK, "discard", route.name, args)
	case "restore-before":
		args["credits"] = h.pageCredits(principal, "")
		h.settleResult(w, r, "restore_before", job, args, "result_restored", person)
	case "combine":
		h.combineResult(w, r, route.name, job, principal)
	case "choose":
		if job.ClaimedAgent != "" {
			args["credits"] = h.pageCredits(principal, job.ClaimedAgent)
		}
		h.chooseResult(w, r, route.name, job, args, person)
	}
}

// settleResult keeps or restores a result, then moves its ticket and shows the new text in the pages people have open.
// It also moves the ticket when the Worker refuses because that was done before, so pressing Keep again finishes a
// ticket that an earlier Keep left open.
func (h *Handler) settleResult(w http.ResponseWriter, r *http.Request, kind string, result restjobs.Snapshot, args any, done string, person viewer) {
	unlock, ok := h.lockResult(w, r, result.ID)
	if !ok {
		return
	}
	defer unlock()
	if kind == "restore_before" {
		if err := h.checkRestore(r.Context(), person, result); err != nil {
			h.writeManagerError(w, err)
			return
		}
	}
	var planConflict bool
	var refusal *notebookCallError
	data, err := h.backend.callNotebook(r.Context(), kind, result.Request.Repository, args)
	if err == nil {
		h.moveAssetIDs(result.Request.Repository, result.ID, data)
	}
	if err == nil || refusedAs(err, done) {
		if kind == "restore_before" {
			// A new plan may have started during the Worker call. The pages are already restored.
			planConflict = errors.Is(h.reopenKept(r.Context(), person, result), restjobs.ErrPlanRunning)
		} else {
			if errors.As(err, &refusal) {
				data = refusal.data // The Worker names the changed pages also when it kept them before.
			}
			h.linkKept(r.Context(), result, data)
			_ = h.finishKept(r.Context(), person, result)
		}
	}
	if err == nil {
		h.live.refreshNotebook(r.Context(), h.pages, result.Request.Repository)
	}
	switch {
	case errors.As(err, &refusal):
		refusal.respond(w)
	case planConflict:
		var answer map[string]any
		if json.Unmarshal(data, &answer) != nil || answer == nil {
			answer = map[string]any{"done": true}
		}
		answer["ticket_reopened"] = false
		answer["message"] = "Pages restored. The ticket stayed closed because another plan is open."
		writeJSON(w, http.StatusOK, answer)
	case err == nil:
		writeNotebookAnswer(w, data)
	}
}

// refusedAs reports whether a notebook call was refused with this code.
func refusedAs(err error, code string) bool {
	var refusal *notebookCallError
	return errors.As(err, &refusal) && refusal.code == code
}

// notebookKeepSupportedKind is the Worker call of a Keep that leaves out the pages it cannot keep.
const notebookKeepSupportedKind = "keep_supported"

// Older Workers ignore unknown arguments. A separate kind makes them refuse instead of saving unchecked pages.
const notebookKeepReviewedKind = "keep_reviewed"

// notebookKindUnknownMessage is the Worker's refusal for an operation kind it does not know. A
// Worker built before keep_supported refuses that kind with this message.
const notebookKindUnknownMessage = "that notebook action is not known"

// workerOutdatedMessage is what the person sees when the Worker holding the notebook is too old for
// a Keep that leaves out pages.
const workerOutdatedMessage = "Factory's helper for this notebook is an older version. Update it to keep only some pages, or discard these changes."

// pagesOutdatedMessage answers a search, or a list of linking pages, that the Worker is too old to know.
const pagesOutdatedMessage = "Factory's helper for your notebooks is an older version. Update it to search pages and see links between them."

// earlierPageNameMessage is what a Worker answers that takes only lowercase page names. This server asks a Worker only
// about names that are fine, so the Worker is an older one.
const earlierPageNameMessage = "That page name cannot be used. Use lowercase letters, numbers, dashes and dots, ending in .md."

const pageNameOutdatedMessage = "Factory's helper for your notebooks is an older version. Update it to use a page with this name."

// readKeep selects the Worker action. An empty body, including an empty chunked body, means Keep all.
func readKeep(w http.ResponseWriter, r *http.Request, args map[string]any) (string, bool) {
	reader := bufio.NewReader(r.Body)
	if _, err := reader.Peek(1); errors.Is(err, io.EOF) {
		return "keep", true
	}
	r.Body = io.NopCloser(reader)
	var input struct {
		SkipPagesWithProblems bool            `json:"skip_pages_with_problems"`
		ExpectedPaths         json.RawMessage `json:"expected_paths"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, maxNotebookRequestBytes) {
		return "", false
	}
	if input.ExpectedPaths != nil {
		var paths []string
		if !input.SkipPagesWithProblems || json.Unmarshal(input.ExpectedPaths, &paths) != nil || paths == nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
			return "", false
		}
		args["expected_paths"] = paths
		return notebookKeepReviewedKind, true
	}
	if input.SkipPagesWithProblems {
		return notebookKeepSupportedKind, true
	}
	return "keep", true
}

// keepArgs adds the request and the superseded results that a Keep of this job sends to the
// Worker. A combine result is kept under the original request, and it replaces the result it
// combined; a combine of a combine also replaces the root original it came from.
func keepArgs(job restjobs.Snapshot, args map[string]any) {
	args["request"] = job.Request.Task
	combine := job.Request.Combine
	if combine == nil {
		return
	}
	args["request"] = combine.Request
	supersedes := combine.Result[:8]
	if combine.Original != combine.Result {
		supersedes += "," + combine.Original[:8]
	}
	args["supersedes"] = supersedes
}

// notebookExport is the Worker's answer to an export call: each listed page's file name and text.
type notebookExport struct {
	Pages []struct {
		File    string `json:"file"`
		Content string `json:"content"`
	} `json:"pages"`
}

// downloadNotebook sends the notebook's pages and pictures as one zip, with one entry for each, named as the page list
// names them. Only what the page list shows is in the zip. The pages come in one answer. The
// pictures follow one after another, so a notebook with many of them can still be downloaded.
func (h *Handler) downloadNotebook(w http.ResponseWriter, r *http.Request, name string, person viewer) {
	data, ok := h.awaitNotebookCall(w, r, "export_pages", name, map[string]string{})
	if !ok {
		return
	}
	var export notebookExport
	valid := json.Unmarshal(data, &export) == nil
	for _, page := range export.Pages {
		valid = valid && projectsfolder.ValidPagePath("pages/"+page.File)
	}
	if !valid {
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
		return
	}
	if data, ok = h.awaitNotebookCall(w, r, "list_pages", name, map[string]string{}); !ok {
		return
	}
	// An older Worker lists no pictures.
	var list struct {
		Pictures []projectsfolder.Picture `json:"pictures"`
	}
	if json.Unmarshal(data, &list) != nil {
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, name))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	allowSlowReader(w)
	w.WriteHeader(http.StatusOK)
	// From here on a failed write means that the browser left.
	archive := zip.NewWriter(w)
	for _, page := range export.Pages {
		if writeZipEntry(archive, page.File, zip.Deflate, time.Time{}, []byte(page.Content)) != nil {
			return
		}
	}
	if h.zipPictures(r.Context(), w, archive, name, list.Pictures, person) == nil {
		_ = archive.Close()
	}
}

func writeZipEntry(archive *zip.Writer, name string, method uint16, modified time.Time, content []byte) error {
	entry, err := archive.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: modified})
	if err == nil {
		_, err = entry.Write(content)
	}
	return err
}

// serveHistory answers the history routes of one page: the version list, one old version, and
// restoring that version.
func (h *Handler) serveHistory(w http.ResponseWriter, r *http.Request, route notebookRoute, pagePath, principal string) {
	if route.restore {
		h.restoreVersion(w, r, route.name, pagePath, route.version, principal)
		return
	}
	kind, args := "history", map[string]string{"path": pagePath, "include_credits": "yes"}
	latest := route.history && r.URL.Query().Get("latest") == "true"
	if latest {
		args["latest"] = "yes"
	}
	if route.version != "" {
		kind, args["version"] = "read_version", route.version
	}
	data, ok := h.awaitNotebookCall(w, r, kind, route.name, args)
	if !ok {
		return
	}
	// Keep commit subjects include private request text, even in existing notebooks.
	var history struct {
		Versions  []projectsfolder.Version
		Truncated bool
		Version   projectsfolder.Version
		Content   string
	}
	if json.Unmarshal(data, &history) != nil {
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
		return
	}
	if route.version != "" {
		writeJSON(w, http.StatusOK, map[string]any{"version": h.pageVersion(history.Version, principal, isDashboardSubmitter(r)), "content": history.Content})
		return
	}
	// Older Workers ignore the option and send the whole list.
	if latest && len(history.Versions) > 1 {
		history.Versions = history.Versions[:1]
	}
	versions := make([]pageVersion, len(history.Versions))
	for i, v := range history.Versions {
		versions[i] = h.pageVersion(v, principal, isDashboardSubmitter(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": versions, "truncated": history.Truncated})
}

// restoreVersion saves an old version of a page as the person's new save. The base hash is the
// hash of the page the person was looking at; a page that changed since is refused with 409.
func (h *Handler) restoreVersion(w http.ResponseWriter, r *http.Request, name, pagePath, version, principal string) {
	var input struct {
		BaseHash string `json:"base_hash"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, maxNotebookRequestBytes) {
		return
	}
	if !sha256HexPattern.MatchString(input.BaseHash) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	key, err := h.livePageKey(r.Context(), name, pagePath)
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	if live := h.live.lookup(name, key); live != nil {
		h.restoreLivePage(w, r, live, version, input.BaseHash, principal)
		return
	}
	data, err := h.pages.Restore(r.Context(), name, pagePath, version, input.BaseHash, h.pageCredits(principal, ""))
	h.writePage(w, name, data, err)
}

// notebookSummary is one ready notebook in the notebook list.
type notebookSummary struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

// listNotebooks answers from the Worker's last folder report and the database, so it needs no call.
func listNotebooks(w http.ResponseWriter, person viewer) {
	ready := person.Notebooks()
	if ready == nil {
		writeError(w, http.StatusServiceUnavailable, "folder_unavailable", folderUnavailable)
		return
	}
	notebooks := []notebookSummary{}
	for _, notebook := range ready {
		notebooks = append(notebooks, notebookSummary{Name: notebook.Name, Title: notebook.Title})
	}
	writeJSON(w, http.StatusOK, map[string][]notebookSummary{"notebooks": notebooks})
}

// notebookCreateNamedKind makes a notebook under a name this server chose. An old Worker refuses it.
const notebookCreateNamedKind = "create_named"

// notebookChangingKinds are the calls after which a note or a picture of the notebook is new, changed or gone.
var notebookChangingKinds = []string{"create", notebookCreateNamedKind, "save_page", "restore_page", notebookAddPictureKind, "keep", notebookKeepSupportedKind, notebookKeepReviewedKind, "choose", "restore_before"}

const createOutdatedMessage = "Factory's helper for your notebooks is an older version. Update it to add a notebook."

func (h *Handler) createNotebook(w http.ResponseWriter, r *http.Request, maker viewer) {
	var input struct {
		Title    string  `json:"title"`
		Template string  `json:"template"`
		Project  *string `json:"project"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, folderRequestBytes) {
		return
	}
	title := strings.TrimSpace(input.Title)
	if !projectsfolder.ValidNotebookTitle(title) {
		writeError(w, http.StatusBadRequest, "invalid_request", projectsfolder.ErrBadTitle.Error())
		return
	}
	template := input.Template
	if template == "" {
		template = notebookDefaultTemplate
	}
	if !slices.Contains(projectsfolder.NotebookTemplateIDs(), template) {
		writeError(w, http.StatusBadRequest, "invalid_request", projectsfolder.ErrUnknownTemplate.Error())
		return
	}
	if input.Project != nil {
		// A project they do not see is refused like one that never was, before anything is made.
		seen, _, err := maker.ProjectGroups(r.Context())
		if err == nil && projectGroupByID(seen, *input.Project) == nil {
			err = restjobs.ErrNotFound
		}
		if err != nil {
			h.writeProjectGroupError(w, err)
			return
		}
	}
	if h.notes != nil {
		h.createDatabaseNotebook(w, r, maker, title, template, input.Project)
		return
	}
	args := map[string]string{"title": title, "template": template}
	access, err := maker.access()
	if err != nil {
		h.writeManagerError(w, errProjectsUnavailable)
		return
	}
	kind, name := "create", ""
	if !access.AllOpen {
		// The access is stored before the notebook exists, so no answer or folder report makes it known without.
		kind, name = notebookCreateNamedKind, projectsfolder.RandomNotebookName(title)
		if err := h.keepForMaker(r.Context(), name, maker); err != nil {
			h.writeManagerError(w, errProjectsUnavailable)
			return
		}
	}
	data, ok := h.awaitNotebookCall(w, r, kind, name, args)
	if !ok {
		return
	}
	created := h.noteNotebookCreated(data)
	if kind == "create" {
		h.leaveOldProject(r.Context(), created, maker)
		h.keepFirstLimit(r.Context(), created, maker)
	}
	if input.Project != nil {
		var notebook notebookSummary
		_ = json.Unmarshal(data, &notebook)
		h.answerPlaced(w, r, notebook, *input.Project, maker)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(append(data, '\n'))
}

// keepFirstLimit gives a new notebook its maker's access when the first project was limited while it was made. Without
// its own access it stays closed.
func (h *Handler) keepFirstLimit(ctx context.Context, created string, maker viewer) {
	if access, err := maker.fresh().access(); err == nil && !access.AllOpen {
		if _, known := access.Projects[created]; !known && created != "" {
			if err := h.keepForMaker(ctx, created, maker); err != nil {
				log.Printf("the access of a new notebook was not stored; only the admin can open it")
			}
		}
	}
}

// answerPlaced puts a new notebook in the project it was asked for and says whether it is there.
func (h *Handler) answerPlaced(w http.ResponseWriter, r *http.Request, notebook notebookSummary, project string, maker viewer) {
	writeJSON(w, http.StatusCreated, struct {
		notebookSummary
		Placed bool `json:"placed"`
	}{notebook, h.placeNotebook(r.Context(), notebook.Name, project, maker.fresh())})
}

// keepForMaker lets only the maker of a notebook open it, besides the admin, who is never stored as a member.
func (h *Handler) keepForMaker(ctx context.Context, name string, maker viewer) error {
	store, ok := h.manager.(restjobs.ProjectAccessStore)
	if !ok {
		return errProjectsUnavailable
	}
	_, err := store.SetProjectAccess(ctx, makersAccess(name, maker))
	return err
}

func makersAccess(name string, maker viewer) restjobs.ProjectAccessChange {
	change := restjobs.ProjectAccessChange{Alias: name, Limited: true, ChangedBy: maker.caller.ID}
	if !maker.operator() {
		change.Members = []string{maker.caller.ID}
	}
	return change
}

func (h *Handler) savePage(w http.ResponseWriter, r *http.Request, name, pagePath string, caller restserver.Principal) {
	var input struct {
		Content  string `json:"content"`
		BaseHash string `json:"base_hash"`
	}
	if !decodeRemoteWorkerJSON(w, r, &input, maxNotebookRequestBytes) {
		return
	}
	if len(input.Content) > projectsfolder.MaxPageBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "page_too_large", projectsfolder.ErrPageTooLarge.Error())
		return
	}
	if input.BaseHash != "" && !sha256HexPattern.MatchString(input.BaseHash) {
		writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		return
	}
	if agent, ok := actingAgent(r); ok {
		h.agentPage(w, r, name, pagePath, input.Content, input.BaseHash, caller, agent)
		return
	}
	key := pagePath
	if input.BaseHash != "" {
		var err error
		key, err = h.livePageKey(r.Context(), name, pagePath)
		if err != nil {
			writePageAnswer(w, nil, err)
			return
		}
	}
	if live := h.live.lookup(name, key); live != nil {
		h.saveLivePage(w, r, live, input.Content, input.BaseHash, caller.ID)
		return
	}
	data, err := h.pages.Save(r.Context(), name, pagePath, input.Content, input.BaseHash, h.pageCredits(caller.ID, ""))
	h.writePage(w, name, data, err)
}

// notebookCall makes one call to the notebook's backend and writes its data as the response.
func (h *Handler) notebookCall(w http.ResponseWriter, r *http.Request, status int, kind, notebook string, args any) {
	data, ok := h.awaitNotebookCall(w, r, kind, notebook, args)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}

// awaitNotebookCall makes one call to the notebook's backend and returns its data. When the call fails, its refusal is
// written here and ok is false. When the request ends first, nothing is written and ok is false.
func (h *Handler) awaitNotebookCall(w http.ResponseWriter, r *http.Request, kind, notebook string, args any) (json.RawMessage, bool) {
	data, ok, refusal := h.answerNotebookCall(r, kind, notebook, args)
	if refusal != nil {
		refusal(w)
	}
	return data, ok
}

// answerNotebookCall is awaitNotebookCall without the response. When the call gets no data, refusal
// writes the response a refusal gets. It is nil when the request ended first, so nothing is written.
func (h *Handler) answerNotebookCall(r *http.Request, kind, notebook string, args any) (json.RawMessage, bool, func(http.ResponseWriter)) {
	data, err := h.backend.callNotebook(r.Context(), kind, notebook, args)
	var refusal *notebookCallError
	switch {
	case errors.As(err, &refusal):
		return nil, false, refusal.respond
	case err != nil:
		return nil, false, nil
	}
	return data, true, nil
}

// callNotebook queues one call and waits for the Worker's answer. A call the Worker does not answer in time is
// abandoned. A call that gets no data returns a *notebookCallError, or ctx's error when ctx ended first.
func (p workerPages) callNotebook(ctx context.Context, kind, notebook string, args any) (json.RawMessage, error) {
	if asked, ok := args.(pageSearchArgs); kind == "search_pages" && ok {
		plan := p.h.folders.searchPlan(asked.Notebooks)
		if plan.groups != nil {
			return p.searchGroups(ctx, asked, plan)
		}
		return p.callWorker(ctx, plan.only, kind, notebook, args)
	}
	return p.callWorker(ctx, "", kind, notebook, args)
}

var errNoNotebookWorker = &notebookCallError{respond: func(w http.ResponseWriter) {
	writeError(w, http.StatusServiceUnavailable, "notebook_unavailable", notebookUnavailable)
}}

var errNotebookTimeout = &notebookCallError{respond: func(w http.ResponseWriter) {
	writeError(w, http.StatusGatewayTimeout, "notebook_timeout", notebookTimeoutMessage)
}}

func (p workerPages) callWorker(ctx context.Context, worker, kind, notebook string, args any) (json.RawMessage, error) {
	refuse := func(code string, respond func(http.ResponseWriter)) error {
		return &notebookCallError{code: code, respond: respond}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, refuse("", func(w http.ResponseWriter) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Request is invalid.")
		})
	}
	if _, away := p.h.folders.holder(notebook); away {
		return nil, errNoNotebookWorker
	}
	var op *notebookOp
	enqueue := func() { op, err = p.h.notebooks.enqueueFor(worker, kind, notebook, raw) }
	if p.h.notes != nil && notebook != "" && !slices.Contains(notebookReadKinds, kind) {
		limited, cancel := context.WithTimeout(ctx, notebookWaitTimeout)
		guardErr := p.h.notes.GuardWorkerWrite(limited, notebook, enqueue)
		cancel()
		if errors.Is(guardErr, restjobs.ErrNotebookNotOnWorker) {
			return nil, errNotebookMoving
		}
		if guardErr != nil {
			return nil, locationFailure(ctx, guardErr)
		}
	} else {
		enqueue()
	}
	switch {
	case errors.Is(err, errNotebookBusy):
		return nil, refuse("", func(w http.ResponseWriter) { writeError(w, http.StatusConflict, "notebook_busy", notebookBusyMessage) })
	case err != nil:
		return nil, errNoNotebookWorker
	}
	timer := time.NewTimer(notebookWaitTimeout)
	defer timer.Stop()
	select {
	case <-op.done:
	case <-timer.C:
		p.h.notebooks.abandon(op)
		return nil, errNotebookTimeout
	case <-ctx.Done():
		p.h.notebooks.abandon(op)
		return nil, ctx.Err()
	}
	if !op.result.ok {
		code := op.result.code
		if (kind == "move_list" || kind == "move_read") && code == "invalid" && op.result.message == notebookKindUnknownMessage {
			code = "worker_outdated"
		}
		if (kind == notebookAddSourceKind || kind == notebookAbortSourceKind) && code == "invalid" && op.result.message == notebookKindUnknownMessage {
			return nil, refuse(code, func(w http.ResponseWriter) {
				writeError(w, http.StatusBadRequest, "worker_outdated", sourceUploadOutdatedMessage)
			})
		}
		if (kind == notebookAddPictureKind || kind == notebookAbortPictureKind || kind == notebookReadPictureKind) && code == "invalid" && op.result.message == notebookKindUnknownMessage {
			return nil, refuse("worker_outdated", func(w http.ResponseWriter) {
				writeError(w, http.StatusBadRequest, "worker_outdated", pictureOutdatedMessage)
			})
		}
		if (kind == "search_pages" || kind == "page_links") && code == "invalid" && op.result.message == notebookKindUnknownMessage {
			return nil, refuse(code, func(w http.ResponseWriter) {
				writeError(w, http.StatusConflict, "worker_outdated", pagesOutdatedMessage)
			})
		}
		if code == "invalid" && op.result.message == earlierPageNameMessage {
			return nil, refuse(code, func(w http.ResponseWriter) {
				writeError(w, http.StatusConflict, "worker_outdated", pageNameOutdatedMessage)
			})
		}
		if (kind == notebookKeepSupportedKind || kind == notebookKeepReviewedKind) && code == "invalid" && op.result.message == notebookKindUnknownMessage {
			return nil, refuse(code, func(w http.ResponseWriter) {
				writeError(w, http.StatusConflict, "worker_outdated", workerOutdatedMessage)
			})
		}
		if kind == notebookCreateNamedKind && code == "invalid" && op.result.message == notebookKindUnknownMessage {
			return nil, refuse(code, func(w http.ResponseWriter) {
				writeError(w, http.StatusConflict, "worker_outdated", createOutdatedMessage)
			})
		}
		result := op.result
		return nil, &notebookCallError{code: code, data: result.data, respond: func(w http.ResponseWriter) { writeNotebookFailure(w, result) }}
	}
	data := op.result.data
	if len(data) == 0 {
		data = json.RawMessage("{}")
	}
	if slices.Contains(notebookChangingKinds, kind) {
		p.h.threadEvents.notesChanged(notebook)
	}
	return data, nil
}

// noteNotebookCreated adds a notebook the Worker just created to the folder list the API serves, and asks the Worker to look at
// its folder again. The first report that names it replaces this entry with the Worker's own. It returns the notebook's folder
// name.
func (h *Handler) noteNotebookCreated(data json.RawMessage) string {
	var created struct {
		Name  string `json:"name"`
		Title string `json:"title"`
	}
	if json.Unmarshal(data, &created) != nil || created.Name == "" {
		return ""
	}
	worker := ""
	if h.notebooks != nil {
		worker = h.notebooks.takeMaker(created.Name)
	}
	f := h.folders
	f.mu.Lock()
	defer f.mu.Unlock()
	entry := FolderProject{Name: created.Name, Versioned: true, State: string(projectsfolder.StateReady), Kind: projectsfolder.NotebookKind, Title: created.Title}
	f.made = append(f.made, madeFolder{project: entry, at: f.now(), worker: worker})
	f.askRefreshLocked()
	for i := range f.projects {
		if f.projects[i].Name == created.Name {
			f.projects[i] = entry
			return created.Name
		}
	}
	f.projects = append(f.projects, entry)
	return created.Name
}

// notebookRefusal is a refusal that names what clashed or changed: page names, and for a clash
// the base, mine and theirs commits a later combine step needs.
type notebookRefusal struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Pages   []string `json:"pages"`
	Base    string   `json:"base,omitempty"`
	Mine    string   `json:"mine,omitempty"`
	Theirs  string   `json:"theirs,omitempty"`
}

// writeNotebookRefusal answers a refusal that carries the Worker's details as its error body.
func writeNotebookRefusal(w http.ResponseWriter, status int, code, message string, data json.RawMessage) {
	refusal := notebookRefusal{Code: code, Message: message, Pages: []string{}}
	var details notebookRefusal
	if len(data) > 0 && json.Unmarshal(data, &details) == nil {
		refusal.Pages = append(refusal.Pages, details.Pages...)
		refusal.Base, refusal.Mine, refusal.Theirs = details.Base, details.Mine, details.Theirs
	}
	writeJSON(w, status, map[string]notebookRefusal{"error": refusal})
}

// writeNotebookFailure maps the Worker's failure code to an HTTP status. The message is
// the Worker's plain-words text, or a generic one when it sent none.
func writeNotebookFailure(w http.ResponseWriter, result notebookOpResult) {
	message := result.message
	if message == "" {
		message = notebookFailedMessage
	}
	switch result.code {
	case "invalid":
		writeError(w, http.StatusBadRequest, "invalid_request", message)
	case "not_found":
		writeError(w, http.StatusNotFound, "not_found", message)
	case "timeout":
		writeError(w, http.StatusGatewayTimeout, "notebook_timeout", message)
	case "page_changed":
		writeError(w, http.StatusConflict, "page_changed", message)
	case "page_exists":
		writeError(w, http.StatusConflict, "page_exists", message)
	case "notebook_full":
		writeError(w, http.StatusConflict, "notebook_full", message)
	case "page_too_large":
		writeError(w, http.StatusRequestEntityTooLarge, "page_too_large", message)
	case "notebook_too_large":
		writeError(w, http.StatusRequestEntityTooLarge, "notebook_too_large", message)
	case "not_notebook", "unsupported":
		writeError(w, http.StatusUnprocessableEntity, "unsupported", message)
	case "result_kept":
		writeError(w, http.StatusConflict, "result_kept", message)
	case "result_restored":
		writeError(w, http.StatusConflict, "result_restored", message)
	case "result_released":
		writeError(w, http.StatusConflict, "result_released", message)
	case "result_handled":
		writeError(w, http.StatusConflict, "result_handled", message)
	case "source_exists":
		writeError(w, http.StatusConflict, "source_exists", message)
	case "source_too_large":
		writeError(w, http.StatusRequestEntityTooLarge, "source_too_large", message)
	case "picture_too_large":
		writeError(w, http.StatusRequestEntityTooLarge, "picture_too_large", message)
	case "upload_lost":
		writeError(w, http.StatusConflict, "upload_lost", message)
	case "uploads_busy":
		writeError(w, http.StatusConflict, "notebook_busy", message)
	case "keep_both_too_long":
		writeError(w, http.StatusConflict, "keep_both_too_long", message)
	case "result_settled_elsewhere":
		writeError(w, http.StatusConflict, "result_settled_elsewhere", message)
	case "result_superseded":
		writeError(w, http.StatusConflict, "result_superseded", message)
	case "result_not_kept":
		writeError(w, http.StatusConflict, "result_not_kept", message)
	case "result_paths_changed":
		writeError(w, http.StatusConflict, "result_paths_changed", message)
	case "result_unsupported":
		writeError(w, http.StatusUnprocessableEntity, "result_unsupported", message)
	case "no_clash":
		writeError(w, http.StatusConflict, "notebook_no_clash", message)
	case "changes_clash":
		writeNotebookRefusal(w, http.StatusConflict, "notebook_changes_clash", message, result.data)
	case "pages_changed":
		writeNotebookRefusal(w, http.StatusConflict, "notebook_pages_changed", message, result.data)
	default:
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
	}
}
