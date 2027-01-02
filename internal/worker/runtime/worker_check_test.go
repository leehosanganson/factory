package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/hostsandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// checkFixture is a computer with an empty home folder and a PATH that has only stand-ins.
type checkFixture struct {
	bin, home string
	config    restserver.RemoteWorkerConfig
	in        WorkerCheckInput
}

func newCheckFixture(t *testing.T) *checkFixture {
	t.Helper()
	root := t.TempDir()
	f := &checkFixture{bin: filepath.Join(root, "bin"), home: filepath.Join(root, "home")}
	for _, folder := range []string{f.bin, f.home} {
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range map[string]string{"PATH": f.bin, "HOME": f.home, "XDG_STATE_HOME": filepath.Join(f.home, "state"), "CLAUDE_CONFIG_DIR": filepath.Join(f.home, ".claude"), "PI_CODING_AGENT_DIR": filepath.Join(f.home, ".pi/agent"),
		"ANTHROPIC_API_KEY": "", "CLAUDE_CODE_OAUTH_TOKEN": "", "CODEX_API_KEY": "", "OPENAI_API_KEY": "", "GEMINI_API_KEY": ""} {
		t.Setenv(name, value)
	}
	f.program(t, "bash", "exit 1")
	f.program(t, "git", "exit 1")
	f.program(t, "claude", "echo '2.1.358 (Claude Code)'")
	f.program(t, "codex", "echo 'codex-cli 0.180.0'")
	secret := filepath.Join(root, "secret")
	if err := os.WriteFile(secret, []byte(strings.Repeat("s", 40)), 0o600); err != nil {
		t.Fatal(err)
	}
	f.config = restserver.RemoteWorkerConfig{SharedSecretFile: secret, RequireCredentials: true, WorkerID: "computer", HostSandbox: &restserver.RemoteHostSandboxConfig{Enabled: true}, HarnessProfiles: map[string]restserver.RemoteHarnessConfig{
		"claude": {Adapter: "claude", Executable: "claude"}, "codex": {Adapter: "codex", Executable: "codex"},
	}}
	f.in = WorkerCheckInput{Config: &f.config, System: "linux", HostSandbox: openedSandbox}
	return f
}

func (f *checkFixture) program(t *testing.T, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (f *checkFixture) remove(t *testing.T, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(f.bin, name)); err != nil {
		t.Fatal(err)
	}
}

func (f *checkFixture) check(t *testing.T) WorkerCheck {
	t.Helper()
	result, err := CheckWorker(t.Context(), f.in)
	if err != nil {
		t.Fatal(err)
	}
	for _, point := range result.Points {
		if (point.State == CheckOK) != (point.Fix == "") {
			t.Errorf("%s has state %s and fix %q", point.Name, point.State, point.Fix)
		}
		if point.Part == "sandbox" && point.State == CheckProblem && strings.Contains(strings.ToLower(point.Fix), "without") {
			t.Errorf("advice to work without a sandbox: %q", point.Fix)
		}
	}
	return result
}

func pointOf(t *testing.T, result WorkerCheck, part, name string) CheckPoint {
	t.Helper()
	for _, point := range result.Points {
		if point.Part == part && point.Name == name {
			return point
		}
	}
	t.Fatalf("no point %s %s in %+v", part, name, result.Points)
	return CheckPoint{}
}

func TestWorkerCheckNamesEachProblem(t *testing.T) {
	for name, test := range map[string]struct {
		change     func(*testing.T, *checkFixture)
		part, name string
		state      string
		words, fix string
		ready      bool
	}{
		"all is well":       {func(*testing.T, *checkFixture) {}, "sandbox", "Sandbox", CheckOK, "ready", "", true},
		"no config":         {func(_ *testing.T, f *checkFixture) { f.in.Config = nil }, "setup", "Configuration", CheckProblem, "not found", "factory worker join", false},
		"bad config":        {func(_ *testing.T, f *checkFixture) { f.in.Config, f.in.Invalid = nil, true }, "setup", "Configuration", CheckProblem, "has a mistake", "--check", false},
		"no key":            {func(_ *testing.T, f *checkFixture) { f.config.SharedSecretFile += "-gone" }, "setup", "Key for the server", CheckProblem, "cannot be read", "shared_secret_file", false},
		"no git":            {func(t *testing.T, f *checkFixture) { f.remove(t, "git") }, "programs", "git", CheckProblem, "not found", "Install git", false},
		"agent gone":        {func(t *testing.T, f *checkFixture) { f.remove(t, "codex") }, "agents", "Codex", CheckProblem, "not found", "Install it", false},
		"agent broken":      {func(t *testing.T, f *checkFixture) { f.program(t, "codex", "echo 'needs 9.9.9'; exit 3") }, "agents", "Codex", CheckWarning, "cannot be read", "--version", true},
		"no version":        {func(t *testing.T, f *checkFixture) { f.program(t, "codex", "echo hello") }, "agents", "Codex", CheckWarning, "cannot be read", "--version", true},
		"agent too old":     {func(t *testing.T, f *checkFixture) { f.program(t, "codex", "echo codex-cli 0.1.2") }, "agents", "Codex", CheckWarning, "version 0.1.2 is older than 0.175.0, the oldest that Factory was tried with", "a later release may not use it", true},
		"agent starts not":  {func(t *testing.T, f *checkFixture) { f.program(t, "codex", "exit 126") }, "agents", "Codex", CheckProblem, "does not start", "Install it again", false},
		"sandbox unready":   {func(_ *testing.T, f *checkFixture) { f.in.HostSandbox = failedSandbox }, "agents", "Codex", CheckWarning, "not checked, because the sandbox is not ready", "Repair the sandbox", false},
		"no keys for Codex": {func(_ *testing.T, f *checkFixture) { f.config.RequireCredentials = false }, "sign-in", "Codex", CheckWarning, "Keys from Factory are off", "Set CODEX_API_KEY", true},
		"agent newer":       {func(t *testing.T, f *checkFixture) { f.program(t, "codex", "echo codex-cli 9.1.2") }, "agents", "Codex", CheckOK, "version 9.1.2", "", true},
		"no agents":         {func(_ *testing.T, f *checkFixture) { f.config.HarnessProfiles = nil }, "agents", "Agents", CheckProblem, "none found", "Install", false},
		"sandbox fails":     {func(_ *testing.T, f *checkFixture) { f.in.HostSandbox = failedSandbox }, "sandbox", "Sandbox", CheckProblem, "not ready", "Install bubblewrap", false},
		"sandbox on a Mac":  {func(_ *testing.T, f *checkFixture) { f.in.System, f.in.HostSandbox = "darwin", failedSandbox }, "sandbox", "Sandbox", CheckProblem, "not ready", "Linux computer", false},
		"no sandbox":        {func(_ *testing.T, f *checkFixture) { f.config.HostSandbox = nil }, "sandbox", "Sandbox", CheckWarning, "works without a sandbox. Agents can read and change everything that this account can, and personal skills and settings load", "host sandbox", true},
		"no login":          {func(*testing.T, *checkFixture) {}, "sign-in", "Claude Code", CheckWarning, "needs a key from Factory", "Users > Agents", true},
		"login":             {func(t *testing.T, _ *checkFixture) { t.Setenv("CODEX_API_KEY", "fake") }, "sign-in", "Codex", CheckOK, "has a login", "", true},
		"missing promise":   {promise("missing-tool"), "capabilities", "Cats (codex, cats)", CheckWarning, "not here", "Install it", true},
		"kept promise":      {promise("git"), "capabilities", "Cats (codex, cats)", CheckOK, "found", "", true},
		"unchecked promise": {promise(""), "capabilities", "Cats (codex, cats)", CheckOK, "cannot be checked", "", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCheckFixture(t)
			test.change(t, f)
			result := f.check(t)
			point := pointOf(t, result, test.part, test.name)
			if point.State != test.state || !strings.Contains(point.Words, test.words) || !strings.Contains(point.Fix, test.fix) {
				t.Errorf("got %+v", point)
			}
			if result.Works != test.ready || result.Works != (len(result.Agents) > 0) {
				t.Errorf("ready = %v with the agents %v", result.Works, result.Agents)
			}
		})
	}
}

