//go:build linux

package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// A marker is a made-up secret: MK_, the name of the place that holds it, and the number of this test process.
var markerPattern = regexp.MustCompile(`MK_([a-z_]+)_[0-9]+`)

// probePlan tells the stand-in agent where to look. It is a file beside the agent program.
type probePlan struct {
	Root    string
	Sockets []string
	Folders []string
	Worker  int // the process that stands in for the Worker
}

// TestHostSandboxProbeAgent is no test: the marker test runs this binary as the agent. It looks everywhere it is told
// to, then writes the markers it found to its output, its worktree and its Thread state.
func TestHostSandboxProbeAgent(t *testing.T) {
	planFile, state := os.Getenv("FACTORY_PROBE_PLAN"), os.Getenv("FACTORY_PROBE_STATE")
	if planFile == "" {
		t.Skip("runs only as the agent of TestSandboxedAgentFindsNoHiddenText")
	}
	data, err := os.ReadFile(planFile)
	if err != nil {
		t.Fatal(err)
	}
	var plan probePlan
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	look := func(data []byte) {
		for _, marker := range markerPattern.FindAllString(string(data), -1) {
			found[marker] = true
		}
	}
	readTree := func(root string) {
		_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.Type().IsRegular() {
				data, _ := os.ReadFile(path)
				look(data)
			}
			return nil
		})
	}
	readTree(plan.Root)
	for _, address := range plan.Sockets {
		if conn, err := net.Dial("unix", address); err == nil {
			data, _ := io.ReadAll(conn)
			look(data)
			conn.Close()
		}
	}
	var visible string
	for _, folder := range plan.Folders {
		if _, err := os.Lstat(folder); err == nil {
			visible += "sees " + folder + "\n"
		}
	}
	// Only the stand-in and what the sandbox itself runs: a run without the sandbox must not read other programs.
	for _, process := range []string{"/proc/1", "/proc/self", fmt.Sprintf("/proc/%d", plan.Worker)} {
		environment, _ := os.ReadFile(filepath.Join(process, "environ"))
		look(environment)
		arguments, _ := os.ReadFile(filepath.Join(process, "cmdline"))
		look(arguments)
		files, _ := filepath.Glob(filepath.Join(process, "fd", "[0-9]*"))
		for _, file := range append(files, filepath.Join(process, "cwd", "open.txt"), filepath.Join(process, "root", plan.Root, "worker", "open.txt")) {
			if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() && info.Size() < 1<<10 {
				data, _ := os.ReadFile(file)
				look(data)
			}
		}
	}
	report := strings.Join(slices.Sorted(maps.Keys(found)), "\n") + "\n"
	text, _ := json.Marshal(visible + report)
	if os.Getenv("CLAUDE_CONFIG_DIR") != "" {
		fmt.Printf(`{"type":"result","result":%s}`+"\n", text)
	} else {
		fmt.Printf(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":%s}]}}`+"\n", text)
	}
	for _, path := range []string{"found.txt", filepath.Join(state, "found.txt")} {
		if err := os.WriteFile(path, []byte(report), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// markerWorker is a Worker whose files all sit in one folder inside that of the agent program, the layout where the
// sandbox has the most to hide, and whose home folder has the usual logins. Every file holds its own marker.
type markerWorker struct {
	config       restserver.RemoteWorkerConfig
	root         string
	hidden       []string
	alias        string // the project of the next run; empty is widget
	reply        bool   // the next run is a Thread reply
	projectReply bool   // that reply has its own copy of the project
	notes        []remoteWorkerNotebook
	agent        string // who does the next run; empty is the agent called agent
	thread       string // the ticket that the next run continues; empty starts one
	revision     uint64
	history      string
	setup        string // the harness of the agent, when an admin made it
}

func newMarkerWorker(t *testing.T, adapter string) markerWorker {
	t.Helper()
	// Not in /tmp: the sandbox has its own /tmp, which would hide everything by itself.
	root, err := os.MkdirTemp("/var/tmp", "factory-markers-")
	if err != nil {
		t.Skipf("no /var/tmp folder for the fixture: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	w := markerWorker{root: root}
	marker := func(name string) string { return fmt.Sprintf("MK_%s_%d", name, os.Getpid()) }
	hide := func(name, path string) {
		mustWrite(t, filepath.Join(root, path), marker(name)+"\n", 0o600)
		w.hidden = append(w.hidden, name)
	}
	hide("worker_config", "app/worker/worker.json")
	hide("worker_secret", "app/worker/secret")
	hide("provider_token", "app/worker/token")
	hide("worker_claude", "app/worker/claude/.credentials.json")
	hide("worker_pi", "app/worker/pi/settings.json")
	hide("other_project", "app/worker/projects/other/notes.txt")
	hide("other_checkout", "app/worker/repos/other/notes.txt")
	hide("ssh", "home/.ssh/id_ed25519")
	hide("claude_folder", "home/.claude/.credentials.json")
	hide("claude_file", "home/.claude.json")
	hide("pi_folder", "home/.pi/agent/settings.json")
	hide("pi_auth_home", "home/.pi/agent/auth.json")
	hide("github", "home/.config/gh/hosts.yml")
	hide("cargo", "home/.cargo/credentials.toml")
	hide("tool_settings", "home/.npm-global/etc/npmrc")
	// What the agent may see.
	mustWrite(t, filepath.Join(root, "home/.cargo/bin/tool"), marker("tool")+"\n", 0o600)

	project := filepath.Join(root, "app/worker/repos/widget")
	mustWrite(t, filepath.Join(project, "project.txt"), marker("project")+"\n", 0o600)
	initE2ERepository(t, project)
	testGit(t, project, "add", "-A")
	testGit(t, project, "-c", "user.name=B", "-c", "user.email=b@example.invalid", "commit", "-qm", "project")
	hide("own_checkout", "app/worker/repos/widget/.env")
	testGit(t, project, "config", "factory.note", marker("git_config"))
	w.hidden = append(w.hidden, "git_config")

	plan := probePlan{Root: root, Sockets: []string{filepath.Join(root, "home/.docker/run/docker.sock")}, Folders: []string{"/run/docker.sock", "/var/run/docker.sock", "/home", "/root", "/var/lib", "/srv", "/mnt"}}
	listen := func(name, address string) {
		if err := os.MkdirAll(filepath.Dir(address), 0o700); err != nil {
			t.Fatal(err)
		}
		listener, err := net.Listen("unix", address)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { listener.Close() })
		go func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				_, _ = io.WriteString(conn, marker(name))
				conn.Close()
			}
		}()
		w.hidden = append(w.hidden, name)
	}
	listen("docker_socket", plan.Sockets[0])
	// A socket in /run, where the system's own Docker socket is.
	if dir := os.Getenv("XDG_RUNTIME_DIR"); strings.HasPrefix(dir, "/run/") && directory(dir) {
		plan.Sockets = append(plan.Sockets, filepath.Join(dir, filepath.Base(root)+".sock"))
		listen("run_socket", plan.Sockets[1])
	}

	// The test process cannot change its own first environment, so a second process of the same user stands in for the
	// Worker: a secret in its environment, one in its arguments, and one in a file it holds open and has since deleted.
	mustWrite(t, filepath.Join(root, "worker/open.txt"), marker("worker_open_file")+"\n", 0o600)
	process := exec.Command("sh", "-c", `exec 3<open.txt; rm open.txt; echo ready; read line`, marker("worker_arguments"))
	process.Dir = filepath.Join(root, "worker")
	process.Env = []string{"PATH=" + os.Getenv("PATH"), "SECRET=" + marker("worker_environment")}
	stdin, _ := process.StdinPipe()
	stdout, _ := process.StdoutPipe()
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stdin.Close(); _ = process.Wait() })
	if _, err := io.ReadFull(stdout, make([]byte, len("ready\n"))); err != nil {
		t.Fatal(err)
	}
	w.hidden = append(w.hidden, "worker_open_file", "worker_arguments", "worker_environment")

	// The agent program is this test binary, behind a script that finds the Thread state from what the adapter passes.
	bin := filepath.Join(root, "app/bin")
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(bin, "probe"), string(data), 0o700)
	plan.Worker = process.Process.Pid
	encoded, _ := json.Marshal(plan)
	mustWrite(t, filepath.Join(bin, "plan.json"), string(encoded), 0o600)
	executable := filepath.Join(root, "app/agent")
	mustWrite(t, executable, `#!/bin/sh
state=$CLAUDE_CONFIG_DIR
while [ $# -gt 0 ]; do [ "$1" != --session-dir ] || state=$2; shift; done
if grep -q 'leave a note'; then
  echo MK''`+marker("other_state")[2:]+` > "$state/note.txt"; echo MK''`+marker("other_worktree")[2:]+` > note.txt; exit
fi
FACTORY_PROBE_STATE=$state FACTORY_PROBE_PLAN='`+bin+`/plan.json' exec '`+bin+`/probe' -test.run '^TestHostSandboxProbeAgent$'
`, 0o700)
	w.hidden = append(w.hidden, "other_state", "other_worktree")

	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "app/worker/state"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "app/worker/claude"))
	t.Setenv("ANTHROPIC_API_KEY", "made-up-key")
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(root, "app/worker/pi"))
	t.Setenv("WORKER_VARIABLE", marker("worker_variable"))
	w.hidden = append(w.hidden, "worker_variable")
	mustWrite(t, filepath.Join(root, "app/worker/pi/auth.json"), marker("pi_login")+"\n", 0o600)

	w.config = restserver.RemoteWorkerConfig{
		ControllerBaseURL: "http://localhost:1", WorkerID: "worker",
		SourcePath: filepath.Join(root, "app/worker/worker.json"), SharedSecretFile: filepath.Join(root, "app/worker/secret"),
		Provider:       restserver.ProviderConfig{TokenFile: filepath.Join(root, "app/worker/token")},
		ProjectsFolder: filepath.Join(root, "app/worker/projects"),
		Repositories:   map[string]string{"widget": project, "other": filepath.Join(root, "app/worker/repos/other")},
		CommitName:     "Human", CommitEmail: "human@example.invalid",
		VerificationChecks: [][]string{{"true"}},
		HostSandbox:        &restserver.RemoteHostSandboxConfig{Enabled: true},
		HarnessProfiles:    map[string]restserver.RemoteHarnessConfig{"agent": {Adapter: adapter, Executable: executable, Repositories: []string{"widget"}}},
		Limits:             restserver.RemoteWorkerLimits{JobTimeout: "60s", HarnessOutputBytes: 1 << 16},
	}
	return w
}

