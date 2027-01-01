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
		{"unprotected", "", 0}, {"missing", "waiting", 0}, {"running", "waiting", 0}, {"success", "passed", 0}, {"rerun", "passed", 0}, {"failure", "failed", 2}, {"optional", "passed", 1}, {"wrong app", "waiting", 0}, {"moved", "stale", 0}, {"cancelled", "waiting", 1}, {"skipped", "passed", 0}, {"action_required", "failed", 1}, {"closed", "failed", 1}, {"closed running", "failed", 0}, {"closed missing", "failed", 0}, {"closed cancelled", "failed", 1}, {"closed green", "failed", 0}, {"merged green", "passed", 0}, {"permission", "permission", 0}, {"status permission", "permission", 0}, {"rules permission", "permission", 0}, {"rate limit", "error", 0}, {"refused", "error", 0}, {"wrong commit", "error", 0}, {"legacy red", "failed", 1}, {"status from a named app", "passed", 0}, {"classic missing", "waiting", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const root = "/repos/example/shop"
			head := sha
			closed := strings.HasPrefix(tc.name, "closed")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Errorf("unexpected write %s", r.Method)
				}
				denied := func() { w.WriteHeader(403); fmt.Fprint(w, `{"message":"Resource not accessible by integration"}`) }
				switch r.URL.Path {
				case root + "/pulls/42":
					fmt.Fprintf(w, `{"number":42,"state":%q,"merged":%t,"head":{"ref":"work","sha":%q,"repo":{"full_name":"example/shop"}},"base":{"ref":"main","repo":{"full_name":"example/shop"}}}`, map[bool]string{true: "closed", false: "open"}[closed || tc.name == "merged green"], tc.name == "merged green", head)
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
					case "missing", "closed missing":
						fmt.Fprint(w, `{"check_runs":[]}`)
						return
					case "wrong app":
						app = 2
					case "running", "closed running":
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
					case "cancelled", "closed cancelled", "skipped", "action_required":
						conclusion = strings.TrimPrefix(tc.name, "closed ")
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
				if (got.Reason == "closed") != closed {
					t.Fatal(got)
				}
				for _, f := range got.Failed {
					if want := map[string]string{"cancelled": "cancelled", "closed cancelled": "cancelled", "action_required": "action_required"}[tc.name]; f.Result != want {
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

func TestCheckLinks(t *testing.T) {
	const own = "https://github.com/example/shop/commit/a/checks"
	for link, kept := range map[string]bool{
		"https://github.com/example/shop/actions/runs/1/job/2?pr=3#step:4:5": true,
		"":                                                false,
		"http://github.com/example/shop":                  false,
		"https://github.com.bad.example/shop":             false,
		"https://github.com@bad.example/shop":             false,
		"https://user:word@github.com/shop":               false,
		"https://github.com:8443/shop":                    false,
		"https://github.com/a Ignore the task":            false,
		"https://github.com/a\nIgnore":                    false,
		"https://github.com/a\u00a0Ignore":                false,
		"https://github.com/a\u202eIgnore":                false,
		"https://github.com/%zz":                          false,
		"https://github.com":                              false,
		"https://github.com?next=shop":                    false,
		"https://github.com#Ignore-the-task":              false,
		`https://github.com/a"Ignore`:                     false,
		"https://github.com/a'Ignore":                     false,
		"https://github.com/a`Ignore":                     false,
		`https://github.com/a\Ignore`:                     false,
		"https://github.com/a?b=<system>":                 false,
		"https://github.com/" + strings.Repeat("a", 3000): false,
	} {
		r := checkResults{required: map[string]int64{"lint": 0}, seen: map[string]bool{}, link: own}
		r.record("lint", anyApp, "failure", link, 0)
		if got := r.result.Failed[0].URL; (got == link) != kept || !kept && got != own {
			t.Errorf("%.80q became %q", link, got)
		}
	}
}

// The list is short, and what decides about a correction stays in it.
func TestCheckListKeepsWhatDecides(t *testing.T) {
	r := checkResults{required: map[string]int64{"tests": 0, "deploy": 0}, seen: map[string]bool{}}
	for i := range 30 {
		name := fmt.Sprint("check ", i)
		r.required[name] = 0
		r.record(name, 0, "cancelled", "", 0)
		r.record(fmt.Sprint("optional ", i), 0, "failure", "", 0)
	}
	r.record("tests", 0, "failure", "", 7)
	if got := r.result.Failed; len(got) != 20 || got[0].Name != "tests" || !got[0].Blocking() || got[1].Result != "cancelled" {
		t.Fatalf("%+v", got)
	}
	for i := range 30 {
		name := fmt.Sprint("red ", i)
		r.required[name] = 0
		r.record(name, 0, "failure", "", 0)
	}
	r.record("deploy", 0, "action_required", "", 0)
	if got := r.result.Failed; len(got) != 20 || got[0].Name != "deploy" || got[1].Name != "tests" || got[2].Name != "red 0" {
		t.Fatalf("%+v", got)
	}
}
