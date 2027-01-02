package runtime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	"github.com/leehosanganson/factory/internal/sandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/workers"
)

const (
	checkSandboxTimeout = time.Minute
	checkVersionOutput  = 4 << 10
)

// checkVersionTimeout is how long a program may take to say its version. Tests shorten it.
var checkVersionTimeout = 10 * time.Second

// States of a CheckPoint. A problem stops the Worker, or a part that it is set up to have. A warning does not.
const (
	CheckOK      = "ok"
	CheckWarning = "warning"
	CheckProblem = "problem"
)

// CheckPoint is one thing that a check looked at. Its words are fixed: they never hold what a program or a file said.
type CheckPoint struct {
	Part  string `json:"part"`
	Name  string `json:"name"`
	State string `json:"state"`
	Words string `json:"words"`
	// Found and Required are versions.
	Found    string `json:"found,omitempty"`
	Required string `json:"required,omitempty"`
	// Fix is the one step that helps.
	Fix string `json:"fix,omitempty"`
}

// WorkerCheck is what a check found.
type WorkerCheck struct {
	Profile string   `json:"profile"`
	Version string   `json:"version"`
	Roles   []string `json:"roles"`
	Skills  []string `json:"skills"`
	// Works says that it can take work. It is ready only when it also has a sandbox.
	Works   bool `json:"works"`
	Sandbox bool `json:"sandbox"`
	// Agents can take work.
	Agents []string     `json:"agents"`
	Points []CheckPoint `json:"points"`
}

// WorkerCheckInput is where a check looks.
type WorkerCheckInput struct {
	// Config is nil when it is missing, or when Invalid says that it cannot be used.
	Config  *restserver.RemoteWorkerConfig
	Invalid bool
	// Image says that this runs inside an image of Factory.
	Image bool
	// System is the name of the operating system, as Go has it. Empty is this one.
	System string
	// HostSandbox tries the host sandbox. Nil is the same try as at the start of a Worker.
	HostSandbox func(context.Context, restserver.RemoteWorkerConfig) error
}

// CheckWorker looks at everything that a Worker needs, without its lock, and changes nothing.
func CheckWorker(ctx context.Context, in WorkerCheckInput) (WorkerCheck, error) {
	if in.System == "" {
		in.System = goruntime.GOOS
	}
	if in.HostSandbox == nil {
		in.HostSandbox = CheckHostSandbox
	}
	c := workerChecker{in: in, result: WorkerCheck{Agents: []string{}}}
	if in.Config != nil {
		c.config = *in.Config
	} else {
		c.config = likelyConfig(in)
	}
	c.docker = c.config.Sandbox != nil && c.config.Sandbox.Enabled
	c.host = c.config.HostSandbox != nil && c.config.HostSandbox.Enabled
	var err error
	if c.profile, err = workers.Load(profileFolder(in, c.docker)); err != nil {
		return WorkerCheck{}, err
	}
	c.result.Profile, c.result.Version, c.result.Roles, c.result.Skills = c.profile.Name, c.profile.Version, c.profile.Roles, c.profile.Skills

	c.checkConfig()
	c.checkPrograms()
	able := c.checkAgents(ctx)
	c.checkSandbox(ctx)
	able = c.checkSignIn(able)
	c.checkCapabilities(ctx)
	if len(able) == 0 && len(c.config.HarnessProfiles) > 0 {
		c.add(CheckPoint{Part: "agents", Name: "All agents", State: CheckProblem, Words: "none can take work", Fix: "Correct one of the agents above."})
	}
	c.result.Works = !slices.ContainsFunc(c.result.Points, func(p CheckPoint) bool { return p.State == CheckProblem })
	c.result.Sandbox = c.docker || c.host
	if c.result.Works {
		c.result.Agents = able
	}
	return c.result, nil
}

// profileFolder says which of the described Workers this is.
func profileFolder(in WorkerCheckInput, docker bool) string {
	switch {
	case in.Image && docker:
		return "standard"
	case in.Image:
		return "kubernetes"
	case in.System == "darwin":
		return "mac"
	}
	return "linux"
}

