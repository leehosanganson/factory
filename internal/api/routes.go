package restapi

import (
	"net/http"
	"slices"
	"strings"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// routeAccess says what a route gives access to. A route must name it: findRoute skips a route
// without one, so a new route that forgets it is refused everywhere.
type routeAccess uint8

const (
	accessUndeclared routeAccess = iota
	accessPublic                 // no sign-in
	accessWorker                 // the Worker's own calls
	accessOwn                    // the caller's own data, or what every signed-in person may see
	accessProject                // what a project holds, such as its Goals, or a list of it over projects
	accessTicket
	accessJob
	accessNotebook
	accessAdmin // server settings and state, only for the operator
)

// routeCallers is a set of the kinds of caller that may use a route.
type routeCallers uint8

const (
	dashboardAdmin routeCallers = 1 << iota
	dashboardSubmitter
	operatorToken
	submitterToken
	workerToken
	anyone

	dashboard = dashboardAdmin | dashboardSubmitter
	tokens    = operatorToken | submitterToken
	signedIn  = dashboard | tokens
)

// routeCall is one request to a route. params holds the path's segments by their names in the pattern.
type routeCall struct {
	w      http.ResponseWriter
	r      *http.Request
	caller restserver.Principal
	params map[string]string
}

func (c routeCall) submitter() bool { return c.caller.Role == "submitter" }

type route struct {
	path    string // see matchPath
	methods string // as in the Allow header
	callers routeCallers
	access  routeAccess
	handle  func(h *Handler, c routeCall)
	// checksMethod is set when handle answers a wrong method itself, because another refusal comes first.
	checksMethod bool
	// typing is set for what a browser sends many times a second while someone types on a live page. Such requests
	// share a recent read of the project access instead of each reading it.
	typing bool
	// agents are the methods a person's connected agent may use here, written as methods is. None by default; see WithAgent.
	agents string
	// apiOnly is set when the dashboard's proxy does not pass the route on.
	apiOnly bool
}

func (route route) takes(method string) bool {
	return slices.Contains(strings.Split(route.methods, ", "), method)
}

// routes is the one list of API routes. The API serves it and the dashboard's proxy allows it, through
// DashboardRouteAllowed, so a new route is added here only. The first path that matches is used.
// The notebook routes come from notebookRoutes.
var routes = append([]route{
	{path: "/healthz", methods: "GET", callers: anyone, access: accessPublic, checksMethod: true, handle: (*Handler).serveHealth},
	{path: "/readyz", methods: "GET", callers: anyone, access: accessPublic, checksMethod: true, handle: (*Handler).serveReady},
	{path: githubIssueWebhookPath, methods: "POST", callers: anyone, access: accessPublic, checksMethod: true, handle: func(h *Handler, c routeCall) {
		if !h.refuseNotReady(c.w, c.r) {
			h.receiveGitHubIssueWebhook(c.w, c.r)
		}
	}},

	{path: "/v1/notifications", methods: "GET", agents: "GET", callers: signedIn, access: accessOwn, handle: func(h *Handler, c routeCall) { h.listNotifications(c.w, c.r, c.caller) }},
	{path: "/v1/people", methods: "GET", agents: "GET", callers: signedIn, access: accessOwn, handle: func(h *Handler, c routeCall) { h.listPeople(c.w, c.r) }},
	{path: "/v1/agents/{agent}", methods: "GET", callers: signedIn, access: accessOwn, handle: func(h *Handler, c routeCall) { h.getAgent(c.w, c.params["agent"]) }},
	{path: "/v1/users/{kind}/{id}/work", methods: "GET", callers: signedIn, access: accessProject, handle: (*Handler).getUserWork},
	// Push subscriptions belong to the dashboard; API tokens have no browser.
	{path: "/v1/browser-push", methods: "GET, POST", callers: dashboard, access: accessOwn, handle: func(h *Handler, c routeCall) { h.serveBrowserPush(c.w, c.r, c.caller.ID) }},

	{path: "/v1/usage", methods: "GET", callers: signedIn, access: accessProject, handle: (*Handler).getUsage},
	{path: "/v1/digest", methods: "GET", agents: "GET", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.getDigest(c.w, c.r, c.caller) }},
	{path: "/v1/templates", methods: "GET, POST", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.serveTemplates(c.w, c.r, c.caller) }},
	{path: "/v1/templates/{id}", methods: "GET, PUT, DELETE", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.serveTemplates(c.w, c.r, c.caller) }},
	// A project groups folders. API tokens work with folders only, by alias.
	{path: "/v1/project-groups", methods: "GET, POST", agents: "GET, POST", callers: dashboard, access: accessProject, handle: func(h *Handler, c routeCall) { h.serveProjectGroups(c.w, c.r, c.caller) }},
	{path: "/v1/project-groups/{id}/canvas", methods: "GET, PUT, DELETE", callers: dashboard, access: accessProject, handle: func(h *Handler, c routeCall) {
		h.serveCanvas(c.w, c.r, canvasAddress{Project: c.params["id"]}, c.caller)
	}},
	{path: "/v1/project-folders/{alias}/canvas", methods: "GET, PUT, DELETE", callers: dashboard, access: accessProject, handle: func(h *Handler, c routeCall) {
		h.serveCanvas(c.w, c.r, canvasAddress{Folder: c.params["alias"]}, c.caller)
	}},
	{path: "/v1/project-groups/{id}", methods: "PUT, DELETE", agents: "PUT", callers: dashboard, access: accessProject, handle: func(h *Handler, c routeCall) { h.serveProjectGroup(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/project-folders/{alias}", methods: "PUT", agents: "PUT", callers: dashboard, access: accessProject, handle: func(h *Handler, c routeCall) { h.setFolderProject(c.w, c.r, c.params["alias"], c.caller) }},
	{path: "/v1/assets", methods: "GET", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.serveAssets(c.w, c.r, c.caller) }},
	{path: "/v1/assets/{id}/content/{version}", methods: "GET", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) {
		h.returnedContent(c.w, c.r, c.caller, c.params["id"], c.params["version"])
	}},
	{path: "/v1/assets/{id}", methods: "GET", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.getAsset(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/goals", methods: "GET, POST", agents: "GET, POST", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.serveGoals(c.w, c.r, c.caller) }},
	{path: "/v1/goals/{id}", methods: "GET, PUT, DELETE", agents: "GET, PUT", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.serveGoals(c.w, c.r, c.caller) }},
	{path: "/v1/goals/{id}/plan", methods: "POST", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.planAction(c.w, c.r, c.caller, c.params["id"], "plan") }},
	{path: "/v1/goals/{id}/plan/send-back", methods: "POST", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.planAction(c.w, c.r, c.caller, c.params["id"], "plan/send-back") }},
	{path: "/v1/goals/{id}/proposals/accept", methods: "POST", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.planAction(c.w, c.r, c.caller, c.params["id"], "proposals/accept") }},
	{path: "/v1/goals/{id}/proposals/dismiss", methods: "POST", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.planAction(c.w, c.r, c.caller, c.params["id"], "proposals/dismiss") }},
	{path: "/v1/goals/{id}/proposals/restore", methods: "POST", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.planAction(c.w, c.r, c.caller, c.params["id"], "proposals/restore") }},
	// A longer Goal path answers 405, not 404, to an operator token.
	{path: "/v1/goals/{path...}", methods: "GET, PUT, DELETE", callers: operatorToken, access: accessProject, checksMethod: true, handle: func(_ *Handler, c routeCall) {
		methodNotAllowed(c.w, "GET, PUT, DELETE")
	}},
	{path: "/v1/calendar", methods: "GET", agents: "GET", callers: signedIn, access: accessProject, handle: func(h *Handler, c routeCall) { h.getCalendar(c.w, c.r, c.caller) }},
	{path: "/v1/events", methods: "POST", agents: "POST", callers: signedIn, access: accessProject, handle: (*Handler).createEvent},
	{path: "/v1/events/{id}", methods: "GET, PUT, DELETE", agents: "GET, PUT, DELETE", callers: signedIn, access: accessProject, handle: (*Handler).serveEvent},
	{path: "/v1/events/{id}/occurrences/{date}", methods: "PUT, DELETE", agents: "PUT, DELETE", callers: signedIn, access: accessProject, handle: (*Handler).serveOccurrence},
	{path: "/v1/schedules", methods: "GET, POST", agents: "GET, POST", callers: dashboardAdmin | tokens, access: accessProject, checksMethod: true, handle: func(h *Handler, c routeCall) {
		// The dashboard reads each task apart from the list. A connected agent gets all of it at once.
		if _, byAgent := actingAgent(c.r); isDashboardOperator(c.r) && !byAgent {
			h.handleDashboardScheduleList(c.w, c.r)
			return
		}
		h.handleSchedules(c.w, c.r, c.caller)
	}},
	{path: "/v1/schedules/{id}", methods: "GET, PATCH, DELETE", agents: "GET, PATCH, DELETE", callers: dashboardAdmin | tokens, access: accessProject, checksMethod: true, handle: func(h *Handler, c routeCall) {
		h.handleSchedule(c.w, c.r, c.params["id"], c.caller)
	}},
	{path: "/v1/schedules/{id}/runs", methods: "GET", agents: "GET", callers: dashboardAdmin | tokens, access: accessProject, handle: func(h *Handler, c routeCall) {
		if isDashboardOperator(c.r) {
			h.handleDashboardScheduleRuns(c.w, c.r, c.params["id"], c.caller)
			return
		}
		h.handleScheduleRuns(c.w, c.r, c.params["id"], c.caller)
	}},
	{path: "/v1/schedules/{id}/run", methods: "POST", agents: "POST", callers: dashboardAdmin | tokens, access: accessProject, handle: func(h *Handler, c routeCall) {
		h.handleScheduleRun(c.w, c.r, c.params["id"], c.caller)
	}},
	{path: "/v1/schedules/{id}/history", methods: "GET", callers: tokens, access: accessProject, handle: func(h *Handler, c routeCall) {
		h.handleScheduleHistory(c.w, c.r, c.params["id"], c.caller)
	}},

	{path: "/v1/threads", methods: "GET, POST", agents: "GET, POST", callers: signedIn, access: accessTicket, handle: func(h *Handler, c routeCall) {
		switch {
		case c.r.Method == http.MethodPost:
			h.createThread(c.w, c.r, c.caller)
		case c.submitter():
			h.listThreadsForPrincipal(c.w, c.r, c.caller)
		default:
			h.listThreads(c.w, c.r, c.caller)
		}
	}},
	{path: threadEventsPath, methods: "GET", callers: signedIn, access: accessTicket, handle: func(h *Handler, c routeCall) { h.streamThreadEvents(c.w, c.r, c.caller) }},
	{path: "/v1/threads/{id}/proof/{key}", methods: "GET", agents: "GET", callers: signedIn, access: accessTicket, handle: (*Handler).serveProof},
	{path: "/v1/threads/{id}", methods: "GET", agents: "GET", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).getThread)},
	{path: threadEntriesPath, methods: "GET", agents: "GET", callers: signedIn, access: accessTicket, handle: func(h *Handler, c routeCall) { h.discussion(c.w, c.r, c.params["id"], "entries", c.caller, "") }},
	// Only a browser has a ticket open; a token does not.
	{path: threadPresencePath, methods: "POST", callers: dashboard, access: accessTicket, handle: func(h *Handler, c routeCall) { h.setThreadPresence(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/threads/{id}/comments", methods: "POST", agents: "POST", callers: signedIn, access: accessTicket, handle: func(h *Handler, c routeCall) { h.discussion(c.w, c.r, c.params["id"], "comments", c.caller, "") }},
	{path: "/v1/threads/{id}/jobs", methods: "POST", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).addThreadJob)},
	{path: "/v1/threads/{id}/complete", methods: "POST", agents: "POST", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).completeThread)},
	{path: "/v1/threads/{id}/fresh", methods: "POST", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).startFresh)},
	{path: "/v1/threads/{id}/merge", methods: "POST", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).mergeThread)},
	{path: "/v1/threads/{id}/goal", methods: "PUT", agents: "PUT", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).setThreadGoal)},
	{path: "/v1/threads/{id}/working", methods: "PUT", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).setThreadWorking)},
	{path: "/v1/threads/{id}/owner", methods: "PUT", agents: "PUT", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).assignThreadOwner)},
	{path: "/v1/threads/{id}/blockers", methods: "GET", agents: "GET", callers: signedIn, access: accessTicket, handle: (*Handler).threadBlockers},
	{path: "/v1/threads/{id}/blockers/{blocker_id}", methods: "PUT, DELETE", agents: "PUT, DELETE", callers: signedIn, access: accessTicket, handle: (*Handler).threadBlockers},
	{path: "/v1/threads/{id}/agent", methods: "PUT", agents: "PUT", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).assignThreadAgent)},
	{path: "/v1/threads/{id}/due-date", methods: "PUT", agents: "PUT", callers: signedIn, access: accessTicket, handle: ticketRoute((*Handler).setThreadDueDate)},
	{path: "/v1/threads/{id}/priority", methods: "PUT", agents: "PUT", callers: signedIn, access: accessTicket, handle: threadBoardRoute((*Handler).setThreadPriority)},
	{path: "/v1/threads/{id}/labels", methods: "PUT", agents: "PUT", callers: signedIn, access: accessTicket, handle: threadBoardRoute((*Handler).setThreadLabels)},
	{path: "/v1/threads/{id}/position", methods: "PUT", agents: "PUT", callers: signedIn, access: accessTicket, handle: threadBoardRoute((*Handler).moveThread)},
	{path: "/v1/threads/{id}/criteria", methods: "POST", agents: "POST", callers: signedIn, access: accessTicket, handle: (*Handler).changeCriterion},
	{path: "/v1/threads/{id}/criteria/{cid}", methods: "PUT, DELETE", agents: "PUT, DELETE", callers: signedIn, access: accessTicket, handle: (*Handler).changeCriterion},
	{path: "/v1/threads/{id}/criteria/{cid}/position", methods: "PUT", agents: "PUT", callers: signedIn, access: accessTicket, handle: (*Handler).changeCriterion},
	{path: "/v1/threads/{id}/tasks", methods: "GET, POST", agents: "GET, POST", callers: signedIn, access: accessTicket, handle: func(h *Handler, c routeCall) {
		if c.r.Method == http.MethodGet {
			h.readTicketTasks(c)
			return
		}
		h.changeTicketTask(c)
	}},
	{path: "/v1/threads/{id}/tasks/start", methods: "POST", agents: "POST", callers: signedIn, access: accessTicket, handle: (*Handler).changeTicketTask},
	{path: "/v1/threads/{id}/tasks/stop", methods: "POST", agents: "POST", callers: signedIn, access: accessTicket, handle: (*Handler).changeTicketTask},
	{path: "/v1/threads/{id}/tasks/{task}/retry", methods: "POST", agents: "POST", callers: signedIn, access: accessTicket, handle: (*Handler).changeTicketTask},
	{path: "/v1/threads/{id}/tasks/{task}", methods: "PATCH, DELETE", callers: signedIn, access: accessTicket, handle: (*Handler).changeTicketTask},
	{path: "/v1/threads/{id}/tasks/{task}/complete", methods: "POST", callers: signedIn, access: accessTicket, handle: (*Handler).changeTicketTask},
	{path: "/v1/threads/{id}/tasks/{task}/skip", methods: "POST", callers: signedIn, access: accessTicket, handle: (*Handler).changeTicketTask},
	{path: "/v1/threads/{id}/tasks/{task}/reopen", methods: "POST", callers: signedIn, access: accessTicket, handle: (*Handler).changeTicketTask},
	{path: "/v1/threads/{id}/assets/{asset_id}", methods: "PUT, DELETE", agents: "PUT, DELETE", callers: signedIn, access: accessTicket, handle: func(h *Handler, c routeCall) {
		if c.r.Method == http.MethodDelete {
			h.removeThreadAsset(c.w, c.r, c.params["id"], c.params["asset_id"], c.caller)
			return
		}
		h.addThreadAsset(c.w, c.r, c.params["id"], c.params["asset_id"], c.caller)
	}},

	{path: "/v1/jobs", methods: "GET, POST", callers: dashboardAdmin | tokens, access: accessJob, handle: func(h *Handler, c routeCall) {
		switch {
		case c.r.Method == http.MethodPost:
			h.createJob(c.w, c.r, c.caller)
		case c.submitter():
			h.listJobsForPrincipal(c.w, c.r, c.caller)
		default:
			if isDashboardOperator(c.r) && c.r.URL.Query().Has("interrupted") {
				h.listInterrupted(c.w, c.r, h.viewer(c.r, c.caller))
				return
			}
			h.listJobs(c.w, c.r, c.caller.ID)
		}
	}},
	{path: "/v1/jobs/{id}", methods: "GET", agents: "GET", callers: signedIn, access: accessJob, handle: func(h *Handler, c routeCall) {
		if c.submitter() {
			h.getJobForPrincipal(c.w, c.r, c.params["id"], c.caller)
			return
		}
		h.getJob(c.w, c.r, c.params["id"], c.caller)
	}},
	// Only the person who asked for the change can download it or preview its files.
	{path: "/v1/jobs/{id}/download", methods: "GET", callers: signedIn, access: accessJob, handle: func(h *Handler, c routeCall) { h.serveJobDownload(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/jobs/{id}/files", methods: "GET", callers: signedIn, access: accessJob, handle: func(h *Handler, c routeCall) { h.serveJobFile(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/jobs/{id}/publish", methods: "POST", callers: signedIn, access: accessJob, handle: deliveryRoute(false)},
	{path: "/v1/jobs/{id}/publication-check", methods: "POST", callers: signedIn, access: accessJob, handle: deliveryRoute(true)},
	{path: "/v1/jobs/{id}/cancel", methods: "POST", agents: "POST", callers: signedIn, access: accessJob, handle: func(h *Handler, c routeCall) { h.cancelJob(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/jobs/{id}/history", methods: "GET", callers: dashboardAdmin | tokens, access: accessJob, handle: func(h *Handler, c routeCall) { h.getHistory(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/jobs/{id}/events", methods: "GET", callers: dashboardAdmin | tokens, access: accessJob, handle: func(h *Handler, c routeCall) { h.streamEvents(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/jobs/{id}/issue-provenance", methods: "GET", callers: tokens, access: accessJob, handle: func(h *Handler, c routeCall) { h.getIssueProvenance(c.w, c.r, c.params["id"], c.caller) }},
	{path: "/v1/jobs/{id}/provider-recovery", methods: "GET", callers: operatorToken, access: accessJob, handle: func(h *Handler, c routeCall) { h.getProviderRecovery(c.w, c.params["id"]) }},
	{path: "/v1/jobs/{id}/reconcile", methods: "POST", callers: operatorToken, access: accessJob, handle: func(h *Handler, c routeCall) { h.reconcileProvider(c.w, c.r, c.params["id"]) }},
	{path: "/v1/jobs/{id}/disposition/{status?}", methods: "POST", callers: dashboardAdmin | operatorToken, access: accessJob, handle: func(h *Handler, c routeCall) {
		h.resolveInterrupted(c.w, c.r, c.params["id"], c.params["status"])
	}},

	{path: "/v1/operations", methods: "GET", callers: dashboardAdmin | operatorToken, access: accessAdmin, handle: func(h *Handler, c routeCall) { h.getOperations(c.w, c.r) }},
	{path: "/v1/worker-sessions", methods: "GET", callers: dashboardAdmin | operatorToken, access: accessAdmin, handle: func(h *Handler, c routeCall) { h.listWorkerSessions(c.w, c.r) }},
	{path: "/v1/harness", methods: "GET, POST", callers: dashboardAdmin | operatorToken, access: accessAdmin, checksMethod: true, handle: func(h *Handler, c routeCall) { h.serveHarnessSettings(c.w, c.r) }},
	{path: "/v1/compute", methods: "GET", callers: dashboardAdmin | operatorToken, access: accessAdmin, handle: func(h *Handler, c routeCall) { h.listCompute(c.w, c.r) }},
	{path: "/v1/compute/{id}", methods: "PATCH, DELETE", callers: dashboardAdmin | operatorToken, access: accessAdmin, handle: func(h *Handler, c routeCall) { h.serveCompute(c.w, c.r, c.params["id"]) }},
	{path: "/v1/worker-codes", methods: "POST", callers: dashboardAdmin | operatorToken, access: accessAdmin, handle: createWorkerCode},
	{path: "/v1/worker-codes/{id}", methods: "GET", callers: dashboardAdmin | operatorToken, access: accessAdmin, handle: getWorkerCode},
	{path: "/v1/joined-computers", methods: "GET", callers: dashboardAdmin | operatorToken, access: accessAdmin, handle: listJoinedComputers},
	{path: "/v1/joined-computers/{id}", methods: "DELETE", callers: dashboardAdmin | operatorToken, access: accessAdmin, handle: removeJoinedComputer},
	{path: "/v1/phone-alerts", methods: "GET, POST", callers: dashboardAdmin | operatorToken, access: accessAdmin, checksMethod: true, handle: func(h *Handler, c routeCall) { h.servePhoneAlerts(c.w, c.r, c.caller.ID) }},
	{path: "/v1/projects/{alias}/github-issues", methods: "GET, POST", callers: dashboard, access: accessProject, handle: (*Handler).githubIssues},
	{path: "/v1/projects/access", methods: "GET", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).listProjectPeople)},
	{path: "/v1/projects/{alias}/access", methods: "PUT", callers: dashboardAdmin, access: accessAdmin, handle: func(h *Handler, c routeCall) { h.setProjectPeople(c.w, c.r, c.params["alias"], c.caller.ID) }},
	{path: "/v1/projects/{alias}/checks", methods: "GET, PUT", callers: dashboardAdmin, access: accessAdmin, handle: func(h *Handler, c routeCall) { h.serveProjectChecks(c.w, c.r, c.params["alias"]) }},
	{path: "/v1/github", methods: "GET, DELETE", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).serveGitHub)},
	{path: "/v1/github/token", methods: "POST", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).serveGitHub)},
	{path: "/v1/github/projects", methods: "POST", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).serveGitHub)},
	{path: "/v1/github/projects/{alias...}", methods: "DELETE", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).serveGitHub)},
	{path: "/v1/git/projects", methods: "GET, POST", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).serveGitLinks)},
	{path: "/v1/git/projects/{alias...}", methods: "DELETE", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).serveGitLinks)},
	{path: "/v1/intake", methods: "GET", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).serveIntake)},
	{path: "/v1/intake/{alias?}", methods: "PUT", callers: dashboardAdmin, access: accessAdmin, handle: adminRoute((*Handler).serveIntake)},
	// serveIntake refuses a longer path, and the proxy does so first.
	{path: "/v1/intake/{alias...}", methods: "PUT", callers: dashboardAdmin, access: accessAdmin, apiOnly: true, handle: adminRoute((*Handler).serveIntake)},
	{path: "/v1/folder/notebooks/{name}/move", methods: "GET, POST", callers: dashboardAdmin | operatorToken, access: accessNotebook, handle: func(h *Handler, c routeCall) { h.notebookTransfer(c.w, c.r, c.params["name"], false) }},
	{path: "/v1/folder/notebooks/{name}/move/undo", methods: "POST", callers: dashboardAdmin | operatorToken, access: accessNotebook, handle: func(h *Handler, c routeCall) { h.notebookTransfer(c.w, c.r, c.params["name"], true) }},
	{path: "/v1/folder/notebooks/{name}/move-check", methods: "GET", callers: dashboardAdmin | operatorToken, access: accessNotebook, handle: func(h *Handler, c routeCall) { h.checkNotebookMove(c.w, c.r, c.params["name"]) }},
	{path: "/v1/folder/projects", methods: "GET", callers: dashboardAdmin, access: accessAdmin, handle: folderRoute},
	{path: "/v1/folder/projects/{action...}", methods: "POST", callers: dashboardAdmin, access: accessAdmin, handle: folderRoute},
	{path: "/v1/folder/actions/{id...}", methods: "GET", callers: dashboardAdmin, access: accessAdmin, handle: folderRoute},

	// A code from an admin is its credential.
	{path: workerJoinPath, methods: "POST", callers: anyone, access: accessPublic, apiOnly: true, handle: joinWorker},
	{path: "/v1/worker/probe", methods: "POST", callers: workerToken, access: accessWorker, handle: func(_ *Handler, c routeCall) { c.w.WriteHeader(http.StatusNoContent) }},
	{path: workerCleanupPath, methods: "POST", callers: workerToken, access: accessWorker, handle: remoteCleanup},
	{path: "/v1/worker/delivery", methods: "POST", callers: workerToken, access: accessWorker, handle: remoteDelivery},
	{path: "/v1/worker/claims", methods: "POST", callers: workerToken, access: accessWorker, handle: func(h *Handler, c routeCall) { h.remoteClaim(c.w, c.r, h.config.RemoteWorkerAPI.Store) }},
	{path: "/v1/worker/harness", methods: "POST", callers: workerToken, access: accessWorker, handle: func(h *Handler, c routeCall) { h.harnessControl(c.w, c.r) }},
	{path: folderSyncPath, methods: "POST", callers: workerToken, access: accessWorker, handle: func(h *Handler, c routeCall) { h.remoteFolderSync(c.w, c.r) }},
	{path: notebookSyncPath, methods: "POST", callers: workerToken, access: accessWorker, handle: func(h *Handler, c routeCall) { h.remoteNotebookSync(c.w, c.r) }},
	{path: "/v1/worker/attempts/{attempt}/checkout", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteCheckout)},
	{path: "/v1/worker/attempts/{attempt}/heartbeat", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteHeartbeat)},
	{path: "/v1/worker/attempts/{attempt}/provider-intent", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteProviderIntent)},
	{path: "/v1/worker/attempts/{attempt}/notes", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteNotes)},
	{path: "/v1/worker/attempts/{attempt}/note-file", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteNoteFile)},
	{path: "/v1/worker/attempts/{attempt}/note-result", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteNoteResult)},
	{path: "/v1/worker/attempts/{attempt}/proof", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteProof)},
	{path: "/v1/worker/attempts/{attempt}/download", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteDownload)},
	{path: "/v1/worker/attempts/{attempt}/file", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteFile)},
	{path: "/v1/worker/attempts/{attempt}/finish", methods: "POST", callers: workerToken, access: accessWorker, handle: attemptRoute((*Handler).remoteFinish)},
	{path: "/v1/worker/attempts/{attempt}/live-notes/{call?}", methods: "POST", callers: workerToken, access: accessWorker, handle: func(h *Handler, c routeCall) {
		h.remoteLiveNotes(c.w, c.r, h.config.RemoteWorkerAPI.Store, c.params["attempt"], c.params["call"])
	}},
}, notebookTableRoutes()...)

