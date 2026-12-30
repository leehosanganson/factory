package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestImportedTicketActions(t *testing.T) {
	baseline := make(map[string]int)
	for _, state := range []string{"same", "edited", "closed", "gone", "down"} {
		for _, agent := range []string{"none", "idle", "asking", "running"} {
			// A normal holder comment becomes an answer, follow-up or next-run note after assignment.
			for _, action := range []struct {
				name, method, path, body string
				review                   bool
			}{
				{"comment", "POST", "comments", `{"body":"Monday","issue_version":"VERSION"}`, agent != "none"},
				{"note only", "POST", "comments", `{"body":"Monday","start":false,"issue_version":"VERSION"}`, false},
				{"mention", "POST", "comments", `{"body":"@helper Monday","reply_only":true,"issue_version":"VERSION"}`, true},
				{"interrupt", "POST", "comments", `{"body":"Monday","steer_job_id":"JOB","issue_version":"VERSION"}`, agent == "running"},
				{"stop and send", "POST", "comments", `{"body":"Monday","steer_job_id":"JOB","stop":true,"issue_version":"VERSION"}`, agent != "none"},
				{"start", "PUT", "working", `{"working":true,"issue_version":"VERSION"}`, agent == "none"},
				{"move to todo", "PUT", "working", `{"working":false}`, false},
				{"assign", "PUT", "agent", `{"agent":"automatic","issue_version":"VERSION"}`, true},
				{"clear", "PUT", "agent", `{"agent":""}`, false},
				{"check", "POST", "jobs", `{"task":"check","repository":"gadgets"}`, true},
				{"approve", "POST", "merge", "", agent == "idle"},
				{"close", "POST", "complete", "", false},
				{"dates", "PUT", "due-date", `{"due_date":"2030-01-01"}`, false},
				{"owner", "PUT", "owner", `{"owner":""}`, false},
				{"goal", "PUT", "goal", `{"goal_id":""}`, false},
				{"criteria", "POST", "criteria", `{"text":"Monday"}`, false},
				{"priority", "PUT", "priority", `{"priority":"high"}`, false},
				{"labels", "PUT", "labels", `{"labels":["later"]}`, false},
				{"backlog", "PUT", "position", `{"backlog":false}`, false},
			} {
				t.Run(state+"/"+agent+"/"+action.name, func(t *testing.T) {
					var reads atomic.Int32
					fake := newIntakeIssueFake(t)
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if !strings.HasSuffix(r.URL.Path, "/issues/1") {
							fake.server.Config.Handler.ServeHTTP(w, r)
							return
						}
						report := issueOneJSON
						if reads.Add(1) > 1 {
							switch state {
							case "edited":
								report = strings.Replace(report, "blank page", "blue page", 1)
							case "closed":
								report = strings.Replace(report, `"open"`, `"closed"`, 1)
							case "gone":
								w.WriteHeader(404)
								return
							case "down":
								w.WriteHeader(503)
								return
							}
						}
						_, _ = w.Write([]byte(report))
					}))
					defer server.Close()
					h := newGitHubTestHandler(t, server.URL)
					h.config.MaxTaskBytes = 65536
					h.config.People = []Person{{ID: "admin", Role: "operator", Enabled: true}}
					connectGitHub(t, h, githubTestToken)
					if r := addGitHubProject(h, "octo/gadgets"); r.Code != 201 {
						t.Fatal(r.Code)
					}
					r := intakeCall(h, "POST", "/v1/projects/gadgets/github-issues", `{"repository":"octo/gadgets","id":101,"number":1}`)
					var result struct{ Ticket string }
					if json.Unmarshal(r.Body.Bytes(), &result) != nil || result.Ticket == "" {
						t.Fatal(r.Code, r.Body.String())
					}
					m := h.manager.(*restjobs.LocalManager)
					id := result.Ticket
					s, err := m.GetThread(id)
					if err != nil {
						t.Fatal(err)
					}
					version := s.Thread.GitHub.Version
					job := "missing"
					if agent != "none" {
						if _, err = m.AssignThreadAgentAs(id, "first", "admin", true, restjobs.AgentAutomatic, true, version); err != nil {
							t.Fatal(err)
						}
						run, err := m.ClaimNextAttempt()
						if err != nil {
							t.Fatal(err)
						}
						job = run.Job.ID
						if agent == "asking" {
							if err := m.RecordVerificationEvidenceForAttempt(run.Attempt, restjobs.VerificationEvidence{Checks: []restjobs.VerificationCheck{}, Limitations: []string{restjobs.LimitationAgentNotVerdict}, AwaitingAnswer: &restjobs.AwaitingAnswer{Question: "Which day?"}}); err != nil {
								t.Fatal(err)
							}
						}
						if agent != "running" {
							if err := m.FinishAttempt(run.Attempt, restjobs.StatusSucceeded); err != nil {
								t.Fatal(err)
							}
						}
					}
					h.applyHarnessReport(harnessReport{WorkerID: "worker", BootID: "boot", Agents: []harnessAgentReport{{Name: "helper", Adapter: "pi", Result: "idle"}}})
					body := strings.NewReplacer("VERSION", version, "JOB", job).Replace(action.body)
					req := httptest.NewRequest(action.method, "/v1/threads/"+id+"/"+action.path, strings.NewReader(body))
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("Idempotency-Key", "act")
					req.Header.Set("Factory-Issue-Version", version)
					w := httptest.NewRecorder()
					h.ServeAsDashboardOperator(w, req)
					key := agent + "/" + action.name
					if state == "same" {
						baseline[key] = w.Code
					}
					want := baseline[key]
					if action.review && state != "same" {
						want = 409
					} else if action.path == "jobs" {
						want = 202
					} else if action.review || action.name == "comment" || action.name == "note only" {
						want = 200
					}
					if (reads.Load() > 1) != action.review || w.Code != want || w.Code >= 500 {
						t.Fatalf("reads=%d review=%v status=%d %.150s", reads.Load()-1, action.review, w.Code, w.Body.String())
					}
				})
			}
		}
	}
}
