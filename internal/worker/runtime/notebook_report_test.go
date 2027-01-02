package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/filestore"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

type referenceAgent struct{ scriptAgent }

func (a referenceAgent) Run(ctx context.Context, task harness.Task) (harness.Reply, error) {
	a.env = []string{"PATH=" + os.Getenv("PATH"), "REF=" + filepath.Join(task.NotesDir, ".factory-followup")}
	return a.scriptAgent.Run(ctx, task)
}

func TestPostgresNotebookReport(t *testing.T) {
	const swap = "mv pages/a.md tmp; mv pages/b.md pages/a.md; mv tmp pages/b.md"
	parent := t
	var helper string
	for _, mode := range []string{"host", "helper"} {
		for _, tc := range []struct {
			name, script, a, b string
			fail               bool
		}{
			{"swap", swap, "B", "A", false}, {"edit", swap + "; printf C > pages/b.md", "B", "AC", false},
			{"move", "mv pages/a.md pages/b.md; printf C > pages/a.md", "new", "A", false},
			{"link", "rm pages/a.md; ln -s b.md pages/a.md; printf C > pages/b.md", "A", "B", true},
			{"ignore", "echo draft.md > .gitignore; printf C > pages/draft.md", "A", "B", false},
			{"pictures", "printf C > pages/a.md; printf x > pages/p0.png", "AC", "B", false},
			{"scratch", "printf C > pages/a.md; for i in 1 2 3 4 5 6; do head -c 12000000 /dev/zero > scratch$i; done", "AC", "B", false},
			{"room", "printf C > pages/b.md; for i in 1 2 3 4 5 6 7; do { printf '\\211PNG\\r\\n\\032\\n'; head -c 9900000 /dev/zero; } > pages/aa$i.png; done", "A", "BC", false},
			{"readonly", "printf C > pages/a.md; mkdir locked; touch locked/x; chmod 500 locked", "AC", "B", false},
			{"last", "test ! -e .git; rm pages/*.md; test -z \"$(ls -A pages)\"", "", "", false},
			{"reference", `test ! -e .factory-followup; test "$(cat "$REF/after/pages/a.md")" = prior; mv pages/a.md "$REF/"`, "A", "B", false},
			{"rewritten", "rm pages/a.md; printf C > pages/a.md", "AC", "B", false}, {"saved over", "printf C > tmp; mv tmp pages/a.md", "AC", "B", false},
			{"false", "mv pages/a.md pages/c.md", "", "B", false},
			{"double", "mv pages/a.md pages/c.md; printf C > pages/d.md", "", "B", false},
			{"missing", "rm pages/*.md", "A", "B", true}, {"cut", "rm pages/*.md", "A", "B", true}, {"old", "rm pages/*.md", "A", "B", true},
			{"count", swap, "A", "B", true}, {"escape", swap, "A", "B", true}, {"duplicate", swap, "A", "B", true}, {"size", swap, "A", "B", true},
		} {
			if mode == "host" && tc.name == "false" {
				break
			}
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				ctx := t.Context()
				s := runtimePostgresStore(t)
				check := func(err error) {
					t.Helper()
					if err != nil {
						t.Fatal(err)
					}
				}
				store := filestore.NewFolder(t.TempDir())
				h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: store})
				check(err)
				s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
				check(s.CreateNotebook(ctx, "widget", "Widget"))

				ids := map[string]string{}
				for _, letter := range []string{"A", "B"} {
					if letter == "B" && (tc.name == "move" || tc.name == "last") {
						continue
					}
					n, e := s.CreateNote(ctx, "widget", "pages/"+strings.ToLower(letter)+".md", letter, restjobs.NoteChange{Actor: projectsfolder.ActorYou})
					check(e)
					ids[letter] = n.ID
				}
				if tc.name == "pictures" {
					// Together more than a sandbox may return.
					for i := range 8 {
						data := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{byte(i)}, 9<<20)...)
						key := filestore.NewKey()
						size, sum := int64(len(data)), fmt.Sprintf("%x", sha256.Sum256(data))
						check(s.BeginNoteFile(ctx, restjobs.NoteFile{Key: key, Notebook: "widget", Kind: restjobs.NotePicture, Name: fmt.Sprintf("p%d.png", i), Size: size, SHA256: sum}))
						check(store.Put(ctx, key, bytes.NewReader(data), size, sum))
						check(s.PublishNoteFile(ctx, key))
					}
				}
				thread, _, err := s.AdmitSessionThreadAs("first", "admin", restjobs.Request{Repository: "widget", Task: "edit"})
				check(err)
				c := notesClient(t, h)
				claim, err := c.claim(ctx, "run")
				check(err)
				var config restserver.RemoteWorkerConfig
				config.Limits.HarnessOutputBytes = 8192
				config.Limits.JobTimeout = "30s"
				run := func(runner harness.Runner) {
					jobCtx, cancel := context.WithCancel(ctx)
					defer cancel()
					hb := make(chan remoteHeartbeatResult, 1)
					hb <- remoteHeartbeatResult{}
					check(runWorkingNotes(ctx, jobCtx, cancel, hb, config, c, *claim, runner, t.TempDir()))
				}
				if tc.name == "reference" {
					run(scriptAgent{script: "printf prior > pages/a.md"})
					prior := claim.Job.ID
					_, _, _, err = s.AdmitThreadJobAs(thread.Thread.ID, "second", "admin", restjobs.Request{Repository: "widget", Task: "revise"})
					check(err)
					claim, err = c.claim(ctx, "followup")
					check(err)
					claim.NotebookFollowup = &remoteWorkerNotebookFollowup{Previous: prior}
				}
				var runner harness.Runner = referenceAgent{scriptAgent{script: tc.script}}
				if mode == "helper" {
					if helper == "" {
						dir, e := os.MkdirTemp("/tmp", "notebook-helper-")
						check(e)
						parent.Cleanup(func() { os.RemoveAll(dir) })
						helper = filepath.Join(dir, "helper")
						if out, e := exec.Command("go", "build", "-o", helper, "../../../cmd/factory-sandbox-helper").CombinedOutput(); e != nil {
							t.Fatalf("build %v: %s", e, out)
						}
					}
					scratch := t.TempDir()
					bin := filepath.Dir(helper)
					if tc.name == "readonly" {
						t.Cleanup(func() { os.Chmod(filepath.Join(scratch, "project", "locked"), 0700) })
					}
					check(os.WriteFile(filepath.Join(bin, "claude"), []byte(`#!/bin/sh
set -e
cat >/dev/null
REF=../job/notes/.factory-followup
`+tc.script+`
echo '{"type":"result","subtype":"success","result":"done"}'
`), 0700))
					executor, _, _ := newTestSandboxExecutor(t, func(ctx context.Context, j sandbox.Job, dir, out string) error {
						if tc.name == "old" {
							data, e := os.ReadFile(filepath.Join(dir, sandbox.JobFile))
							if e != nil {
								return e
							}
							if bytes.Contains(data, []byte(`"notebook":true`)) {
								// Exercise the strict decoder with the unfamiliar field name the old image sees.
								_, err := sandbox.DecodeJobSpec(bytes.Replace(data, []byte(`"notebook"`), []byte(`"unknown_notebook"`), 1))
								if err != nil {
									return err
								}
							}
							t.Error("old helper started agent")
						}
						var in, frame, log bytes.Buffer
						head := sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: j.ID, Generation: j.Generation}
						if e := sandbox.WriteBundle(&in, head, dir, sandbox.SnapshotLimits()); e != nil {
							return e
						}
						cmd := exec.CommandContext(ctx, helper, "--harness", "agent", "--job-id", j.ID, "--generation", fmt.Sprint(j.Generation), "--work-dir", scratch)
						cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "ANTHROPIC_BASE_URL=http://model-gateway:8080/anthropic", "ANTHROPIC_API_KEY=fxgw_test.token-0123456789"}
						cmd.Stdin, cmd.Stdout, cmd.Stderr = &in, &frame, &log
						if e := cmd.Run(); e != nil {
							t.Errorf("helper %v: %s", e, &log)
							return e
						}
						head.Kind = sandbox.FrameResult
						bundle, e := sandbox.ReadBundle(&frame, head, sandbox.ResultLimits(), scratch)
						if e != nil {
							return e
						}
						if e = os.CopyFS(out, os.DirFS(bundle.Dir)); e != nil {
							return e
						}
						manifest := filepath.Join(out, "notebook/report.json")
						data, e := os.ReadFile(manifest)
						if e != nil {
							return nil
						}
						var report sandbox.NoteReport
						if e = json.Unmarshal(data, &report); e != nil {
							return e
						}
						switch tc.name {
						case "cut":
							return os.WriteFile(manifest, data[:len(data)/2], 0600)
						case "missing":
							return os.Remove(manifest)
						case "false", "double":
							for i := range report.Entries {
								entry := &report.Entries[i]
								if entry.Path == "pages/c.md" && tc.name == "false" {
									entry.Original = "pages/unknown.md"
								}
								if entry.Path == "pages/d.md" {
									entry.Original = "pages/a.md"
								}
							}
						case "count":
							report.Count++
						case "escape":
							report.Entries[1].Path = "pages/../../outside"
						case "duplicate":
							report.Entries[1] = report.Entries[2]
						case "size":
							report.Entries[1].Size = 123456
						default:
							return nil
						}
						data, e = json.Marshal(report)
						if e != nil {
							return e
						}
						return os.WriteFile(manifest, data, 0600)
					})
					runner = testAgent(executor)
				}
				run(runner)
				job, e := s.Get(claim.Job.ID)
				check(e)
				if tc.fail && job.Status != restjobs.StatusFailed || !tc.fail && job.Status != restjobs.StatusSucceeded {
					t.Fatalf("unexpected %v %+v", job.Status, job.Verification)
				}
				if tc.fail {
					if tc.name == "link" && !strings.Contains(job.Verification.Reply, "a.md") {
						t.Error("missing unsafe name")
					}
					if tc.name == "old" && !strings.Contains(job.Verification.Reply, "sandbox") {
						t.Error("missing image warning")
					}
				} else {
					if tc.name == "pictures" && !strings.Contains(job.Verification.Reply, "Not included: p0.png (existing pictures cannot be changed)") {
						t.Errorf("unexpected reply %q", job.Verification.Reply)
					}
					if tc.name == "room" && mode == "helper" && !strings.Contains(job.Verification.Reply, "Not included: aa") {
						t.Errorf("unexpected reply %q", job.Verification.Reply)
					}
					changes, _, _, e := s.ReviewProposal(ctx, job.ID, "widget", "admin")
					check(e)
					var decisions []restjobs.NoteDecision
					for _, n := range changes {
						pick := "keep"
						if _, choice := n.Combined(); choice {
							pick = "agent"
						}
						decisions = append(decisions, restjobs.NoteDecision{ID: n.DecisionID(), Seen: n.Seen(), Pick: pick})
					}
					if len(decisions) > 0 {
						_, _, e = s.DecideProposal(ctx, "widget", "admin", restjobs.NoteChange{Actor: projectsfolder.ActorFactory, RunID: job.ID}, decisions)
						check(e)
					}
				}
				want := map[string]string{"a": tc.a, "b": tc.b}
				switch tc.name {
				case "ignore":
					want["draft"] = "new"
				case "false", "double":
					want["c"] = "freshA"
					if tc.name == "double" {
						want["d"] = "new"
					}
				}
				for name, w := range want {
					n, body, e := s.ReadNote(ctx, "widget", "pages/"+name+".md")
					if w == "" {
						if e == nil {
							t.Errorf("still have %s", name)
						}
						continue
					}
					check(e)
					if w == "new" || w == "freshA" {
						if n.ID == ids["A"] || n.ID == ids["B"] || body != map[string]string{"new": "C", "freshA": "A"}[w] {
							t.Errorf("wrong new %s", name)
						}
					} else if n.ID != ids[w[:1]] || body != w[len(w)-1:] {
						t.Errorf("wrong identity or text for %s", name)
					}
				}
			})
		}
	}
}

