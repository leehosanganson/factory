package restapi

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	// notebookSyncPath is the Worker's legacy notebook endpoint. Kept so Workers of this revision keep getting an empty queue.
	notebookSyncPath           = "/v1/worker/notebook/sync"
	maxNotebookSyncBytes       = 2 << 20
	maxNotebookResults         = 64
	maxNotebookDataBytes       = 1 << 20
	maxNotebookCodeBytes       = 32
	maxNotebookRequestBytes    = 1 << 20
	notebookTitleReportMax     = 120
	notebookDefaultTemplate    = "blank"
	notebookUnavailable        = "Notes need PostgreSQL."
	notebookStorageUnavailable = "Factory cannot reach its notebooks right now. Try again."
	notebookFailedMessage      = "Factory couldn't finish this. Try again."
)

var (
	// notebookWaitTimeout is how long a browser request waits for a database notebook call. It is a
	// variable so tests can shorten it.
	notebookWaitTimeout = 10 * time.Second
	sha256HexPattern    = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// notebookSyncRequest is what the Worker sends on each legacy notebook sync.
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

// remoteNotebookSync answers a Worker's legacy notebook sync with an empty queue.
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
	writeJSON(w, http.StatusOK, notebookSyncResponse{Hot: false, Ops: []notebookOpDeliver{}})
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
	// review, or "decide".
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
	// sources is set for the list of files in the notebook's sources.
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
var notebookResultActions = []string{"decide"}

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
	if h.notes == nil {
		writeError(w, http.StatusServiceUnavailable, "notebook_unavailable", notebookUnavailable)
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
		h.downloadPageDocx(w, r, route.name, route.file, person)
		return
	}
	if (route.pictures || route.sources) && r.Method == http.MethodPost {
		h.addNotebookFile(w, r, route, person)
		return
	}
	if route.pictures {
		h.servePicture(w, r, person, route.name, route.picture)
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
		writeNotebookAnswer(w, withReviewField(data, "web_research", h.webResearchError(r.Context(), route.name) == ""))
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

// serveNotebookResult answers the review of an agent result in a database notebook and its decide action.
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
	inDB, err := h.isDatabaseNotebook(r.Context(), route.name)
	if err != nil {
		writePageAnswer(w, nil, err)
		return
	}
	if !inDB {
		writeNotFound(w)
		return
	}
	if route.resultAction == "decide" {
		h.decideDatabaseResult(w, r, job, person)
		return
	}
	h.reviewDatabaseResult(w, r, route, job, person)
}

// refusedAs reports whether a notebook call was refused with this code.
func refusedAs(err error, code string) bool {
	var refusal *notebookCallError
	return errors.As(err, &refusal) && refusal.code == code
}

// notebookExport is the answer to an export call: each listed page's file name and text.
type notebookExport struct {
	Pages []struct {
		File    string `json:"file"`
		Content string `json:"content"`
	} `json:"pages"`
}

// downloadNotebook sends the notebook's pages and pictures as one zip, with one entry for each, named as the page list
// names them. Only what the page list shows is in the zip.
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

// listNotebooks answers from PostgreSQL.
func listNotebooks(w http.ResponseWriter, person viewer) {
	ready := person.Notebooks()
	if ready == nil {
		writeError(w, http.StatusServiceUnavailable, "notebook_unavailable", notebookStorageUnavailable)
		return
	}
	notebooks := []notebookSummary{}
	for _, notebook := range ready {
		notebooks = append(notebooks, notebookSummary{Name: notebook.Name, Title: notebook.Title})
	}
	writeJSON(w, http.StatusOK, map[string][]notebookSummary{"notebooks": notebooks})
}

// notebookChangingKinds are the database calls after which a note of the notebook is new or changed.
var notebookChangingKinds = []string{"save_page", "restore_page"}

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
	h.createDatabaseNotebook(w, r, maker, title, template, input.Project)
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

// withReviewField adds one field to a JSON object response. Data that is not a JSON object is returned unchanged.
func withReviewField(data json.RawMessage, key string, value any) json.RawMessage {
	var review map[string]json.RawMessage
	if json.Unmarshal(data, &review) != nil || review == nil {
		return data
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return data
	}
	review[key] = encoded
	out, err := json.Marshal(review)
	if err != nil {
		return data
	}
	return out
}

func writeNotebookAnswer(w http.ResponseWriter, data json.RawMessage) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(data, '\n'))
}

// writeNotebookFailure maps a notebook failure code to an HTTP status.
func writeNotebookFailure(w http.ResponseWriter, code, message string) {
	if message == "" {
		message = notebookFailedMessage
	}
	switch code {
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
	case "unsupported":
		writeError(w, http.StatusUnprocessableEntity, "unsupported", message)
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
	default:
		writeError(w, http.StatusInternalServerError, "notebook_failed", notebookFailedMessage)
	}
}