// likelyConfig is what factory worker join would choose here: the agents on PATH, in the host sandbox on Linux.
func likelyConfig(in WorkerCheckInput) restserver.RemoteWorkerConfig {
	config := restserver.RemoteWorkerConfig{HarnessProfiles: map[string]restserver.RemoteHarnessConfig{}, RequireCredentials: true}
	if in.System == "linux" && !in.Image {
		config.HostSandbox = &restserver.RemoteHostSandboxConfig{Enabled: true}
	}
	for _, agent := range workers.Agents {
		if agent.Command == "gemini" && config.HostSandbox != nil {
			continue // It cannot run there.
		}
		if path, err := exec.LookPath(agent.Command); err == nil {
			config.HarnessProfiles[agent.Command] = restserver.RemoteHarnessConfig{Adapter: agent.Command, Executable: path}
		}
	}
	return config
}

type workerChecker struct {
	in           WorkerCheckInput
	config       restserver.RemoteWorkerConfig
	docker, host bool
	profile      workers.Description
	result       WorkerCheck
}

func (c *workerChecker) add(point CheckPoint) { c.result.Points = append(c.result.Points, point) }

func (c *workerChecker) checkConfig() {
	point := CheckPoint{Part: "setup", Name: "Configuration", State: CheckProblem}
	switch {
	case c.in.Invalid:
		point.Words, point.Fix = "cannot be read, or has a mistake", "Run factory worker remote --config <file> --check. It names the first mistake."
	case c.in.Config == nil:
		point.Words, point.Fix = "not found", "Connect this computer: factory worker join <address>. For a file in another place, add --config <file>."
		if c.in.Image {
			point.Fix = "Mount it at /etc/factory/remote-worker.json."
		}
	default:
		point.State, point.Words = CheckOK, "found"
	}
	c.add(point)
	if c.in.Config == nil {
		return
	}
	point = CheckPoint{Part: "setup", Name: "Key for the server", State: CheckOK, Words: "found"}
	if _, err := restserver.LoadRemoteWorkerSecret(c.config.SharedSecretFile); err != nil {
		point.State, point.Words, point.Fix = CheckProblem, "cannot be read", "Correct the file that shared_secret_file names, or connect this computer again: factory worker join <address>."
	}
	c.add(point)
}

func (c *workerChecker) checkPrograms() {
	tools := slices.Clone(c.profile.Tools)
	for _, image := range c.profile.Images {
		if image.Name == "factory-worker" {
			tools = slices.Sorted(maps.Keys(image.Tools))
		}
	}
	// Only the Docker sandbox uses it.
	tools = slices.DeleteFunc(tools, func(tool string) bool { return tool == "docker-cli" })
	if c.docker {
		tools = append(tools, "docker-cli")
	}
	for _, tool := range tools {
		program := workers.ToolCommand(tool)
		point := CheckPoint{Part: "programs", Name: program, State: CheckOK, Words: "found"}
		if tool == "docker-cli" && c.config.Sandbox.DockerBinary != "" {
			program = c.config.Sandbox.DockerBinary
		}
		if _, err := exec.LookPath(program); err != nil {
			point.State, point.Words, point.Fix = CheckProblem, "not found", "Install "+point.Name+", and put it on PATH."
			if c.in.Image {
				point.Fix = "Start the Worker from an image of Factory that has it."
			}
		}
		c.add(point)
	}
}

// checkedAgent is one agent of the configuration. Several profiles can use the same program.
type checkedAgent struct {
	name   string
	native nativeHarness
}

// agents lists each program once, in the order of the names.
func (c *workerChecker) agents() []checkedAgent {
	var list []checkedAgent
	seen := map[[2]string]bool{}
	for _, profile := range slices.Sorted(maps.Keys(c.config.HarnessProfiles)) {
		setup := c.config.HarnessProfiles[profile]
		key := [2]string{setup.Adapter, setup.Executable}
		if seen[key] {
			continue
		}
		seen[key] = true
		name := profile
		if isNativeAdapter(setup.Adapter) {
			name = nativeHarness{adapter: setup.Adapter}.name()
			if slices.ContainsFunc(list, func(a checkedAgent) bool { return a.name == name }) {
				name += " (" + profile + ")"
			}
		}
		native := nativeHarness{adapter: setup.Adapter, executable: setup.Executable}
		if c.host {
			native.host = &hostsandbox.Sandbox{}
		}
		if c.docker {
			native.sandbox = &sandboxExecutor{}
			if login, ok := c.config.Sandbox.Logins[setup.Adapter]; ok {
				native.sandbox.logins = map[string][]string{setup.Adapter: login.Env}
			}
		}
		list = append(list, checkedAgent{name, native})
	}
	return list
}