func notebookTableRoutes() []route {
	var table []route
	for _, spec := range notebookRoutes {
		table = append(table, route{path: spec.path(), agents: agentNotebookRoutes[spec.pattern], methods: strings.Join(spec.methods, ", "), callers: dashboard, access: accessNotebook, typing: slices.Contains(notebookTypingRoutes, spec.pattern), handle: folderRoute})
	}
	return table
}

func ticketRoute(serve func(*Handler, http.ResponseWriter, *http.Request, string, restserver.Principal)) func(*Handler, routeCall) {
	return func(h *Handler, c routeCall) { serve(h, c.w, c.r, c.params["id"], c.caller) }
}

func threadBoardRoute(set threadBoardSetting) func(*Handler, routeCall) {
	return func(h *Handler, c routeCall) { h.setThreadBoardField(c.w, c.r, c.params["id"], c.caller, set) }
}

func adminRoute(serve func(*Handler, http.ResponseWriter, *http.Request)) func(*Handler, routeCall) {
	return func(h *Handler, c routeCall) { serve(h, c.w, c.r) }
}

func folderRoute(h *Handler, c routeCall) { h.serveFolder(c.w, c.r, c.caller) }

func attemptRoute(serve func(*Handler, http.ResponseWriter, *http.Request, RemoteWorkerStore, string)) func(*Handler, routeCall) {
	return func(h *Handler, c routeCall) {
		serve(h, c.w, c.r, h.config.RemoteWorkerAPI.Store, c.params["attempt"])
	}
}