// openedSandbox stands for one that opened. A nil sandbox runs the program without one.
func openedSandbox(context.Context, restserver.RemoteWorkerConfig) (*hostsandbox.Sandbox, error) {
	return nil, nil
}

func failedSandbox(context.Context, restserver.RemoteWorkerConfig) (*hostsandbox.Sandbox, error) {
	return nil, errors.New("MK_sandbox, or turn host_sandbox off")
}

func promise(tool string) func(*testing.T, *checkFixture) {
	return func(_ *testing.T, f *checkFixture) {
		f.config.HostSandbox = nil
		declared := restserver.CapabilityDeclaration{ID: "cats", Kind: "tool", Label: "Cats", Check: "executable", Name: tool}
		if tool == "" {
			declared.Check = "declared"
		}
		f.config.HarnessProfiles["codex"] = restserver.RemoteHarnessConfig{Adapter: "codex", Executable: "codex", Capabilities: []restserver.CapabilityDeclaration{declared}}
	}
}

func TestWorkerCheckNamesAllProblemsAtOnce(t *testing.T) {
	f := newCheckFixture(t)
	f.remove(t, "git")
	f.remove(t, "claude")
	f.program(t, "codex", "echo codex-cli 0.1.2")
	f.in.HostSandbox = failedSandbox
	result := f.check(t)
	var problems []string
	for _, point := range result.Points {
		if point.State == CheckProblem {
			problems = append(problems, point.Name)
		}
	}
	if !slices.Equal(problems, []string{"git", "Sandbox", "Claude Code"}) || pointOf(t, result, "agents", "Codex").State != CheckWarning || result.Works {
		t.Errorf("problems = %v of %+v", problems, result)
	}

	f.program(t, "git", "")
	f.program(t, "claude", "echo '2.1.358 (Claude Code)'")
	f.in.HostSandbox = openedSandbox
	result = f.check(t)
	for _, name := range []string{"Claude Code", "Codex"} {
		if !slices.Contains(result.Agents, name) {
			t.Errorf("%s is not ready after the repair: %+v", name, result)
		}
	}
	if !result.Works {
		t.Errorf("not ready after the repair: %+v", result)
	}
}