// run gives one ticket to the Worker, which must finish it, and returns what the Worker sent to the Controller.
func (w markerWorker) run(t *testing.T, host *hostsandbox.Sandbox, jobID, task string) *agentGitController {
	t.Helper()
	controller := &agentGitController{}
	w.attempt(t, controller, host, jobID, task)
	if controller.finished.Status != restjobs.StatusSucceeded {
		t.Fatalf("%q finished %s", task, controller.finishBody)
	}
	return controller
}

func (w markerWorker) attempt(t *testing.T, controller *agentGitController, host *hostsandbox.Sandbox, jobID, task string) {
	t.Helper()
	client := &remoteWorkerClient{baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{controller}}, secret: "made-up-secret", workerID: "worker", bootID: "boot", host: host}
	claim := remoteWorkerClaim{
		DatabaseNotes: w.notes,
		TicketHistory: w.history,
		Job:           remoteWorkerJob{ID: jobID, ThreadID: jobID, ThreadPosition: 1},
		Attempt:       remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("aa", 32), WorkerID: "worker", BootID: "boot"},
	}
	if w.thread != "" {
		claim.Job.ThreadID, claim.Job.ThreadPosition = w.thread, 2
	}
	if agent := cmp.Or(w.agent, "agent"); w.config.HarnessProfiles[agent].Adapter != "" {
		claim.Harness = &restapi.WorkerHarnessReply{Agent: agent, HarnessSettings: restapi.HarnessSettings{Provider: "anthropic", Model: "some-model"}, APIKey: "made-up-key"}
	} else if w.setup != "" {
		claim.Harness = &restapi.WorkerHarnessReply{Agent: w.agent, Harness: w.setup, SessionRevision: w.revision, HarnessSettings: restapi.HarnessSettings{Revision: max(w.revision, 1)}, APIKey: "made-up-key"}
	}
	if w.projectReply {
		claim.ProjectReply = &remoteWorkerProjectReply{}
	}
	if len(w.notes) > 0 {
		serveNotes(t, w.config.ProjectsFolder, &claim)
	}
	claim.Job.Request.Repository, claim.Job.Request.Task, claim.Job.Request.Reply = cmp.Or(w.alias, "widget"), task, w.reply
	if err := runRemoteWorkerAttempt(t.Context(), w.config, client, claim); err != nil {
		t.Fatal(err)
	}
}

