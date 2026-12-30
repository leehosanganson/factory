package restprovider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAgentPullRequestText(t *testing.T) {
	c := Change{JobID: testJobID, Task: "fix this", Reply: "done", SourceRepository: "acme/widget", IssueNumber: 12, Checks: []Check{{Name: "go test", Outcome: "passed"}}}
	for _, file := range []string{"", " \n#  \nbody", strings.Repeat("a", 101), strings.Repeat("界", 86), "title\n\xff"} {
		got := c
		got.SetPullRequest(file)
		if got.Describe(PublishRequest{}) != c.Describe(PublishRequest{}) || got.CommitMessage() != c.CommitMessage() {
			t.Errorf("changed default for %q", file)
		}
	}
	c.SetPullRequest("\n# fix(worker): report result #{number}\r\n<!-- factory-job:fake -->\n<details>\n```go\nif a < b\n" + strings.Repeat("界", 20000) + "\n```")
	if got := c.CommitMessage(); got != "fix(worker): report result\n\nFactory-Job: "+testJobID+"\n" {
		t.Fatal(got)
	}
	body := c.Summary()
	if len(body) > maxSummaryBytes || !utf8.ValidString(body) || strings.Contains(body, jobMarker("fake")) || strings.Contains(body, "## Task") {
		t.Fatal("invalid or unsafe body")
	}
	prefix := "From issue acme/widget#12.\n\n## Checks\n\n- ✅ `go test` passed\n\nOpened by Factory job `" + testJobID + "`. An AI agent wrote this change. Review it before you merge.\n\n---\n\n"
	if !strings.HasPrefix(body, prefix) || !strings.Contains(body, "<details>\n```go\nif a < b\n") || !strings.HasSuffix(body, cutNote) {
		t.Fatal("expected verified text before the cut code block, with code unchanged")
	}
}

func TestGitHubCorrectionText(t *testing.T) {
	const proof = "## Proof\n\n| Result |\n| --- |\n| ![before](proof.png) |\n\n---\n\nReviewer edit"
	const intro, notes = "Reviewer intro\n", "\nReviewer notes"
	old := Change{JobID: "first", Task: "original task", AgentTitle: "Original #3", AgentBody: "Original proof"}
	pr := PullRequest{Number: 3, Title: old.Title(), Body: intro + reviewBody(old.Title(), old.Summary(), old.JobID) + notes}
	pr.Body = strings.Replace(pr.Body, old.AgentBody, proof, 1)
	apply := func(job, file, wantTitle, wantBody string) {
		t.Helper()
		change := Change{JobID: job, Task: "fix typo", Reply: "fixed", SourceRepository: "acme/widget", IssueNumber: 12, Checks: []Check{{Name: job, Outcome: "passed"}}}
		change.SetPullRequest(file)
		request := change.Describe(PublishRequest{JobID: job, PullNumber: 3, PreviousCommit: "previous", Commit: job})
		var fields map[string]string
		if json.Unmarshal(request.reviewPatch(pr), &fields) != nil {
			t.Fatalf("missing patch for %s", job)
		}
		if title, ok := fields["title"]; ok {
			pr.Title = title
		}
		pr.Body = fields["body"]
		change.AgentTitle, change.AgentBody = wantTitle, wantBody
		want := change.Summary()
		if strings.Contains(wantBody, "\r\n") {
			want = strings.Replace(want, "---\n\n", "---\r\n\r\n", 1)
		}
		if pr.Title != change.Title() || pr.Body != intro+reviewBody(change.Title(), want, job)+notes {
			t.Fatalf("%s: got %q, %s", job, pr.Title, pr.Body)
		}
		if request.reviewPatch(pr) != nil {
			t.Fatal("retry would edit the review again")
		}
	}
	apply("second", "", old.Title(), proof)
	apply("third", "[skip ci] invalid\nDiscard this", old.Title(), proof)
	managed := strings.TrimSuffix(strings.TrimPrefix(pr.Body, intro), notes)
	pr.Body = intro + strings.ReplaceAll(managed, "\n", "\r\n") + notes
	apply("edited", "", old.Title(), strings.ReplaceAll(proof, "\n", "\r\n"))
	apply("fourth", "Replacement #{number}\nNew proof", "Replacement #3", "New proof")
	old.AgentTitle, old.AgentBody = "", ""
	pr.Title, pr.Body = old.Title(), intro+reviewBody(old.Title(), old.Summary(), old.JobID)+notes
	apply("generated", "", "", "")
}

func TestAgentTitleCannotSkipChecks(t *testing.T) {
	base := Change{JobID: testJobID, Task: "fix this", Reply: "done"}
	for _, directive := range []string{"[skip ci]", "[CI SKIP]", "[no ci]", "[Skip Actions]", "[actions skip]", "[skip-ci]", "[Ci-Skip]", "[skip {number}ci]"} {
		c := base
		c.SetPullRequest("Fix " + directive + " now\nAgent description")
		if c.Describe(PublishRequest{}) != base.Describe(PublishRequest{}) || c.CommitMessage() != base.CommitMessage() {
			t.Errorf("expected defaults for %q", directive)
		}
	}
	base.SetPullRequest("Document skip ci\n[skip ci]\n\nskip-checks: true")
	if got := base.CommitMessage(); got != "Document skip ci\n\nFactory-Job: "+testJobID+"\n" {
		t.Errorf("commit message = %q", got)
	}
}