// matchPath returns path's parameters when it fits pattern. {name} matches one non-empty segment,
// {name?} one that may be empty, and {name...} all the rest, empty or not. Four names match less: {docx}
// a segment ending in .docx, {action} one of notebookResultActions, {decision} keep or drop, and
// {attempt} a Job ID.
func matchPath(pattern, path string) (map[string]string, bool) {
	var params map[string]string
	for {
		segment, patternRest, patternMore := strings.Cut(pattern, "/")
		name, isParam := strings.CutPrefix(segment, "{")
		name = strings.TrimSuffix(name, "}")
		if isParam && params == nil {
			params = map[string]string{}
		}
		if rest, ok := strings.CutSuffix(name, "..."); ok && isParam {
			params[rest] = path
			return params, true
		}
		part, pathRest, pathMore := strings.Cut(path, "/")
		if patternMore != pathMore || !isParam && part != segment {
			return nil, false
		}
		if isParam {
			name, mayBeEmpty := strings.CutSuffix(name, "?")
			switch {
			case part == "" && !mayBeEmpty,
				name == "docx" && (!strings.HasSuffix(part, ".docx") || part == ".docx"),
				name == "action" && !slices.Contains(notebookResultActions, part),
				name == "decision" && part != "keep" && part != "drop",
				name == "attempt" && !remoteJobIDPattern.MatchString(part):
				return nil, false
			}
			params[name] = part
		}
		if !patternMore {
			return params, true
		}
		pattern, path = patternRest, pathRest
	}
}