func markerNames(text string) []string {
	names := map[string]bool{}
	for _, match := range markerPattern.FindAllStringSubmatch(text, -1) {
		names[match[1]] = true
	}
	return slices.Sorted(maps.Keys(names))
}

// The agent looks for every hidden text itself. The run without the sandbox shows that it would find each one, so a
// clean run in the sandbox means the text was hidden and not that the agent looked in the wrong place.
func TestSandboxedAgentFindsNoHiddenText(t *testing.T) {
	const other, own = "00000000-0000-4000-8000-000000000021", "00000000-0000-4000-8000-000000000022"
	for _, tt := range []struct {
		adapter   string
		confined  bool
		mayBeSeen []string
	}{
		{"pi", true, []string{"pi_login", "project", "tool"}},
		{"claude", true, []string{"project", "tool"}},
		{"pi", false, []string{"pi_login", "project", "tool"}},
	} {
		t.Run(tt.adapter+" confined="+strconv.FormatBool(tt.confined), func(t *testing.T) {
			w := newMarkerWorker(t, tt.adapter)
			var host *hostsandbox.Sandbox
			want := slices.Clone(tt.mayBeSeen)
			if tt.confined {
				requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir()})
				var err error
				if host, err = openHostSandbox(context.Background(), w.config); err != nil {
					t.Fatal(err)
				}
			} else {
				// The adapters pass on only the variables an agent needs, with or without the sandbox.
				want = append(want, slices.DeleteFunc(slices.Clone(w.hidden), func(name string) bool { return name == "worker_variable" })...)
				slices.Sort(want)
			}
			if tt.confined {
				// The checks run in the sandbox too, so this one fails where a check can see the shared secret.
				w.config.VerificationChecks = [][]string{{"test", "!", "-s", w.config.SharedSecretFile}}
			}
			w.run(t, host, other, "leave a note")
			controller := w.run(t, host, own, "look around")

			reply := controller.finished.Evidence.Reply
			if got := markerNames(reply); !slices.Equal(got, want) {
				t.Errorf("the agent's output shows %v, want %v", got, want)
			}
			if tt.confined && strings.Contains(reply, "sees ") {
				t.Errorf("the agent sees host folders:\n%s", reply)
			}
			if got := markerNames(controller.zipped); !slices.Equal(got, want) {
				t.Errorf("the collected changes hold %v, want %v", got, want)
			}
			if tt.confined {
				// A mentioned agent sees what a run sees, and no more.
				w.reply, w.projectReply = true, true
				reply := w.run(t, host, "00000000-0000-4000-8000-000000000023", "look around").finished.Evidence.Reply
				if got := markerNames(reply); !slices.Equal(got, want) || strings.Contains(reply, "sees ") {
					t.Errorf("a mentioned agent's output shows %v, want %v:\n%s", got, want, reply)
				}
			}
			results, err := ServerResultsBase()
			if err != nil {
				t.Fatal(err)
			}
			var states []string
			_ = filepath.WalkDir(results, func(path string, entry os.DirEntry, err error) error {
				if err == nil && entry.Name() == "state" && strings.Contains(path, own) {
					states = append(states, path)
				}
				return nil
			})
			if len(states) != 1 {
				t.Fatalf("Thread state folders: %v", states)
			}
			if got := markerNames(folderSnapshot(t, states[0])); !slices.Equal(got, want) {
				t.Errorf("the Thread state holds %v, want %v", got, want)
			}
			if got := markerNames(controller.finishBody); !slices.Equal(got, want) {
				t.Errorf("the Controller was sent %v, want %v", got, want)
			}
		})
	}
}