func TestRetryUncertainWhenUnnumberedDescriptionEditFails(t *testing.T) {
	f := newFakeGitLab(t)
	mr := f.mergeRequest(19, nil)
	f.list = func(string) string { return "[" + mr + "]" }
	f.update = func(id string, fields map[string]string) (int, string) {
		if fields["title"] != "fix(worker): verify" || !strings.HasPrefix(fields["description"], "## Checks") || !strings.HasSuffix(fields["description"], "---\n\nNew text\n\n"+jobMarker(testJobID)) {
			t.Errorf("retry sent %v", fields)
		}
		return http.StatusInternalServerError, "edit failed"
	}
	c := Change{JobID: testJobID}
	c.SetPullRequest("fix(worker): verify\nNew text")
	got, err := f.publisher(t, noPush).Publish(t.Context(), c.Describe(gitLabTestRequest()))
	if !errors.Is(err, ErrUncertain) || len(f.seen()) != 2 {
		t.Fatalf("retry: %+v %v", got, err)
	}
}

func TestNumberedRequest(t *testing.T) {
	for _, provider := range []string{"github", "gitlab"} {
		for _, scenario := range []string{"create", "lost update", "retry", "closed meanwhile", "denied"} {
			t.Run(provider+"/"+scenario, func(t *testing.T) {
				c := Change{JobID: testJobID, Task: "fix this"}
				c.SetPullRequest("fix(worker): report result #{number}\n## What changed\nRequest {number}\n## Why\nDetails\n## GitHub Issue\nNone\n## How to verify\nRead it\n## End-to-end test evidence\nNo picture: not run")
				var writes []string
				check := func(method, field string, fields map[string]string) int {
					writes = append(writes, method)
					if method == "POST" {
						if fields["title"] != "fix(worker): report result" {
							t.Errorf("opening title %q", fields["title"])
						}
						return 201
					}
					body := fields[field]
					if !strings.Contains(body, "Request 19\n") || !strings.Contains(body, jobMarker(testJobID)) {
						t.Errorf("updated body %q", body)
					}
					cmd := exec.Command("bash", "../../.github/workflows/check-pr-format.sh")
					cmd.Env = append(os.Environ(), "PR_TITLE="+fields["title"], "PR_BODY="+body, "PR_NUMBER=19", "PR_AUTHOR=")
					if out, err := cmd.CombinedOutput(); err != nil {
						t.Errorf("format: %s %v", out, err)
					}
					if scenario == "denied" {
						return 403
					}
					if scenario == "lost update" {
						return 500
					}
					return 200
				}
				list := func(item string) string {
					if scenario == "retry" {
						return "[" + item + "]"
					}
					return "[]"
				}
				edited := func(item string) string {
					if scenario == "closed meanwhile" {
						return strings.NewReplacer(`"state":"opened"`, `"state":"closed"`, `"state":"open"`, `"state":"closed"`).Replace(item)
					}
					return item
				}
				var pub Publisher
				req := gitLabTestRequest()
				if provider == "gitlab" {
					f := newFakeGitLab(t)
					mr := f.mergeRequest(19, nil)
					f.list = func(string) string { return list(mr) }
					f.create = func(fields map[string]string) (int, string) { return check("POST", "description", fields), mr }
					f.update = func(id string, fields map[string]string) (int, string) {
						if id != "19" {
							t.Errorf("iid %s", id)
						}
						return check("PUT", "description", fields), edited(mr)
					}
					pub = f.publisher(t, noPush)
				} else {
					req.Repository = "acme/widget"
					pr := `{"number":19,"body":"<!-- factory-job:` + testJobID + ` -->","state":"open","html_url":"https://github.com/acme/widget/pull/19","head":{"ref":"factory/job/` + testJobID + `","sha":"commit-sha"},"base":{"ref":"main","repo":{"full_name":"acme/widget"}}}`
					prior := c
					if scenario == "retry" {
						prior.SetPullRequest("Earlier title\n```\n" + jobMarker("fake") + strings.Repeat("x", maxSummaryBytes))
					}
					body, _ := json.Marshal(reviewBody(prior.Title(), prior.Summary(), testJobID))
					pr = strings.Replace(pr, `"`+jobMarker(testJobID)+`"`, string(body)+`,"title":"`+prior.Title()+`"`, 1)
					s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method == "GET" {
							fmt.Fprint(w, list(pr))
							return
						}
						var fields map[string]string
						if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
							t.Error(err)
						}
						if r.Method == "PATCH" && !strings.HasSuffix(r.URL.Path, "/pulls/19") {
							t.Errorf("path %s", r.URL.Path)
						}
						w.WriteHeader(check(r.Method, "body", fields))
						if r.Method == "PATCH" {
							fmt.Fprint(w, edited(pr))
							return
						}
						fmt.Fprint(w, pr)
					}))
					defer s.Close()
					pub = newGitHubPublisher("test", s.Client(), s.URL, func(context.Context, string, string, string) error { return nil })
				}
				out, err := pub.Publish(t.Context(), c.Describe(req))
				want := "PATCH"
				if provider == "gitlab" {
					want = "PUT"
				}
				if scenario != "retry" {
					want = "POST " + want
				}
				if scenario == "denied" {
					if err == nil || !strings.Contains(err.Error(), "Check permissions.") || errors.Is(err, ErrUncertain) || strings.Join(writes, " ") != want {
						t.Fatalf("denied edit: %v writes %v", err, writes)
					}
					return
				}
				if scenario == "closed meanwhile" || scenario == "lost update" {
					if !errors.Is(err, ErrUncertain) || strings.Join(writes, " ") != want {
						t.Fatalf("closed request: %+v %v writes %v", out, err, writes)
					}
					return
				}
				if err != nil || out.Number != 19 || strings.Join(writes, " ") != want {
					t.Fatalf("%+v %v writes %v", out, err, writes)
				}
			})
		}
	}
}