type handInAgent struct {
	t     *testing.T
	wants bool
}

func (a handInAgent) Run(_ context.Context, task harness.Task) (harness.Reply, error) {
	if told := strings.Contains(task.Prompt, "/tickets/export.md"); told != a.wants || (task.HandInDir != "") != a.wants {
		a.t.Errorf("hand-in folder = %q, told = %t, want %t", task.HandInDir, told, a.wants)
	}
	if told := strings.Contains(task.Prompt, "/evidence/"); told != a.wants {
		a.t.Errorf("asked for proof = %t, want %t", told, a.wants)
	}
	if !a.wants {
		return harness.Reply{Text: "Pass."}, nil
	}
	for name, text := range map[string]string{"tickets/beds.md": "Dig the beds\n\nTwo beds.", "notes/soil.md": "Soil\n\nClay.", "evidence/beds.png": "\x89PNG\r\n\x1a\n", "report.json": finishedReport} {
		if err := os.WriteFile(filepath.Join(task.HandInDir, name), []byte(text), 0o600); err != nil {
			return harness.Reply{}, err
		}
	}
	return harness.Reply{Text: "| Beds | ![Beds](evidence/beds.png) |"}, nil
}

// A ticket on notes in the database gives new notes, tickets and proof, as one on a folder does. Planning a goal needs it.
func TestPostgresWorkingNotesHandIn(t *testing.T) {
	ctx := t.Context()
	s := runtimePostgresStore(t)
	h, err := restapi.New(s, restserver.APIKey{}, restapi.Config{DashboardOperatorID: "admin", MaxRequestBodyBytes: 4096, MaxTaskBytes: 2048, RepositoryAliases: map[string]struct{}{"widget": {}}, Ready: func() bool { return true }, ReadyError: func(context.Context) error { return nil }, RemoteWorkerAPI: &restapi.RemoteWorkerAPIConfig{Secret: []byte(folderTestSecret), Store: s}, FileStore: filestore.NewFolder(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	s.SetProjectPeople(restjobs.ProjectPeople{IsAdmin: func(id string) bool { return id == "admin" }, IsEnabled: func(string) bool { return true }})
	if err := s.CreateNotebook(ctx, "widget", "Widget"); err != nil {
		t.Fatal(err)
	}
	thread, _, err := s.AdmitSessionThreadAs("first", "admin", restjobs.Request{Repository: "widget", Task: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	c := notesClient(t, h)
	c.harnessRuns = newHarnessRuns(map[string]nativeHarness{"pi": {adapter: "pi"}})
	claim, err := c.claim(ctx, "run")
	if err != nil || claim == nil || !claim.HandIn {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	var config restserver.RemoteWorkerConfig
	config.Limits.HarnessOutputBytes, config.Limits.JobTimeout = 8192, "30s"
	jobCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	hb := make(chan remoteHeartbeatResult, 1)
	hb <- remoteHeartbeatResult{}
	if err := runWorkingNotes(ctx, jobCtx, cancel, hb, config, c, *claim, handInAgent{t, true}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	now, err := s.Get(thread.Jobs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if now.Verification.Report == nil || now.Verification.Report.Result != "The links work." {
		t.Errorf("report = %+v", now.Verification.Report)
	}
	answer := now.Verification.Reply
	for _, want := range []string{"[Dig the beds](#asset/", "[Soil](#asset/"} {
		if !strings.Contains(answer, want) {
			t.Errorf("no %s in %s", want, answer)
		}
	}
	if _, text, err := s.ReadNote(ctx, "widget", "pages/Soil.md"); err != nil || !strings.Contains(text, "Clay.") {
		t.Errorf("new note = %q, %v", text, err)
	}
	if proof, err := s.Proofs(ctx, now.ID); err != nil || len(proof[now.ID]) != 1 || proof[now.ID][0].Name != "beds.png" {
		t.Errorf("proof = %+v, %v", proof, err)
	}
}