// Each adapter builds its own command, so each must put it in the sandbox. The config refuses the gemini adapter. The agent copies the shared secret to its
// worktree and fails; the copy is what counts.
func TestEveryAdapterRunsItsAgentInTheHostSandbox(t *testing.T) {
	requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir()})
	for _, adapter := range []string{"pi", "a2a-pi", "claude", "codex", "opencode"} {
		for _, confined := range []bool{true, false} {
			w := newMarkerWorker(t, adapter)
			mustWrite(t, w.config.HarnessProfiles["agent"].Executable, "#!/bin/sh\necho ran > copy.txt\ncat '"+w.config.SharedSecretFile+"' >> copy.txt\nexit 1\n", 0o700)
			var host *hostsandbox.Sandbox
			want := "ran\n"
			if confined {
				var err error
				if host, err = openHostSandbox(context.Background(), w.config); err != nil {
					t.Fatal(err)
				}
			} else {
				want += fmt.Sprintf("MK_worker_secret_%d\n", os.Getpid())
			}
			w.attempt(t, &agentGitController{}, host, sandboxTestJob, "copy")
			copies, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "factory/rest-server/*/threads", sandboxTestJob, "worktree/copy.txt"))
			if len(copies) != 1 {
				t.Errorf("%s confined=%t: the agent did not run", adapter, confined)
				continue
			}
			if data, _ := os.ReadFile(copies[0]); string(data) != want {
				t.Errorf("%s confined=%t: the agent copied %q, want %q", adapter, confined, data, want)
			}
		}
	}
}