func TestWorkerCheckWithoutALoginForPi(t *testing.T) {
	f := newCheckFixture(t)
	f.program(t, "pi", "echo 1.12.0")
	f.config.HarnessProfiles["pi"] = restserver.RemoteHarnessConfig{Adapter: "pi", Executable: "pi"}
	result := f.check(t)
	if !result.Works || !slices.Equal(result.Agents, []string{"Claude Code", "Codex"}) || !strings.Contains(pointOf(t, result, "sign-in", "Pi").Fix, "/login") {
		t.Errorf("got %+v", result)
	}
	delete(f.config.HarnessProfiles, "claude")
	delete(f.config.HarnessProfiles, "codex")
	if result = f.check(t); result.Works || pointOf(t, result, "agents", "All agents").State != CheckProblem {
		t.Errorf("ready with nothing that can take work: %+v", result)
	}
}

// A program that hangs must not hang the check, and neither it nor what it started may stay.
func TestWorkerCheckStopsAProgramThatHangs(t *testing.T) {
	f := newCheckFixture(t)
	before := checkVersionTimeout
	checkVersionTimeout = time.Second
	t.Cleanup(func() { checkVersionTimeout = before })
	t.Setenv("PATH", f.bin+":/run/current-system/sw/bin:/usr/bin:/bin")
	pid := filepath.Join(f.bin, "pid")
	f.program(t, "codex", "sleep 300 & echo $! >"+pid+"; wait")
	started := time.Now()
	point := pointOf(t, f.check(t), "agents", "Codex")
	if point.State != CheckProblem || !strings.Contains(point.Words, "does not answer") || time.Since(started) > 20*time.Second {
		t.Errorf("got %+v after %s", point, time.Since(started))
	}
	data, err := os.ReadFile(pid)
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		// The process that adopts it can take a moment.
		if state, err := os.ReadFile("/proc/" + strconv.Itoa(child) + "/stat"); errors.Is(syscall.Kill(child, 0), syscall.ESRCH) || err == nil && strings.Contains(string(state), ") Z ") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Error("what the program started still runs")
}