// checkAgents returns the agents whose program works.
func (c *workerChecker) checkAgents(ctx context.Context) []string {
	able := []string{}
	agents := c.agents()
	if len(agents) == 0 {
		c.add(CheckPoint{Part: "agents", Name: "Agents", State: CheckProblem, Words: "none found", Fix: "Install Claude Code, Codex, OpenCode or Pi, and put it on PATH."})
	}
	for _, agent := range agents {
		point := c.checkAgent(ctx, agent)
		if point.State != CheckProblem {
			able = append(able, agent.name)
		}
		c.add(point)
	}
	return able
}

func (c *workerChecker) checkAgent(ctx context.Context, agent checkedAgent) CheckPoint {
	point := CheckPoint{Part: "agents", Name: agent.name, State: CheckOK}
	if c.docker {
		point.Words = "in the image of the sandbox. Its version is not checked here"
		return point
	}
	path, err := exec.LookPath(agent.native.executable)
	if err != nil {
		point.State, point.Words, point.Fix = CheckProblem, "not found", "Install "+agent.name+", or correct its path in the configuration."
		return point
	}
	if !isNativeAdapter(agent.native.adapter) {
		point.Words = "found. Factory does not know its version"
		return point
	}
	public := agent.native.name()
	point.Required = c.profile.Lowest(public)
	output, err := programVersion(ctx, path)
	if errors.Is(err, errNoAnswer) {
		point.State, point.Words, point.Fix = CheckProblem, "does not start, or does not answer", "Run it yourself with --version. Install it again if that fails."
		return point
	}
	if err == nil {
		point.Found = workers.ParseVersion(output)
	}
	update := "Update " + public + "."
	if c.in.Image {
		update = "Update the image of the Worker."
	}
	switch {
	case point.Found == "":
		point.State, point.Words, point.Fix = CheckWarning, fmt.Sprintf("its version cannot be read. Factory needs %s or later", point.Required), "Run it yourself with --version and compare."
	case workers.Older(point.Found, point.Required):
		point.State, point.Words, point.Fix = CheckWarning, fmt.Sprintf("version %s is too old. Factory needs %s or later, and a later release will not use this one", point.Found, point.Required), update
	default:
		point.Words = fmt.Sprintf("version %s. Factory needs %s or later", point.Found, point.Required)
	}
	return point
}

// errNoAnswer says that a program could not start or did not end in time.
var errNoAnswer = errors.New("the program gives no answer")

// programVersion runs path --version in an empty home folder, with no key in its environment. The caller must not show
// what it returns.
func programVersion(ctx context.Context, path string) (string, error) {
	folder, err := os.MkdirTemp("", "factory-worker-check-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(folder)
	path, err = filepath.Abs(path)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, checkVersionTimeout)
	defer cancel()
	output := harness.BoundedCapture{Max: checkVersionOutput}
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Dir, cmd.Stdout, cmd.WaitDelay = folder, &output, time.Second
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "NO_COLOR=1", "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "OPENCODE_DISABLE_AUTOUPDATE=1", "PI_OFFLINE=1"}
	for _, name := range []string{"HOME", "TMPDIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		cmd.Env = append(cmd.Env, name+"="+folder)
	}
	// Its own group, so that nothing it started stays.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stop := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = stop
	if err := cmd.Start(); err != nil {
		return "", errNoAnswer
	}
	err = cmd.Wait()
	_ = stop()
	if ctx.Err() != nil {
		return "", errNoAnswer
	}
	return output.String(), err
}

func (c *workerChecker) checkSandbox(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, checkSandboxTimeout)
	defer cancel()
	point := CheckPoint{Part: "sandbox", Name: "Sandbox", State: CheckOK}
	switch {
	case c.docker:
		point.Words = "ready. Each job gets its own container"
		if _, _, _, err := preflightRemoteSandbox(ctx, c.config, true); err != nil {
			point.State = CheckProblem
			point.Words, point.Fix = dockerSandboxProblem(err)
		}
	case c.host:
		point.Words = "ready. bubblewrap keeps each job apart"
		if err := c.in.HostSandbox(ctx, c.config); err != nil {
			point.State = CheckProblem
			point.Words, point.Fix = hostSandboxProblem(c.in.System)
		}
	default:
		point.State = CheckWarning
		point.Words = "works without a sandbox. Agents can read and change everything that this account can, and personal skills and settings load"
		point.Fix = "Use an account only for the Worker."
		if c.in.Image {
			point.Fix = "Give this Worker only projects and people you trust."
		} else if c.in.System == "linux" {
			point.Fix = `Follow "Turn on the host sandbox" in docs/guides/host-sandbox.md.`
		}
	}
	c.add(point)
}

