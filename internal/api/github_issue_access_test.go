package restapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestPostgresGitHubIssueSourceAccess(t *testing.T) {
	for _, backend := range []string{"memory", "sqlite", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			h := newGitHubTestHandler(t, newFakeGitHub(t).URL)
			h.config.MaxTaskBytes = 4096
			var pg *restjobs.PostgresStore
			switch backend {
			case "postgres":
				pg = newPostgresAPIStore(t, 4, managerConfig(8, 16, 8))
				h.manager = pg
			case "sqlite":
				store, _ := newSQLiteWebhookHandler(t, 8192, 4096)
				defer store.CloseStore()
				h.manager = store
			}
			connectGitHub(t, h, githubTestToken)
			if addGitHubProject(h, "octo/gadgets").Code != 201 {
				t.Fatal("connect")
			}
			person := restserver.Principal{ID: "reader", Role: "submitter"}
			// Memory cannot persist membership. Give all three handlers the same request access.
			access := func() (restjobs.ProjectAccessState, error) {
				return restjobs.ProjectAccessState{Projects: map[string]restjobs.ProjectAccess{"widget": {Limited: true, Members: []string{person.ID}}, "gadgets": {Limited: true}}}, nil
			}
			const source = "octo/gadgets"
			number := 1
			job := restjobs.Request{Repository: "widget", Task: "work", Issue: &number, IssueProvenance: &restjobs.IssueProvenance{Tracker: "github", SourceRepository: source, IssueNumber: 1, Version: strings.Repeat("a", 64), URL: "https://github.com/octo/gadgets/issues/1", Title: "Fix"}}
			body, err := json.Marshal(job)
			if err != nil {
				t.Fatal(err)
			}
			type answer struct {
				code int
				body string
			}
			call := func(method, path, body string) answer {
				w := httptest.NewRecorder()
				r := withAccess(httptest.NewRequest(method, path, strings.NewReader(body)), access)
				r.Header.Set("Content-Type", "application/json")
				r.Header.Set("Idempotency-Key", "dispatch")
				if path == "/v1/jobs" {
					h.createJob(w, r, person)
				} else {
					h.githubIssues(routeCall{w, r, person, map[string]string{"alias": "gadgets"}})
				}
				return answer{w.Code, w.Body.String()}
			}
			const path = "/v1/projects/gadgets/github-issues"
			type route struct {
				name   string
				status int
				run    func() answer
			}
			ways := []route{
				{"picker", 404, func() answer { return call("GET", path, "") }},
				{"manual import", 404, func() answer { return call("POST", path, `{"repository":"octo/gadgets","number":1,"id":101}`) }},
				{"REST and confirmed CLI", 400, func() answer { return call("POST", "/v1/jobs", string(body)) }},
			}
			if pg != nil {
				if _, err := pg.SetProjectAccess(ctx, restjobs.ProjectAccessChange{Alias: "gadgets", Limited: true, KnownAliases: []string{"widget"}, ChangedBy: "admin"}); err != nil {
					t.Fatal(err)
				}
				if _, err := pg.EnablePollerIntakeSource(ctx, source, "dashboard", person.ID); err != nil {
					t.Fatal(err)
				}
				cli, err := pg.RegisterIntakeOwner(ctx, source, "cli", restjobs.IntakeOwnerPoller)
				if err != nil {
					t.Fatal(err)
				}
				hook, err := pg.RegisterIntakeOwner(ctx, source, "factory", restjobs.IntakeOwnerWebhook)
				if err != nil {
					t.Fatal(err)
				}
				h.config.GitHubWebhook = GitHubWebhookConfig{Secret: []byte(webhookTestSecret), TriggerLabel: "factory", Sources: map[string]string{source: "widget"}, Owners: map[string]string{source: person.ID}, Generations: map[string]int64{source: hook.Generation}}
				ways = append(ways, route{"signed webhook into widget", 409, func() answer {
					payload := `{"action":"labeled","label":{"name":"factory"},"repository":{"full_name":"Octo/Gadgets"},"issue":` + issueOneJSON + "}"
					w := githubWebhookRequest(h, payload, "first", "issues", true)
					return answer{w.Code, w.Body.String()}
				}})
				for _, way := range []string{"dashboard", "cli", "cli into widget", "legacy poller", "legacy into widget"} {
					ways = append(ways, route{way, 0, func() answer {
						req := job
						if !strings.HasSuffix(way, "into widget") {
							req.Repository = "gadgets"
						}
						var err error
						switch way {
						case "cli", "cli into widget":
							_, _, err = pg.AdmitIssuePollerThread(ctx, way, "github-issue-poller", req, "cli", cli)
						case "dashboard":
							_, _, err = pg.AdmitIssuePollerThread(ctx, way, person.ID, req, way, restjobs.IntakeOwner{SourceRepository: source, TriggerLabel: way, Kind: restjobs.IntakeOwnerPoller, Generation: 1})
						default:
							_, _, err = pg.AdmitIssuePoller(ctx, "legacy", person.ID, req, "legacy")
						}
						if err != restjobs.ErrIntakeOwnerNoAccess {
							t.Errorf("%s: want access refusal, got %v", way, err)
						}
						if err == nil {
							return answer{}
						}
						return answer{body: err.Error()}
					}})
				}
			}
			before := make([]answer, len(ways))
			for i, way := range ways {
				before[i] = way.run()
			}
			issue := restjobs.GitHubIssue{Repository: "Octo/Gadgets", Number: 1, State: "open", Version: "initial"}
			if _, _, err := h.manager.(restjobs.ThreadStore).CreateTicketAs("hidden", "admin", restjobs.Ticket{Repository: "gadgets", Task: "quoted", GitHub: &issue}); err != nil {
				t.Fatal(err)
			}
			for i, way := range ways {
				t.Run(way.name, func(t *testing.T) {
					if after := way.run(); after != before[i] || after.code != way.status {
						t.Errorf("without: %+v; with: %+v", before[i], after)
					}
				})
			}
			// With both memberships, the same dispatch must reach the actual conflict.
			limited := access
			access = func() (restjobs.ProjectAccessState, error) {
				state, err := limited()
				state.Projects["gadgets"] = state.Projects["widget"]
				return state, err
			}
			if got := call("POST", "/v1/jobs", string(body)); got.code != 409 || !strings.Contains(got.body, "issue_provenance_conflict") {
				t.Errorf("both projects open: %+v", got)
			}
		})
	}
}