// A program gets no key and none of the person's settings, and cannot fill the memory.
func TestWorkerCheckGivesAProgramNothing(t *testing.T) {
	f := newCheckFixture(t)
	t.Setenv("CODEX_API_KEY", "fake-key")
	seen := filepath.Join(f.bin, "seen")
	f.program(t, "codex", `echo "key=$CODEX_API_KEY home=$HOME args=$*" >`+seen+`
echo codex-cli 9.9.9; i=0; while [ $i -lt 2000 ]; do echo xxxxxxxxxxxxxxxxxxxx; i=$((i+1)); done; echo codex-cli 0.180.0`)
	if point := pointOf(t, f.check(t), "agents", "Codex"); point.Found != "" || point.State != CheckWarning {
		t.Errorf("read a version from output that is cut off: %+v", point)
	}
	data, err := os.ReadFile(seen)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); !strings.Contains(got, "key= ") || strings.Contains(got, f.home) || !strings.Contains(got, "args=--version\n") {
		t.Errorf("the program saw %q", got)
	}
}

func TestWorkerCheckKnowsWhichWorkerItIs(t *testing.T) {
	docker := &restserver.RemoteSandboxConfig{Enabled: true}
	for want, in := range map[string]WorkerCheckInput{
		"Linux":             {System: "linux"},
		"Mac":               {System: "darwin"},
		"Linux with Docker": {System: "linux", Config: &restserver.RemoteWorkerConfig{Sandbox: docker}},
		"Kubernetes":        {System: "linux", Image: true},
		"Standard":          {System: "linux", Image: true, Config: &restserver.RemoteWorkerConfig{Sandbox: docker}},
	} {
		t.Run(want, func(t *testing.T) {
			f := newCheckFixture(t)
			in.HostSandbox = f.in.HostSandbox
			f.in = in
			result := f.check(t)
			if result.Profile != strings.TrimSuffix(want, " with Docker") || result.Version == "" || result.Skills == nil {
				t.Errorf("got %+v", result)
			}
			// An image that does not answer cannot be known to check.
			if steps := slices.Contains(result.Roles, "check"); steps != (want != "Standard" && want != "Linux with Docker") {
				t.Errorf("roles = %v", result.Roles)
			}
		})
	}
}