// hostSandboxProblem looks for the cause itself, because the error can hold what a program printed.
func hostSandboxProblem(system string) (words, fix string) {
	if system != "linux" {
		return "not ready. The host sandbox needs Linux", "Use a Linux computer for this Worker."
	}
	if os.Geteuid() == 0 {
		return "not ready. It does not run as root", "Run the Worker as an ordinary user."
	}
	if _, err := exec.LookPath("bwrap"); err != nil {
		return "not ready. bubblewrap is not found", "Install bubblewrap, and put bwrap on PATH."
	}
	return "not ready. It cannot start on this computer", `Follow "Turn on the host sandbox" in docs/guides/host-sandbox.md.`
}

func dockerSandboxProblem(err error) (words, fix string) {
	check := ""
	if problem, ok := errors.AsType[*sandbox.PreflightError](err); ok {
		check = problem.Check
	}
	switch check {
	case "docker":
		return "not ready. Docker does not answer", "Start Docker, and let the Worker's user reach it."
	case "seccomp":
		return "not ready. Docker runs without seccomp", "Turn on the seccomp profile of Docker."
	case "runtime":
		return "not ready. Docker does not have the runtime that the configuration asks for", "Install gVisor, or correct runtime in the configuration."
	case "image":
		return "not ready. Docker does not have the pinned image", "Start the Worker again. It gets a published image by itself."
	case "gateway":
		return "not ready. The model gateway does not answer", "Start the gateway, and compare its address and secret with the configuration."
	}
	return "not ready. Its settings have a mistake", "Correct sandbox in the configuration. See docs/reference/docker-sandbox.md."
}

// checkSignIn returns the agents of able that can also sign in, as far as this computer knows. A key that an admin saved
// in Factory is not visible here, so a login that is missing here is only a warning.
func (c *workerChecker) checkSignIn(able []string) []string {
	left := []string{}
	for _, agent := range c.agents() {
		point := CheckPoint{Part: "sign-in", Name: agent.name, State: CheckOK, Words: "has a login on this computer"}
		can := true
		switch {
		case !isNativeAdapter(agent.native.adapter):
			point.State, point.Words, point.Fix = CheckWarning, "Factory cannot check its login", "Start it yourself once and look."
		case agent.native.credentialsReady():
		case agent.native.hasOperatorLogin():
			can = false
			point.State, point.Words, point.Fix = CheckWarning, "its login is missing, so it gets no work", "Give the Worker the variables of the login. See docs/guides/sandbox-login.md."
		case c.docker:
			point.Words = "uses a key from Factory. Look at it under Users > Agents"
		case len(agent.native.apiKeyProviders()) > 0:
			point.State, point.Words, point.Fix = CheckWarning, "no login on this computer, so it needs a key from Factory", "Save a key in Factory under Users > Agents, if it has none."
		default:
			can = !c.config.RequireHarnessCredentials()
			point.State, point.Words, point.Fix = CheckWarning, "no login on this computer, so it cannot work yet", "Run pi and then /login on this computer."
		}
		c.add(point)
		if can && slices.Contains(able, agent.name) {
			left = append(left, agent.name)
		}
	}
	return left
}

func (c *workerChecker) checkCapabilities(ctx context.Context) {
	seen := map[string]bool{}
	harnesses := configuredNativeHarnesses(c.config)
	for _, name := range sortedNativeNames(harnesses) {
		native := harnesses[name]
		if c.host {
			native.host = &hostsandbox.Sandbox{}
		}
		if c.docker {
			native.sandbox = &sandboxExecutor{}
		}
		for _, item := range native.capabilities(ctx) {
			point := CheckPoint{Part: "capabilities", Name: item.Label, State: CheckOK, Words: "the configuration promises it. This cannot be checked here"}
			switch item.State {
			case "available":
				point.Words = "found"
			case "missing":
				point.State, point.Words, point.Fix = CheckWarning, "the configuration promises it, and it is not here", "Install it, or remove it from capabilities in the configuration."
			}
			if key := strings.Join([]string{item.Kind, item.Label, item.State}, "\n"); !seen[key] {
				seen[key] = true
				c.add(point)
			}
		}
	}
}
