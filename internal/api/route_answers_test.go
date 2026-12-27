package restapi

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

var updateRouteAnswers = flag.Bool("update-route-answers", false, "rewrite testdata/route_answers.txt with the answers the API gives now")

// routeAnswerMethods is in this order because DELETE and OPTIONS come after every method that needs the object.
var routeAnswerMethods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}

// firstWrite is a response that ends its request at the first byte of the body, so a stream answers and stops.
type firstWrite struct {
	*httptest.ResponseRecorder
	stop context.CancelFunc
}

func (w firstWrite) Write(data []byte) (int, error) {
	defer w.stop()
	return w.ResponseRecorder.Write(data)
}

// WriteString hides the recorder's own, which would not stop the request.
func (w firstWrite) WriteString(data string) (int, error) { return w.Write([]byte(data)) }

func (w firstWrite) SetWriteDeadline(time.Time) error { return nil }

// routeAnswer names a response by its status, Allow header and error code. A 404 with its own message came
// from the route's handler, so the message is kept to tell it from a refused route.
func routeAnswer(response *httptest.ResponseRecorder) string {
	answer := fmt.Sprint(response.Code)
	if allow, ok := response.Header()["Allow"]; ok {
		answer += fmt.Sprintf(" %q", strings.Join(allow, "|"))
	}
	var body struct {
		Error errorDTO `json:"error"`
	}
	if response.Code >= 400 && json.Unmarshal(response.Body.Bytes(), &body) == nil && body.Error.Code != "" {
		answer += " " + body.Error.Code
		if response.Code == http.StatusNotFound && body.Error.Message != "Resource not found." {
			answer += " (" + body.Error.Message + ")"
		}
	}
	return answer
}

// The file lists paths under the answers each kind of caller gets for every method. It was written before the
// routes moved to one table, so it holds what callers relied on. To add a route, add its path, and wrong paths
// near it, anywhere in a section, run the test with -update-route-answers, and read the change.
func TestRouteAnswers(t *testing.T) {
	file := filepath.Join("testdata", "route_answers.txt")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for _, section := range strings.Split(string(data), "== ")[1:] {
		name, rest, _ := strings.Cut(section, "\n")
		var paths []string
		for _, line := range strings.Split(rest, "\n") {
			if strings.HasPrefix(line, "/") {
				paths = append(paths, line)
			}
		}
		var answers *routeAnswers
		var groups []string
		byGroup := map[string][]string{}
		for i, path := range paths {
			if i%100 == 0 { // One store holds at most 1000 jobs.
				answers = newRouteAnswers(t, name)
			}
			group := answers.of(path)
			if byGroup[group] == nil {
				groups = append(groups, group)
			}
			byGroup[group] = append(byGroup[group], path)
		}
		fmt.Fprintf(&got, "== %s\n", name)
		for _, group := range groups {
			fmt.Fprintf(&got, "\n%s%s\n", group, strings.Join(byGroup[group], "\n"))
		}
		got.WriteString("\n")
	}
	if *updateRouteAnswers {
		if err := os.WriteFile(file, []byte(strings.TrimSuffix(got.String(), "\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want := strings.Split(string(data), "\n")
	for i, line := range strings.Split(strings.TrimSuffix(got.String(), "\n"), "\n") {
		if i >= len(want) || line != want[i] {
			t.Fatalf("answers changed at line %d of %s: got %q. Run with -update-route-answers and read the diff.", i+1, file, line)
		}
	}
}

type routeAnswers struct {
	t       *testing.T
	manager restjobs.Manager
	handler *Handler
	seeds   int
}

func newRouteAnswers(t *testing.T, section string) *routeAnswers {
	t.Helper()
	jobs := restjobs.Config{QueueCapacity: 1000, MaxConcurrentJobs: 1, MaxRecords: 1000, MaxEventsPerJob: 8, MaxTaskBytes: 128}
	config := Config{
		MaxRequestBodyBytes: 256, MaxTaskBytes: 128,
		RepositoryAliases:   map[string]struct{}{"widget": {}},
		DashboardOperatorID: "admin",
		Ready:               func() bool { return section != "not ready" },
		GitHubWebhook: GitHubWebhookConfig{
			Secret: []byte(webhookTestSecret), TriggerLabel: "factory:ready",
			Sources: map[string]string{"acme/issues": "widget"}, Owners: map[string]string{"acme/issues": "issue-owner"},
		},
		RemoteWorkerAPI: &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: &liveNotesFake{}},
	}
	var manager restjobs.Manager = newTestManager(t, jobs)
	switch section {
	case "ready", "not ready":
	case "SQLite store": // Only a durable store has schedules.
		store, err := restjobs.OpenSQLiteStore(filepath.Join(webhookPrivateDir(t), "routes.db"), jobs)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.CloseStore() })
		manager = store
	case "not accepting work":
		config.ExecutionReady = func() bool { return false }
	case "no Worker API, no webhook":
		config.RemoteWorkerAPI, config.GitHubWebhook = nil, GitHubWebhookConfig{}
	default:
		t.Fatalf("unknown section %q", section)
	}
	principals := []restserver.PrincipalConfig{{ID: "admin", Role: "operator", Enabled: true}, {ID: "alice", Role: "submitter", Enabled: true}}
	named := newPrincipalTestHandler(t, manager, principals...)
	handler, err := New(manager, named.key, config)
	if err != nil {
		t.Fatal(err)
	}
	return &routeAnswers{t: t, manager: manager, handler: handler}
}

// of returns the answers for one path: a line for each set of callers that get the same ones.
func (a *routeAnswers) of(path string) string {
	token := func(value string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			if value != "" {
				r.Header.Set("Authorization", "Bearer "+value)
			}
			a.handler.ServeHTTP(w, r)
		}
	}
	callers := []struct {
		name  string
		serve func(http.ResponseWriter, *http.Request)
	}{
		{"dashboard admin", a.handler.ServeAsDashboardOperator},
		{"dashboard submitter", func(w http.ResponseWriter, r *http.Request) {
			a.handler.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: "alice", Role: "submitter"})
		}},
		{"operator token", token(namedPrincipalToken("admin"))},
		{"submitter token", token(namedPrincipalToken("alice"))},
		{"shared key", token(testAPIKey)},
		{"worker token", token(remoteTestSecret)},
		{"no sign-in", token("")},
	}
	var lines []string
	names := map[string][]string{}
	for _, caller := range callers {
		target := a.seed(path)
		var answers []string
		methods := map[string][]string{}
		for _, method := range routeAnswerMethods {
			ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
			r := httptest.NewRequest(method, target, strings.NewReader("")).WithContext(ctx)
			r.Header.Set("Content-Type", "application/json")
			w := firstWrite{httptest.NewRecorder(), stop}
			caller.serve(w, r)
			stop()
			answer := routeAnswer(w.ResponseRecorder)
			if methods[answer] == nil {
				answers = append(answers, answer)
			}
			methods[answer] = append(methods[answer], method)
		}
		for i, answer := range answers {
			if len(methods[answer]) == len(routeAnswerMethods) {
				answers[i] = "any " + answer
			} else {
				answers[i] = strings.Join(methods[answer], " ") + " " + answer
			}
		}
		line := strings.Join(answers, "; ")
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
		names[line] = append(names[line], caller.name)
	}
	var group strings.Builder
	for _, line := range lines {
		fmt.Fprintf(&group, "  %s: %s\n", strings.Join(names[line], ", "), line)
	}
	return group.String()
}

