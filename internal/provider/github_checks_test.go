package restprovider

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGitHubChecks(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, state string
		failures    int
	}{
		{"unprotected", "", 0}, {"missing", "waiting", 0}, {"running", "waiting", 0}, {"success", "passed", 0}, {"rerun", "passed", 0}, {"failure", "failed", 2}, {"optional", "passed", 1}, {"wrong app", "waiting", 0}, {"moved", "stale", 0}, {"cancelled", "waiting", 1}, {"skipped", "passed", 0}, {"action_required", "failed", 1}, {"closed", "failed", 1}, {"permission", "permission", 0}, {"status permission", "permission", 0}, {"rules permission", "permission", 0}, {"rate limit", "error", 0}, {"refused", "error", 0}, {"wrong commit", "error", 0}, {"legacy red", "failed", 1}, {"status from a named app", "passed", 0}, {"classic missing", "waiting", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const root = "/repos/example/shop"
			head := sha
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected write %s", r.Method)
				}
				denied := func() { w.WriteHeader(403); fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`) }
				switch r.URL.Path {
				case root + "/pulls/42":
					fmt.Fprintf(w, `{"number":42,"state":%q,"head":{"ref":"work","sha":%q,"repo":{"full_name":"example/shop"}},"base":{"ref":"main","repo":{"full_name":"example/shop"}}}`, map[bool]string{true: "closed", false: "open"}[tc.name == "closed"], head)
				case root + "/branches/main":
					if tc.name == "unprotected" {
						fmt.Fprint(w, `{"protected":false}`)
						return
					}
					if tc.name == "status from a named app" {
						fmt.Fprint(w, `{"protected":true,"protection":{"required_status_checks":{"contexts":["lint"],"checks":[{"context":"lint","app_id":7}]}}}`)
						return
					}
					fmt.Fprint(w, `{"protected":true,"protection":{"required_status_checks":{"contexts":["lint"]}}}`)
				case root + "/rules/branches/main":
					if tc.name == "rules permission" {
						denied()
						return
					}
					fmt.Fprint(w, `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"test","integration_id":1}]}}]`)
				case root + "/commits/" + sha + "/check-runs":
					app := 1
					status := "completed"
					conclusion := "success"
					extra := ""
					commit := sha
					switch tc.name {
					case "unprotected":
						t.Error("checks were read although none is required")
						w.WriteHeader(503)
						return
					case "missing":
						fmt.Fprint(w, `{"check_runs":[]}`)
						return
					case "wrong app":
						app = 2
					case "running":
						status = "in_progress"
					case "wrong commit":
						commit = strings.Repeat("b", 40)
					case "moved":
						head = strings.Repeat("c", 40)
					case "rate limit":
						w.Header().Set("Retry-After", "10")
						denied()
						return
					case "refused":
						w.WriteHeader(403)
						return
					case "permission":
						denied()
						return
					case "cancelled", "skipped", "action_required":
						conclusion = tc.name
					case "closed":
						conclusion = "failure"
					case "failure", "optional":
						if tc.name == "failure" {
							conclusion = "failure"
						}
						extra = fmt.Sprintf(`,{"head_sha":%q,"name":"optional","status":"completed","conclusion":"failure","html_url":"https://bad.example/"}`, sha)
					}
					fmt.Fprintf(w, `{"check_runs":[{"head_sha":%q,"name":"test","app":{"id":%d},"status":%q,"conclusion":%q,"html_url":"https://github.com/example/shop/runs/5"}%s]}`, commit, app, status, conclusion, extra)
				case root + "/commits/" + sha + "/status":
					if tc.name == "status permission" {
						denied()
						return
					}
					if tc.name == "classic missing" {
						fmt.Fprintf(w, `{"sha":%q,"statuses":[]}`, sha)
						return
					}
					state := "success"
					if tc.name == "legacy red" {
						state = "failure"
					}
					fmt.Fprintf(w, `{"sha":%q,"statuses":[{"context":"lint","state":%q}]}`, sha, state)
				default:
					t.Errorf("unexpected GitHub endpoint %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			pub := NewGitHubPublisherWithTokenPushAt(srv.URL, "fake", srv.Client(), nil)
			got, err := pub.GitHubChecks(t.Context(), "example/shop", 42, "work", sha)
			var permission MissingCheckPermission
			switch tc.state {
			case "permission":
				if !errors.As(err, &permission) {
					t.Fatal(err)
				}
			case "error":
				if err == nil || errors.As(err, &permission) {
					t.Fatal("must retry")
				}
			case "":
				if got != nil || err != nil {
					t.Fatal(got, err)
				}
			default:
				if err != nil || got == nil || got.State != tc.state || len(got.Failed) != tc.failures {
					t.Fatal(got, err)
				}
				if (got.Reason == "closed") != (tc.name == "closed") {
					t.Fatal(got)
				}
				for _, f := range got.Failed {
					if want := map[string]string{"cancelled": "cancelled", "action_required": "action_required"}[tc.name]; f.Result != want {
						t.Fatal(f)
					}
					if f.Required != (f.Name != "optional") || !strings.HasPrefix(f.URL, "https://github.com/example/shop/") {
						t.Fatal(f)
					}
				}
			}
		})
	}
}