// The gateway and Docker are only asked: no image comes, and no network is made.
func TestWorkerCheckLooksAtTheDockerSandbox(t *testing.T) {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/health" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte("{}"))
	}))
	defer gateway.Close()
	f := newCheckFixture(t)
	f.in.Image = true
	image := "sha256:" + strings.Repeat("a", 64)
	f.config.HostSandbox = nil
	f.config.Limits.JobTimeout = "5m"
	f.config.Sandbox = &restserver.RemoteSandboxConfig{Enabled: true, Image: image, Runtime: "runc", Gateway: restserver.RemoteSandboxGateway{AdminURL: gateway.URL, AdminSecretFile: f.config.SharedSecretFile, URL: "http://gateway:8080", Container: "gateway"}}
	f.remove(t, "claude")
	f.remove(t, "codex")
	f.program(t, "node", "")
	calls := filepath.Join(f.bin, "calls")
	pools, steps := "", ""
	docker := func(present bool) {
		inspect := "echo " + image
		if !present {
			inspect = "echo MK_docker >&2; exit 1"
		}
		f.program(t, "docker", `echo "$1 $2" >>`+calls+`
case "$1" in
info) echo '{"OSType":"linux","SecurityOptions":["name=seccomp,profile=builtin"],"Runtimes":{"runc":{}},"DefaultRuntime":"runc"`+pools+`}' ;;
image) case "$*" in *factory.ticket-steps*) echo "`+steps+`" ;; *) `+inspect+` ;; esac ;;
esac`)
	}
	docker(true)
	result := f.check(t)
	if !result.Works || result.Profile != "Standard" || !slices.Equal(result.Agents, []string{"Claude Code", "Codex"}) || pointOf(t, result, "sandbox", "Sandbox").State != CheckOK {
		t.Errorf("got %+v", result)
	}
	if point := pointOf(t, result, "sandbox", "Sandbox"); !strings.Contains(point.Words, "is not tried here") {
		t.Errorf("says nothing about the network: %+v", point)
	}
	if point := pointOf(t, result, "sign-in", "Codex"); !strings.Contains(point.Words, "a key from Factory") {
		t.Errorf("got %+v", point)
	}
	f.config.RequireCredentials = false
	if point := pointOf(t, f.check(t), "sign-in", "Codex"); !strings.Contains(point.Words, "a key of the model gateway") {
		t.Errorf("got %+v", point)
	}
	f.config.Sandbox.Logins = map[string]restserver.RemoteSandboxLogin{"codex": {Env: []string{"CODEX_MISSING"}}}
	if result := f.check(t); !slices.Equal(result.Agents, []string{"Claude Code"}) {
		t.Errorf("an agent without its own login is ready: %+v", result)
	}
	pools = `,"DefaultAddressPools":[{"Base":"10.0.0.0/24","Size":26}]`
	docker(true)
	if point := pointOf(t, f.check(t), "sandbox", "Networks of Docker"); point.State != CheckWarning || !strings.Contains(point.Words, "about 4 are left") {
		t.Errorf("got %+v", point)
	}
	if result := f.check(t); slices.Contains(result.Roles, "check") || pointOf(t, result, "sandbox", "Build and check").State != CheckWarning {
		t.Errorf("an old image can check: %+v", result)
	}
	steps = "1"
	docker(true)
	if result := f.check(t); !slices.Contains(result.Roles, "check") {
		t.Errorf("a new image cannot check: %+v", result)
	}
	docker(false)
	if point := pointOf(t, f.check(t), "sandbox", "Sandbox"); point.State != CheckProblem || !strings.Contains(point.Words, "pinned image") || strings.Contains(point.Words, "MK_") || !strings.Contains(point.Fix, "make up") {
		t.Errorf("got %+v", point)
	}
	f.config.Sandbox.Image = "registry.test/agent@" + image
	if point := pointOf(t, f.check(t), "sandbox", "Sandbox"); !strings.Contains(point.Fix, "Start the Worker again") {
		t.Errorf("got %+v", point)
	}
	f.program(t, "docker", "echo MK_docker >&2; exit 1")
	if point := pointOf(t, f.check(t), "sandbox", "Sandbox"); point.State != CheckProblem || !strings.Contains(point.Words, "Docker does not answer") {
		t.Errorf("got %+v", point)
	}
	data, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if !slices.Contains([]string{"info --format={{json .}}", "image inspect", "network ls"}, call) {
			t.Errorf("the check ran docker %s", call)
		}
	}
}

// An agent never starts when the configuration asks for a sandbox and there is none.
func TestWorkerCheckStartsNoAgentWithoutItsSandbox(t *testing.T) {
	f := newCheckFixture(t)
	started := filepath.Join(f.bin, "started")
	f.program(t, "codex", "echo yes >"+started)
	f.in.HostSandbox = failedSandbox
	f.check(t)
	if _, err := os.Stat(started); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the agent ran outside the sandbox: %v", err)
	}
}