// seed replaces each {name} in path with a new object of alice's in the widget project.
func (a *routeAnswers) seed(path string) string {
	a.t.Helper()
	check := func(err error) {
		if err != nil {
			a.t.Fatal(err)
		}
	}
	a.seeds++
	key := fmt.Sprintf("seed-%d", a.seeds)
	path = strings.NewReplacer("{project}", "widget", "{action}", "abcdef12").Replace(path)
	if strings.Contains(path, "{thread}") || strings.Contains(path, "{job}") {
		created, _, err := a.manager.(restjobs.ThreadStore).AdmitThreadAs(key, "alice", restjobs.Request{Repository: "widget", Task: "Paint"})
		check(err)
		path = strings.NewReplacer("{thread}", created.Thread.ID, "{job}", created.Jobs[0].ID).Replace(path)
	}
	if strings.Contains(path, "{asset}") {
		created, _, err := a.manager.(restjobs.ThreadStore).AdmitThreadAs(key, "alice", restjobs.Request{Repository: "widget", Task: "Paint"})
		check(err)
		ref := restjobs.AssetRef{Kind: restjobs.AssetTicket, Ref: created.Thread.ID}
		numbers, err := a.manager.(restjobs.AssetIDStore).AssetNumbers(context.Background(), []restjobs.AssetRef{ref})
		check(err)
		path = strings.ReplaceAll(path, "{asset}", assetID(numbers[ref]))
	}
	if strings.Contains(path, "{goal}") {
		goal, err := a.manager.(restjobs.GoalStore).CreateGoal("alice", restjobs.GoalInput{Repository: "widget", Name: key})
		check(err)
		path = strings.ReplaceAll(path, "{goal}", goal.ID)
	}
	if strings.Contains(path, "{event}") {
		event, _, err := a.manager.(restjobs.EventStore).CreateEvent("alice", key, restjobs.EventInput{Title: "Paint", AllDay: true, Start: "2027-01-01", End: "2027-01-01", Repeat: restjobs.RepeatWeek, Repository: "widget"})
		check(err)
		path = strings.ReplaceAll(path, "{event}", event.ID)
	}
	if strings.Contains(path, "{template}") {
		template, err := a.manager.(restjobs.RequestTemplateStore).CreateRequestTemplate("alice", restjobs.RequestTemplateInput{Repository: "widget", Name: key, Task: "Paint"})
		check(err)
		path = strings.ReplaceAll(path, "{template}", template.ID)
	}
	if store, ok := a.manager.(restjobs.ScheduleStore); ok && strings.Contains(path, "{schedule}") {
		schedule, _, err := store.CreateSchedule("alice", key, restjobs.ScheduleInput{Cron: "0 0 1 1 *", Repository: "widget", Task: "Paint"})
		check(err)
		path = strings.ReplaceAll(path, "{schedule}", schedule.ID)
	}
	return strings.ReplaceAll(path, "{schedule}", "none")
}