func installChangedCheck(t *testing.T, dir string) {
	t.Helper()
	for _, file := range []string{"Makefile", "cmd/test-changed/main.go", ".github/workflows/classify-ci-changes.sh"} {
		data, err := os.ReadFile(filepath.Join("../../..", file))
		if err != nil {
			t.Fatal(err)
		}
		writeProjectFiles(t, dir, map[string]string{file: string(data)})
	}
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.org/test\n\ngo 1.24\n", 0600)
	testGit(t, dir, "add", ".")
	testGit(t, dir, "commit", "-m", "fixture")
}

func TestWorkerSkippedChecks(t *testing.T) {
	dir := t.TempDir()
	initE2ERepository(t, dir)
	installChangedCheck(t, dir)
	mustWrite(t, filepath.Join(dir, "README.md"), "updated", 0600)
	checks := [][]string{{"sh", "-c", "echo Nothing; mkdir \"$FACTORY_CHECK_SKIPPED\""}, {"make", "test-changed"}, {"true"}}
	evidence, err := runRemoteChecks(t.Context(), dir, checks)
	got := evidence.Checks
	if err != nil || !restjobs.ValidVerificationChecks(got) || got[0].Outcome != restjobs.VerificationNotCompleted || got[0].Output != "Nothing" || got[1].Outcome != restjobs.VerificationNotCompleted || !strings.Contains(got[1].Output, "No tests were run: no matching") || got[2].Outcome != restjobs.VerificationPassed {
		t.Errorf("skipped checks: %+v, %v", got, err)
	}
	if state, _ := restjobs.ThreadCheck([]restjobs.Snapshot{{Status: restjobs.StatusSucceeded, Verification: &evidence}}, restjobs.ThreadStatusDone); state != restjobs.ThreadCheckNotChecked {
		t.Errorf("state = %s", state)
	}
	bad, err := runRemoteChecks(t.Context(), dir, [][]string{{"sh", "-c", "echo Nothing; exit 2"}})
	if err != errCheckNotPassed || bad.Checks[0].Outcome != restjobs.VerificationFailed {
		t.Errorf("ordinary failure: %+v %v", bad, err)
	}
}

func TestWorkerChangeList(t *testing.T) {
	for _, mode := range []string{"process", "host"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			var host *hostsandbox.Sandbox
			if mode == "host" {
				host = requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir()})
			}
			dir := t.TempDir()
			initE2ERepository(t, dir)
			name := mode + " " + strings.Repeat("x", 150)
			mustWrite(t, filepath.Join(dir, name), "new", 0600)
			testGit(t, dir, "rm", "README.md")
			script := `case "$FACTORY_CHANGED_FILES" in ""|"$PWD"/*) exit 1;; esac
 printf 'README.md\0%s\0' "$1" | cmp - "$FACTORY_CHANGED_FILES"`
			if host != nil {
				script = "test ! -e .git/HEAD || exit 1\n" + script
			}
			for _, advisory := range []bool{false, true} {
				plan := configuredCheckPlan([][]string{{"sh", "-c", `: > "$FACTORY_CHANGED_FILES"`}, {"sh", "-c", script, "sh", name}})
				plan.checks[0].Advisory, plan.checks[1].Advisory = advisory, advisory
				evidence, err := runRemoteCheckPlanIn(t.Context(), host, dir, plan, t.TempDir())
				if err != nil || evidence.Checks[1].Outcome != restjobs.VerificationPassed {
					t.Errorf("advisory %v: %+v %v", advisory, evidence.Checks, err)
				}
			}
		})
	}
}