// The start of a Worker fails on each of these files, so the check does too, without showing what the error says.
func TestWorkerCheckReadsTheFilesOfTheStart(t *testing.T) {
	cert, key, _ := selfSignedClientFiles(t)
	_, otherKey, _ := selfSignedClientFiles(t)
	token := filepath.Join(filepath.Dir(cert), "token")
	if err := os.WriteFile(token, []byte("fake-token-0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		set   func(*restserver.RemoteWorkerConfig)
		point string
		ok    bool
	}{
		"server certificate":      {func(c *restserver.RemoteWorkerConfig) { c.ServerCertificateFile = cert }, "Certificate of the server", true},
		"server certificate gone": {func(c *restserver.RemoteWorkerConfig) { c.ServerCertificateFile = cert + "-gone" }, "Certificate of the server", false},
		"own certificate":         {func(c *restserver.RemoteWorkerConfig) { c.ClientCertFile, c.ClientKeyFile = cert, key }, "Certificate of this Worker", true},
		"key of another":          {func(c *restserver.RemoteWorkerConfig) { c.ClientCertFile, c.ClientKeyFile = cert, otherKey }, "Certificate of this Worker", false},
		"token":                   {func(c *restserver.RemoteWorkerConfig) { c.Provider.Backend, c.Provider.TokenFile = "github", token }, "Token for pull requests", true},
		"token gone": {func(c *restserver.RemoteWorkerConfig) {
			c.Provider.Backend, c.Provider.TokenFile = "github", token+"-gone"
		}, "Token for pull requests", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCheckFixture(t)
			test.set(&f.config)
			result := f.check(t)
			point := pointOf(t, result, "setup", test.point)
			if (point.State == CheckOK) != test.ok || result.Works != test.ok || strings.Contains(point.Words+point.Fix, filepath.Dir(cert)) {
				t.Errorf("works = %v with %+v", result.Works, point)
			}
		})
	}
}

// A Worker with a program that is no known agent looks at the login of Pi, and only when it has to.
func TestWorkerCheckWithAProgramOfYourOwn(t *testing.T) {
	f := newCheckFixture(t)
	f.config.HostSandbox = nil
	f.config.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{"own": {Executable: "codex"}}
	if result := f.check(t); result.Works || !strings.Contains(pointOf(t, result, "sign-in", "own").Words, "login of Pi") {
		t.Errorf("works without the login of Pi: %+v", result)
	}
	f.config.RequireCredentials = false
	if result := f.check(t); !result.Works {
		t.Errorf("asks for a login that the configuration does not ask for: %+v", result)
	}
	f.config.RequireCredentials = true
	folder := filepath.Join(f.home, ".pi", "agent")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "auth.json"), []byte(`{"provider":{"key":"fake"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if result := f.check(t); !result.Works {
		t.Errorf("does not work with the login of Pi: %+v", result)
	}
	// Pi itself looks only where this variable says.
	t.Setenv("PI_CODING_AGENT_DIR", "")
	if result := f.check(t); result.Works || !strings.Contains(pointOf(t, result, "sign-in", "own").Fix, "PI_CODING_AGENT_DIR") {
		t.Errorf("finds a login that the Worker does not: %+v", result)
	}
}

// Two agents of one program start it once, and each keeps its own promises.
func TestWorkerCheckKeepsTwoProfilesApart(t *testing.T) {
	f := newCheckFixture(t)
	f.config.HostSandbox = nil
	runs := filepath.Join(f.bin, "runs")
	f.program(t, "codex", "echo run >>"+runs+"; echo codex-cli 0.180.0")
	tool := func(id, name string) restserver.CapabilityDeclaration {
		return restserver.CapabilityDeclaration{ID: id, Kind: "tool", Label: "Database", Check: "executable", Name: name}
	}
	f.config.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{
		"first":  {Adapter: "codex", Executable: "codex", Capabilities: []restserver.CapabilityDeclaration{tool("sql", "git"), tool("mongo", "missing-a")}},
		"second": {Adapter: "codex", Executable: "codex", Capabilities: []restserver.CapabilityDeclaration{tool("sql", "missing-b")}},
	}
	result := f.check(t)
	for name, state := range map[string]string{"Database (first, sql)": CheckOK, "Database (first, mongo)": CheckWarning, "Database (second, sql)": CheckWarning} {
		if point := pointOf(t, result, "capabilities", name); point.State != state {
			t.Errorf("got %+v, want %s", point, state)
		}
	}
	if !slices.Equal(result.Agents, []string{"Codex (first)", "Codex (second)"}) {
		t.Errorf("agents = %v", result.Agents)
	}
	if data, err := os.ReadFile(runs); err != nil || string(data) != "run\n" {
		t.Errorf("the program ran %q, %v", data, err)
	}
}