// findRoute returns the route path belongs to and its parameters. It never returns a route that does
// not declare its access.
func findRoute(path string) (route, map[string]string, bool) {
	for _, route := range routes {
		if route.access == accessUndeclared {
			continue
		}
		if params, ok := matchPath(route.path, path); ok {
			return route, params, true
		}
	}
	return route{}, nil, false
}

// needsSignIn reports whether path is at or under the fixed start of a route for people. Any other path
// is unknown to every caller, so it is refused before sign-in.
func needsSignIn(path string) bool {
	return slices.ContainsFunc(routes, func(route route) bool {
		if route.access == accessUndeclared || route.callers&signedIn == 0 {
			return false
		}
		start, _, hasParam := strings.Cut(route.path, "{")
		return path == start || hasParam && strings.HasPrefix(path, start)
	})
}

func routeAllowed(caller routeCallers, path, method string) bool {
	route, _, ok := findRoute(path)
	return ok && route.callers&caller != 0 && route.takes(method)
}

// DashboardRouteAllowed reports whether the dashboard's proxy may pass method on path, an API path, to
// the API for a person of this role.
func DashboardRouteAllowed(role, path, method string) bool {
	if route, _, ok := findRoute(path); !ok || route.apiOnly {
		return false
	}
	return role == "operator" && routeAllowed(dashboardAdmin, path, method) || role == "submitter" && routeAllowed(dashboardSubmitter, path, method)
}

// callerKind returns the kind of a signed-in caller.
func callerKind(r *http.Request, caller restserver.Principal) routeCallers {
	switch {
	case isDashboardOperator(r):
		return dashboardAdmin
	case isDashboardSubmitter(r):
		return dashboardSubmitter
	case caller.Role == "operator":
		return operatorToken
	case caller.Role == "submitter":
		return submitterToken
	}
	return 0
}