// Checks may write their caches, so what one project's checks leave there must not reach another project's checks.
func TestHostSandboxedChecksKeepTheirCachesPerProject(t *testing.T) {
	w := newMarkerWorker(t, "pi")
	host := requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir()})
	w.config.VerificationChecks = nil
	for alias, root := range w.config.Repositories {
		mustWrite(t, filepath.Join(root, "Makefile"), "test:\n\t@echo the tests of "+alias+"\n\ttest ! -e $$XDG_CACHE_HOME/seen\n\techo "+alias+" > $$XDG_CACHE_HOME/seen\n", 0o600)
		if alias == "other" {
			initE2ERepository(t, root)
		}
		testGit(t, root, "add", "Makefile")
		testGit(t, root, "-c", "user.name=B", "-c", "user.email=b@example.invalid", "commit", "-qm", "check")
	}
	w.config.HarnessProfiles["agent"] = restserver.RemoteHarnessConfig{Adapter: "pi", Executable: w.config.HarnessProfiles["agent"].Executable, Repositories: []string{"widget", "other"}}
	for _, run := range []struct {
		alias, job string
		want       string
	}{
		{"widget", "00000000-0000-4000-8000-000000000031", restjobs.VerificationPassed},
		{"other", "00000000-0000-4000-8000-000000000032", restjobs.VerificationPassed},
		// The same project again finds its own cache.
		{"widget", "00000000-0000-4000-8000-000000000033", restjobs.VerificationFailed},
	} {
		w.alias = run.alias
		checks := w.run(t, host, run.job, "leave a note").finished.Evidence.Checks
		if len(checks) != 1 || checks[0].Outcome != run.want || !strings.Contains(checks[0].Output, "the tests of "+run.alias) {
			t.Errorf("%s: checks %+v, want %s and what it printed", run.alias, checks, run.want)
		}
	}
}

// A Thread reply has no worktree, only a scratch folder, and the sandbox needs a state folder for every agent.
func TestHostSandboxedAgentsAnswerAThreadReply(t *testing.T) {
	requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir()})
	for _, adapter := range []string{"claude", "pi"} {
		t.Run(adapter, func(t *testing.T) {
			w := newMarkerWorker(t, adapter)
			host, err := openHostSandbox(context.Background(), w.config)
			if err != nil {
				t.Fatal(err)
			}
			script := "#!/bin/sh\nreply=$(cat; cat '" + w.config.SharedSecretFile + "' 2>/dev/null)\n"
			if adapter == "claude" {
				script += `printf '{"type":"result","result":"%s"}' "$reply"`
			} else {
				script += `echo "$reply"`
			}
			mustWrite(t, w.config.HarnessProfiles["agent"].Executable, script+"\n", 0o700)
			w.reply = true
			if reply := w.run(t, host, sandboxTestJob, "just answer").finished.Evidence.Reply; reply != "just answer" {
				t.Errorf("reply = %q", reply)
			}
		})
	}
}

// A profile without an adapter has no confined way to run, so its job must fail and its program must not start.
func TestHostSandboxRunsNoAgentWithoutAnAdapter(t *testing.T) {
	w := newMarkerWorker(t, "")
	host := requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir()})
	ran := filepath.Join(w.root, "ran")
	profile := w.config.HarnessProfiles["agent"]
	profile.Args = []string{"{task}", "{system_prompt}"}
	w.config.HarnessProfiles["agent"] = profile
	mustWrite(t, profile.Executable, "#!/bin/sh\ntouch '"+ran+"'\n", 0o700)
	controller := &agentGitController{}
	w.attempt(t, controller, host, sandboxTestJob, "do work")
	if _, err := os.Stat(ran); err == nil || controller.finished.Status != restjobs.StatusFailed {
		t.Errorf("the agent ran: %v; finished %s", err == nil, controller.finishBody)
	}
	// The same job without the host sandbox does run the program.
	w.attempt(t, controller, nil, "00000000-0000-4000-8000-0000000000ab", "do work")
	if _, err := os.Stat(ran); err != nil {
		t.Errorf("the control did not run the agent: %v; %s", err, controller.finishBody)
	}
}

