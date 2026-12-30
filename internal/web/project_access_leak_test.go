package restweb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// The API's leak tests read its routes. These read what the dashboard adds: its own addresses, and the way
// it passes a call on. A server with a limited project must answer someone outside it, and someone signed
// out, like a server that has no such project.

const (
	webLeakMarker  = "xsecretx"
	webLeakProject = "xsecretx-project"
)

// webLeakWorld is a dashboard with an admin, a member alice, and dana, whom the limited project left out.
type webLeakWorld struct {
	t            *testing.T
	handler      http.Handler
	fake         *fakeProviders
	owner, alice webSession
	dana         *browser
	danaCSRF     string
	recovery     []string // dana's unused codes
	agentKey     string   // the key of dana's agent
	// thread and job are dana's work in the limited project from before it was limited.
	thread, job string
}

func newWebLeakWorld(t *testing.T, limited bool) *webLeakWorld {
	t.Helper()
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := createSetupAccount(directory, "admin", "owner", teammateOperatorPassword); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(directory, "leak.db"), restjobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 1, MaxRecords: 8, MaxEventsPerJob: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	ui, fake, _ := ssoHandler(t)
	ui.api = testWebHandlerWithProvider(t, store, "", func(config *restapi.Config) {
		config.RepositoryAliases["other"] = struct{}{}
		if limited {
			config.RepositoryAliases[webLeakProject] = struct{}{}
		}
	}).(*Handler).api
	ui.dashboard = stubDashboard
	ui.KeepAgentKeys(store)
	mux := http.NewServeMux()
	mux.Handle("/", ui)
	mux.Handle("/ui/setup", NewSetup(directory, "admin", nil))
	mux.Handle("/ui/preview", NewLocalPreview(store, store, store))

	w := &webLeakWorld{t: t, handler: mux, fake: fake, dana: newBrowser("192.0.2.7")}
	w.owner, _, _ = signInAs(t, mux, "owner", teammateOperatorPassword)
	letMembersInvite(t, mux, w.owner, true)
	w.alice = joinByInvite(t, mux, w.owner, "alice")
	joinByInvite(t, mux, w.owner, "dana")
	limit := func(project string, known ...string) {
		if _, err := store.SetProjectAccess(t.Context(), restjobs.ProjectAccessChange{
			Alias: project, Limited: true, Members: []string{"tm-alice"}, KnownAliases: known, ChangedBy: "admin",
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Once one project is limited, a name that no project has is refused instead of passed on. Both servers do that.
	limit("other", "widget", "other")
	if limited {
		for _, person := range []string{"tm-alice", "tm-dana"} {
			created, _, err := store.AdmitThreadAs("key-"+person, person, restjobs.Request{Repository: webLeakProject, Task: webLeakMarker + " task"})
			if err != nil {
				t.Fatal(err)
			}
			w.thread, w.job = created.Thread.ID, created.Jobs[0].ID
		}
		limit(webLeakProject, "widget", "other", webLeakProject)
		if err := store.ChangeProjectGroups(t.Context(), "tm-dana", func(ctx context.Context, tx *restjobs.ProjectGroupTx) error {
			id, err := tx.Create(ctx, webLeakMarker, "rocket")
			return errors.Join(err, tx.PlaceFolder(ctx, webLeakProject, id, true), tx.PlaceFolder(ctx, "widget", id, false))
		}); err != nil {
			t.Fatal(err)
		}
	}
	w.danaCSRF = w.dana.passwordSession(t, mux, "dana", inviteePassword)
	return w
}

// ask sends one request as dana, or as someone who is signed out.
func (w *webLeakWorld) ask(signedOut bool, method, path, body string) *httptest.ResponseRecorder {
	w.t.Helper()
	b, headers := w.dana, map[string]string{"Origin": "https://factory.example", "Content-Type": "application/json", "X-CSRF-Token": w.danaCSRF}
	if signedOut {
		b = newBrowser("192.0.2.8")
		delete(headers, "X-CSRF-Token")
	}
	return b.request(w.handler, method, "https://factory.example"+path, body, headers, false)
}

// as sends one JSON call as dana.
func (w *webLeakWorld) as(path string, body any) *httptest.ResponseRecorder {
	return w.dana.postJSON(w.handler, path, w.danaCSRF, body)
}

// invite is a new link the admin made.
func (w *webLeakWorld) invite() string {
	token, _ := createInviteAs(w.t, w.handler, w.owner, `{}`)
	return token
}

// session keeps the sign-in an answer gave dana.
func (w *webLeakWorld) session(answer *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	w.t.Helper()
	session, ok := w.dana.session(answer)
	if !ok {
		w.t.Fatalf("dana is not signed in: %d %s", answer.Code, answer.Body)
	}
	w.danaCSRF = session.csrf
	return answer
}

// agentCalls has dana's agent use every tool that reads, and one that is told the limited project's name.
func (w *webLeakWorld) agentCalls() *httptest.ResponseRecorder {
	w.t.Helper()
	told := httptest.NewRecorder()
	for _, call := range [][2]string{
		{"list_projects", `{}`}, {"list_tickets", `{}`}, {"list_tickets", `{"folder":"` + webLeakProject + `"}`}, {"list_people", `{}`},
		{"list_goals", `{}`}, {"weekly_summary", `{}`}, {"list_notebooks", `{}`}, {"search_notebooks", `{"query":"` + webLeakMarker + `"}`},
		{"create_ticket", `{"folder":"` + webLeakProject + `","text":"hello"}`},
	} {
		text, failed := useTool(w.t, w.handler, w.agentKey, call[0], call[1])
		w.t.Logf("%s %s = %v %s", call[0], call[1], failed, text)
		if strings.Contains(call[1], webLeakMarker) {
			text = strings.ReplaceAll(text, webLeakMarker, "")
		}
		if strings.Contains(call[1], webLeakProject) {
			text = strings.ReplaceAll(text, webLeakProject, "")
		}
		fmt.Fprintf(told, "%s %v %s\n", call[0], failed, text)
	}
	return told
}

func (w *webLeakWorld) localPreview() *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	w.handler.ServeHTTP(response, previewRequest(http.MethodGet, "/ui/preview"))
	return response
}

// webLeakCall is one address of the dashboard, with the answers an outsider and someone signed out may get.
type webLeakCall struct {
	method, path, body  string
	outsider, signedOut int
	// ask is the outsider's call when it takes more than a fixed body.
	ask func(w *webLeakWorld) *httptest.ResponseRecorder
}

// webLeakCalls are the dashboard's own addresses, in the order the test calls them. A call that signs
// someone in gets the session answer, which lists projects, so each is made with a sign-in that works.
var webLeakCalls = []webLeakCall{
	{method: "GET", path: "/", outsider: 302, signedOut: 302},
	{method: "GET", path: "/ui", outsider: 302, signedOut: 302},
	{method: "GET", path: "/ui/", outsider: 200, signedOut: 200},
	{method: "GET", path: "/ui/sw.js", outsider: 200, signedOut: 200},
	{method: "GET", path: "/ui/assets/index.html", outsider: 200, signedOut: 200},
	{method: "GET", path: "/ui/assets/" + webLeakProject, outsider: 404, signedOut: 404},
	{method: "GET", path: "/ui/setup", outsider: 200, signedOut: 200},
	{method: "GET", path: "/ui/preview", outsider: 404, signedOut: 404},
	{method: "GET", path: "/ui/api/picture", outsider: 404, signedOut: 404},

	{method: "GET", path: "/ui/session", outsider: 200, signedOut: 200},
	{method: "POST", path: "/ui/login", outsider: 200, signedOut: 400, ask: func(w *webLeakWorld) *httptest.ResponseRecorder {
		return w.session(w.dana.password(w.handler, "dana", inviteePassword))
	}},

	{method: "POST", path: accountNamePath, body: `{"name":"Dana Lee"}`, outsider: 200, signedOut: 401},
	{method: "POST", path: changePasswordPath, body: `{"current_password":"` + inviteePassword + `","new_password":"` + teammateNewPassword + `"}`, outsider: 200, signedOut: 401},
	{method: "GET", path: teammatesPath, outsider: 404, signedOut: 401},
	{method: "POST", path: agentsPath, body: `{"name":"Claude"}`, outsider: 201, signedOut: 401, ask: func(w *webLeakWorld) *httptest.ResponseRecorder {
		answer := w.as(agentsPath, map[string]string{"name": "Claude", "access": "write"})
		var made struct{ Key string }
		_ = json.Unmarshal(answer.Body.Bytes(), &made)
		w.agentKey = made.Key
		return answer
	}},
	{method: "GET", path: agentsPath, outsider: 200, signedOut: 401},
	{method: "POST", path: agentRemovePath, body: `{"id":"x"}`, outsider: 200, signedOut: 401},
	{method: "POST", path: agentMCPPath, body: listToolsCall, outsider: 401, signedOut: 401},
	{method: "POST", path: agentMCPPath, body: listToolsCall, outsider: 200, signedOut: 401, ask: (*webLeakWorld).agentCalls},
	{method: "POST", path: teammatesPath, body: `{"name":"Eve","username":"eve"}`, outsider: 404, signedOut: 401},
	{method: "POST", path: teammateResetPath, body: `{"username":"alice"}`, outsider: 404, signedOut: 401},
	{method: "POST", path: teammateRemovePath, body: `{"username":"alice"}`, outsider: 404, signedOut: 401},
	{method: "POST", path: teammateTwoStepResetPath, body: `{"username":"alice"}`, outsider: 404, signedOut: 401},
	{method: "POST", path: teamNamePath, body: `{"name":"Team"}`, outsider: 404, signedOut: 401},
	{method: "POST", path: memberInvitesPath, body: `{"enabled":true}`, outsider: 404, signedOut: 401},

	{method: "POST", path: invitesPath, body: `{"name":"Eve"}`, outsider: 201, signedOut: 401},
	{method: "GET", path: invitesPath, outsider: 200, signedOut: 401},
	{method: "POST", path: inviteRevokePath, body: `{"id":"0123456789abcdef"}`, outsider: 404, signedOut: 401},
	{method: "GET", path: invitePagePath, outsider: 200, signedOut: 200},
	{method: "POST", path: inviteCheckPath, body: `{"token":"none"}`, outsider: 200, signedOut: 404, ask: func(w *webLeakWorld) *httptest.ResponseRecorder {
		return newBrowser("192.0.2.9").postJSON(w.handler, inviteCheckPath, "", map[string]string{"token": w.invite()})
	}},
	{method: "POST", path: inviteAcceptPath, body: `{"token":"none"}`, outsider: 200, signedOut: 404, ask: func(w *webLeakWorld) *httptest.ResponseRecorder {
		return newBrowser("192.0.2.9").postJSON(w.handler, inviteAcceptPath, "", map[string]string{"token": w.invite(), "username": "newcomer", "password": inviteePassword})
	}},

	{method: "GET", path: accountSignInPath, outsider: 200, signedOut: 401},
	{method: "POST", path: accountLinkPath, body: `{"provider":"google","password":"` + teammateNewPassword + `"}`, outsider: 200, signedOut: 401},
	{method: "POST", path: accountUnlinkPath, body: `{"provider":"google","password":"` + teammateNewPassword + `"}`, outsider: 409, signedOut: 401},
	{method: "POST", path: signInFlowPrefix + "google/start", body: `{"purpose":"sign-in"}`, outsider: 200, signedOut: 200},
	{method: "GET", path: signInFlowPrefix + "google/callback", outsider: 303, signedOut: 303},

	{method: "GET", path: twoStepPath, outsider: 200, signedOut: 401},
	{method: "POST", path: twoStepStartPath, body: `{}`, outsider: 200, signedOut: 401},
	{method: "POST", path: twoStepEnablePath, body: `{}`, outsider: 200, signedOut: 401, ask: func(w *webLeakWorld) *httptest.ResponseRecorder {
		var started struct{ Secret string }
		if start := w.as(twoStepStartPath, struct{}{}); json.Unmarshal(start.Body.Bytes(), &started) != nil || started.Secret == "" {
			w.t.Fatalf("start: %d %s", start.Code, start.Body)
		}
		answer := w.as(twoStepEnablePath, map[string]string{"password": teammateNewPassword, "code": authenticatorCode(w.t, started.Secret, uint64(time.Now().Unix())/30)})
		var enabled struct {
			Codes []string `json:"recovery_codes"`
		}
		if json.Unmarshal(answer.Body.Bytes(), &enabled) != nil || len(enabled.Codes) < 2 {
			w.t.Fatalf("enable: %d %s", answer.Code, answer.Body)
		}
		w.recovery = enabled.Codes
		return answer
	}},
	{method: "POST", path: loginCodePath, outsider: 200, signedOut: 400, ask: func(w *webLeakWorld) *httptest.ResponseRecorder {
		w.dana.password(w.handler, "dana", teammateNewPassword)
		return w.session(w.dana.code(w.handler, w.recovery[0]))
	}},
	{method: "POST", path: twoStepRecoveryPath, body: `{"code":"000000"}`, outsider: 403, signedOut: 401},
	{method: "POST", path: twoStepDisablePath, body: `{"password":"` + teammateNewPassword + `","code":"000000"}`, outsider: 403, signedOut: 401},
	{method: "POST", path: "/ui/logout", outsider: 200, signedOut: 401},
}

// webLeakVolatile is what differs between two servers for no reason that matters: secrets, IDs and times. An asset ID counts
// the assets of the whole Factory, so its number differs, but not that there is one.
var webLeakVolatile = regexp.MustCompile(`[A-Za-z0-9_-]{20,}|\.\d{10}\.|[0-9a-f]{16}|\b[0-9a-z]{4,5}(-[0-9a-z]{4,5})+\b|\d{4}-\d\d-\d\dT[\d:.]+Z|\w{3}, \d\d \w{3} \d{4} [\d:]+ GMT|127\.0\.0\.1:\d+|"A-\d+"`)

// webLeakTold is all an answer tells: its status, headers and body.
func webLeakTold(answer *httptest.ResponseRecorder) string {
	var headers strings.Builder
	_ = answer.Header().Write(&headers)
	return fmt.Sprintf("%d %s%s", answer.Code, &headers, answer.Body)
}

func TestLimitedProjectsOnTheDashboard(t *testing.T) {
	limited, without := newWebLeakWorld(t, true), newWebLeakWorld(t, false)
	compare := func(who, call string, ask func(w *webLeakWorld) *httptest.ResponseRecorder, status int) {
		t.Helper()
		got, want := ask(limited), ask(without)
		if status != 0 && got.Code != status {
			t.Errorf("%s: %s = %d %s, want %d", who, call, got.Code, got.Body, status)
		}
		told := webLeakTold(got)
		same, wanted := webLeakVolatile.ReplaceAllString(told, "*"), webLeakVolatile.ReplaceAllString(webLeakTold(want), "*")
		if same != wanted {
			t.Errorf("%s: %s = %s\nwithout the limited project: %s", who, call, same, wanted)
		}
		// An answer may repeat the name that the caller put in the address.
		if strings.Contains(call, webLeakProject) {
			told = strings.ReplaceAll(told, webLeakProject, "")
		}
		if strings.Contains(told, webLeakMarker) {
			t.Errorf("%s: %s tells about the limited project: %s", who, call, told)
		}
	}

	// The member proves that the project is there to be told about.
	for _, path := range []string{"/ui/session", "/ui/api/v1/project-groups", "/ui/api/v1/threads/" + limited.thread} {
		if answer := limited.alice.send(t, limited.handler, "GET", path, ""); answer.Code != 200 || !strings.Contains(answer.Body.String(), webLeakMarker) {
			t.Fatalf("a member reads %s = %d %s, want the limited project", path, answer.Code, answer.Body)
		}
	}
	// The ID of a hidden ticket answers like one that nothing has.
	var ticket struct {
		Thread struct {
			AssetID string `json:"asset_id"`
		}
	}
	read := limited.alice.send(t, limited.handler, "GET", "/ui/api/v1/threads/"+limited.thread, "")
	if err := json.Unmarshal(read.Body.Bytes(), &ticket); err != nil || ticket.Thread.AssetID == "" {
		t.Fatalf("a member reads the ticket = %d %s, want its asset ID", read.Code, read.Body)
	}
	const named = "/ui/api/v1/assets?ids="
	if answer := limited.alice.send(t, limited.handler, "GET", named+ticket.Thread.AssetID, ""); answer.Code != http.StatusOK || !strings.Contains(answer.Body.String(), webLeakMarker) {
		t.Fatalf("a member asks for the ticket by its ID = %d %s", answer.Code, answer.Body)
	}
	for who, signedOut := range map[string]bool{"outsider": false, "signed out": true} {
		for hidden, unknown := range map[string]string{named + ticket.Thread.AssetID: named + "A-999999", "/ui/api/v1/assets?project=" + webLeakProject: "/ui/api/v1/assets?project=nothing-has-this-name"} {
			got, want := limited.proxied(signedOut, "GET", hidden), limited.proxied(signedOut, "GET", unknown)
			if webLeakTold(got) != webLeakTold(want) {
				t.Errorf("%s: %s = %s\nan unknown one = %s", who, hidden, webLeakTold(got), webLeakTold(want))
			}
		}
	}
	hidden := "/ui/api/v1/assets/" + ticket.Thread.AssetID
	if answer := limited.alice.send(t, limited.handler, "GET", hidden, ""); answer.Code != http.StatusOK {
		t.Fatalf("a member reads %s = %d %s", hidden, answer.Code, answer.Body)
	}
	for who, signedOut := range map[string]bool{"outsider": false, "signed out": true} {
		got, want := limited.proxied(signedOut, "GET", hidden), limited.proxied(signedOut, "GET", "/ui/api/v1/assets/A-999999")
		if got.Code < 400 || webLeakTold(got) != webLeakTold(want) {
			t.Errorf("%s: a hidden ID = %s\nan unknown ID = %s", who, webLeakTold(got), webLeakTold(want))
		}
	}
	for _, path := range apiPaths(t) {
		if !strings.HasPrefix(path, "/v1/") {
			continue
		}
		path = "/ui/api" + strings.NewReplacer("{thread}", limited.thread, "{job}", limited.job, "{project}", webLeakProject,
			"{goal}", "x", "{template}", "x", "{schedule}", "x", "{action}", "x").Replace(path)
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			for who, signedOut := range map[string]bool{"outsider": false, "signed out": true} {
				compare(who, method+" "+path, func(w *webLeakWorld) *httptest.ResponseRecorder { return w.proxied(signedOut, method, path) }, 0)
			}
		}
	}
	for _, call := range webLeakCalls {
		name := call.method + " " + call.path
		compare("signed out", name, func(w *webLeakWorld) *httptest.ResponseRecorder {
			return w.ask(true, call.method, call.path, call.body)
		}, call.signedOut)
		ask := call.ask
		if ask == nil {
			ask = func(w *webLeakWorld) *httptest.ResponseRecorder {
				return w.ask(false, call.method, call.path, call.body)
			}
		}
		compare("outsider", name, ask, call.outsider)
	}
	compare("signed out on the server's computer", "GET /ui/preview", (*webLeakWorld).localPreview, http.StatusServiceUnavailable)
}

// proxied sends a call the dashboard passes on. A stream ends after its first event.
func (w *webLeakWorld) proxied(signedOut bool, method, path string) *httptest.ResponseRecorder {
	ctx, stop := context.WithTimeout(w.t.Context(), 10*time.Second)
	defer stop()
	r := httptest.NewRequest(method, "https://factory.example"+path, strings.NewReader(`{}`)).WithContext(ctx)
	r.Header.Set("Origin", "https://factory.example")
	r.Header.Set("Content-Type", "application/json")
	if !signedOut {
		r.Header.Set("X-CSRF-Token", w.danaCSRF)
		r.AddCookie(w.dana.cookies[cookieName])
	}
	answer := firstWrite{httptest.NewRecorder(), stop}
	w.handler.ServeHTTP(answer, r)
	return answer.ResponseRecorder
}

// Every address in the code of the dashboard is in webLeakCalls, or is an API route that the proxy passes on.
func TestLeakTestKnowsEveryDashboardAddress(t *testing.T) {
	known := []string{}
	for _, call := range webLeakCalls {
		known = append(known, call.path)
	}
	for _, path := range apiPaths(t) {
		known = append(known, "/ui/api"+path)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, filepath.Join("..", "server", "runtime", "runtime.go"))
	found := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			value, _ := strconv.Unquote(literal.Value)
			if !strings.HasPrefix(value, "/ui") {
				return true
			}
			found++
			address, _, _ := strings.Cut(value, "#")
			prefix := strings.HasSuffix(address, "/") || address == "/ui/api"
			if !slices.Contains(known, address) && !(prefix && slices.ContainsFunc(known, func(path string) bool { return strings.HasPrefix(path, address) })) {
				t.Errorf("%s has the address %s: add the answers an outsider and someone signed out may get to webLeakCalls", name, address)
			}
			return true
		})
	}
	if found < 30 {
		t.Fatalf("found %d addresses, want the dashboard's", found)
	}
}