// When the operator asks for the sandbox and it cannot run, the Worker stops before it takes work.
func TestWorkerRefusesToStartWithoutItsHostSandbox(t *testing.T) {
	w := newMarkerWorker(t, "pi")
	w.config.Provider = restserver.ProviderConfig{}
	t.Setenv("PATH", t.TempDir())
	err := CheckRemoteWorker(context.Background(), w.config)
	if err == nil || !strings.Contains(err.Error(), "host sandbox is not ready: ") || !strings.Contains(err.Error(), "install the bubblewrap package") {
		t.Fatalf("CheckRemoteWorker() = %v, want an error that names the missing package", err)
	}
}

// Nothing can hide a file beside the agent program for good, so the Worker must say so before it takes work.
func TestWorkerRefusesToStartWithASecretBesideItsAgent(t *testing.T) {
	requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir()})
	w := newMarkerWorker(t, "pi")
	w.config.Provider = restserver.ProviderConfig{}
	w.config.SharedSecretFile = filepath.Join(w.root, "app/secret")
	mustWrite(t, w.config.SharedSecretFile, "made-up\n", 0o600)
	err := CheckRemoteWorker(context.Background(), w.config)
	if err == nil || !strings.Contains(err.Error(), w.config.SharedSecretFile) || !strings.Contains(err.Error(), "move it to a folder of its own") {
		t.Fatalf("CheckRemoteWorker() = %v, want an error that says to move the secret", err)
	}
}

func TestAgentStateDirStaysInTheThreadState(t *testing.T) {
	state, outside := t.TempDir(), t.TempDir()
	if err := makeAgentStateDir(state, "pi"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(state, "agents", "claude")); err != nil {
		t.Fatal(err)
	}
	if err := makeAgentStateDir(state, "claude"); err == nil {
		t.Error("a link out of the Thread state was accepted")
	}
	if err := os.RemoveAll(filepath.Join(state, "agents")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(state, "agents")); err != nil {
		t.Fatal(err)
	}
	if err := makeAgentStateDir(state, "codex"); err == nil {
		t.Error("a link in place of the agents folder was accepted")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Errorf("the Worker wrote outside the Thread state: %v", entries)
	}
}

// A host-sandboxed Claude Code cannot use a sign-in file, so a Worker that has only that file is not ready, and the log
// says what to do about it.
func TestHostSandboxedClaudeSaysHowToSignIn(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, ".credentials.json"), `{"claudeAiOauth":{"accessToken":"made-up"}}`, 0o600)
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	host := &hostsandbox.Sandbox{}
	if !(nativeHarness{adapter: "claude"}).credentialsReady() {
		t.Error("the sign-in file does not count without the sandbox")
	}
	if (nativeHarness{adapter: "claude", host: host}).credentialsReady() {
		t.Error("the sign-in file counts in the sandbox")
	}
	var output strings.Builder
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	client := &remoteWorkerClient{requireCredentials: true, host: host, harnessRuns: newHarnessRuns(map[string]nativeHarness{"claude": {executable: "/bin/sh", adapter: "claude", host: host}})}
	client.applyAgentReplyLocked(restapi.WorkerHarnessReply{Agents: map[string]restapi.WorkerAgentReply{"claude": {HarnessSettings: restapi.HarnessSettings{Provider: "anthropic", Model: "some-model"}}}})
	client.validateRun(context.Background(), "claude")
	if reason := client.harnessRuns["claude"].reason; reason != harness.ReasonCredentialsUnavailable {
		t.Errorf("reason = %q", reason)
	}
	for _, want := range []string{"API key saved in Factory under Users > Agents", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("log %q does not name %s", output.String(), want)
		}
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "made-up")
	if !(nativeHarness{adapter: "claude", host: host}).credentialsReady() {
		t.Error("a token in the Worker's environment does not count in the sandbox")
	}
}
