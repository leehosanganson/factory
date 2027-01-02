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
	docsLink            = "https://github.com/leehosanganson/factory/blob/main/docs/"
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
	// HostSandbox opens the host sandbox. Nil is the same try as at the start of a Worker.
	HostSandbox func(context.Context, restserver.RemoteWorkerConfig) (*hostsandbox.Sandbox, error)
}

// CheckWorker looks at everything that a Worker needs, without its lock, and changes nothing.
func CheckWorker(ctx context.Context, in WorkerCheckInput) (WorkerCheck, error) {
	if in.System == "" {
		in.System = goruntime.GOOS
	}
	if in.HostSandbox == nil {
		in.HostSandbox = openHostSandbox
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
	sandboxReady := c.checkSandbox(ctx) // First, because the agents start in it.
	agents := c.agents()
	c.checkAgents(ctx, agents, sandboxReady)
	c.checkSignIn(agents)
	c.checkCapabilities(ctx, agents)
	able := []string{}
	for _, agent := range agents {
		if agent.works && agent.signedIn {
			able = append(able, agent.name)
		}
	}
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
	sandbox      *hostsandbox.Sandbox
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
	// The same checks as at the start of the Worker. Their errors can hold a path, so they are not shown.
	_, serverErr := remoteWorkerTransport(restserver.RemoteWorkerConfig{ServerCertificateFile: c.config.ServerCertificateFile})
	_, clientErr := remoteWorkerTransport(restserver.RemoteWorkerConfig{ClientCertFile: c.config.ClientCertFile, ClientKeyFile: c.config.ClientKeyFile})
	_, providerErr := NewProviderPublisher(c.config.Provider)
	for _, file := range []struct {
		name, used, fix string
		err             error
	}{
		{"Certificate of the server", c.config.ServerCertificateFile, "Correct the file that server_certificate_file names.", serverErr},
		{"Certificate of this Worker", c.config.ClientCertFile, "Correct client_cert_file and client_key_file. They must belong together, and only this account may read the key.", clientErr},
		{"Token for pull requests", c.config.Provider.Backend, "Correct the files that token_file and ca_file under provider name.", providerErr},
	} {
		if file.used == "" {
			continue
		}
		point := CheckPoint{Part: "setup", Name: file.name, State: CheckOK, Words: "can be used"}
		if file.err != nil {
			point.State, point.Words, point.Fix = CheckProblem, "cannot be used", file.fix
		}
		c.add(point)
	}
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

// checkedAgent is one agent of the configuration.
type checkedAgent struct {
	profile, name string
	native        nativeHarness
	// works says that its program is here, and signedIn that nothing known here keeps it from work.
	works, signedIn bool
}

// agents lists the agents in the order of their profiles. A profile is named where several run the same agent.
func (c *workerChecker) agents() []*checkedAgent {
	var list []*checkedAgent
	count := map[string]int{}
	for _, profile := range slices.Sorted(maps.Keys(c.config.HarnessProfiles)) {
		setup := c.config.HarnessProfiles[profile]
		agent := &checkedAgent{profile: profile, name: profile, native: nativeHarness{adapter: setup.Adapter, executable: setup.Executable, declarations: setup.Capabilities}}
		if isNativeAdapter(setup.Adapter) {
			agent.name = agent.native.name()
			count[agent.name]++
		}
		if c.host {
			agent.native.host = &hostsandbox.Sandbox{}
		}
		if c.docker {
			agent.native.sandbox = &sandboxExecutor{}
			if login, ok := c.config.Sandbox.Logins[setup.Adapter]; ok {
				agent.native.sandbox.logins = map[string][]string{setup.Adapter: login.Env}
			}
		}
		list = append(list, agent)
	}
	for _, agent := range list {
		if count[agent.name] > 1 {
			agent.name += " (" + agent.profile + ")"
		}
	}
	return list
}

// checkAgents finds the program of each agent. Agents that share one start it only once.
func (c *workerChecker) checkAgents(ctx context.Context, agents []*checkedAgent, sandboxReady bool) {
	if len(agents) == 0 {
		c.add(CheckPoint{Part: "agents", Name: "Agents", State: CheckProblem, Words: "none found", Fix: "Install Claude Code, Codex, OpenCode or Pi, and put it on PATH."})
	}
	seen := map[[2]string]CheckPoint{}
	for _, agent := range agents {
		key := [2]string{agent.native.adapter, agent.native.executable}
		point, ok := seen[key]
		if !ok {
			point = c.checkAgent(ctx, agent.native, sandboxReady)
			seen[key] = point
		}
		point.Name, agent.works = agent.name, point.State != CheckProblem
		c.add(point)
	}
}

const installAgent = "Install it, or correct its path in the configuration."

func agentPath(executable string) (string, error) {
	return exec.LookPath(executable)
}

func (native nativeHarness) programAvailable() bool {
	if native.sandbox != nil {
		return true
	}
	_, err := agentPath(native.executable)
	return err == nil
}

func (c *workerChecker) checkAgent(ctx context.Context, native nativeHarness, sandboxReady bool) CheckPoint {
	point := CheckPoint{Part: "agents", State: CheckOK}
	if c.docker {
		point.Words = "in the image of the sandbox. Its version is not checked here"
		return point
	}
	path, err := agentPath(native.executable)
	if err != nil {
		point.State, point.Words, point.Fix = CheckProblem, "not found", installAgent
		return point
	}
	if !isNativeAdapter(native.adapter) {
		point.Words = "found. Factory does not know its version"
		return point
	}
	point.Required = c.profile.Lowest(native.name())
	if c.host && !sandboxReady {
		point.State, point.Words, point.Fix = CheckWarning, "found. Its version is not checked, because the sandbox is not ready", "Repair the sandbox, and run this check again."
		return point
	}
	output, err := programVersion(ctx, c.sandbox, path)
	if errors.Is(err, errNoAnswer) {
		point.State, point.Words, point.Fix = CheckProblem, "does not start, or does not answer", "Run it yourself with --version. Install it again if that fails."
		return point
	}
	if err == nil {
		point.Found = workers.AgentVersion(native.name(), output)
	}
	return versionDecision(point, c.in.Image)
}

// Older versions only warn in this release.
func versionDecision(point CheckPoint, image bool) CheckPoint {
	switch {
	case point.Found == "":
		point.State, point.Words, point.Fix = CheckWarning, "its version cannot be read", "Run it yourself with --version. The oldest that Factory was tried with is "+point.Required+"."
	case workers.Older(point.Found, point.Required):
		point.State, point.Words, point.Fix = CheckWarning, fmt.Sprintf("version %s is older than %s, the oldest that Factory was tried with", point.Found, point.Required), "Update it: a later release may not use it."
		if image {
			point.Fix = "Update the image of the Worker: a later release may not use it."
		}
	default:
		point.Words = "version " + point.Found
	}
	return point
}

// errNoAnswer says that a program could not start or did not end in time.
var errNoAnswer = errors.New("the program gives no answer")

// programVersion runs path --version in the sandbox, with an empty home folder and no key in its environment. Without a
// sandbox those two are no isolation: the program can still reach everything that this account can. The caller must not
// show what it returns.
func programVersion(ctx context.Context, sandbox *hostsandbox.Sandbox, path string) (string, error) {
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
	output := harness.BoundedCapture{Max: checkVersionOutput + 1}
	cmd := sandbox.Command(ctx, hostsandbox.Job{WorkDir: folder, StateDir: folder, Executable: path}, path, "--version")
	cmd.Dir, cmd.Stdout, cmd.WaitDelay = folder, &output, time.Second
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "NO_COLOR=1", "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "OPENCODE_DISABLE_AUTOUPDATE=1", "PI_OFFLINE=1"}
	for _, name := range []string{"HOME", "TMPDIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		cmd.Env = append(cmd.Env, name+"="+folder)
	}
	// It has its own group, so this also ends what it started and left there.
	stop := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = stop
	if err := cmd.Start(); err != nil {
		return "", errNoAnswer
	}
	err = cmd.Wait()
	_ = stop()
	// The sandbox ends with 126 when it cannot start a program, as a shell does.
	if exit, ok := errors.AsType[*exec.ExitError](err); ctx.Err() != nil || ok && exit.ExitCode() == 126 {
		return "", errNoAnswer
	}
	if len(output.String()) > checkVersionOutput {
		return "", nil // What is cut off could say something else.
	}
	return output.String(), err
}

func (c *workerChecker) checkSandbox(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, checkSandboxTimeout)
	defer cancel()
	point := CheckPoint{Part: "sandbox", Name: "Sandbox", State: CheckOK}
	switch {
	case c.docker:
		point.Words = "Docker, the image and the model gateway answer. Each job also needs a network of its own, and making one is not tried here"
		_, report, _, err := preflightRemoteSandbox(ctx, c.config, true)
		if !report.TicketSteps {
			c.result.Roles = slices.DeleteFunc(slices.Clone(c.result.Roles), func(role string) bool { return role == "check" })
			if err == nil {
				c.add(CheckPoint{Part: "sandbox", Name: "Build and check", State: CheckWarning, Words: "the sandbox image is too old for a check, so this Worker takes no tickets with a build and a check", Fix: "Use the sandbox image of this Factory version."})
			}
		}
		if err != nil {
			point.State = CheckProblem
			point.Words, point.Fix = dockerSandboxProblem(err, c.config.Sandbox.Image)
		} else if free, few := report.FreeNetworks(); few {
			c.add(CheckPoint{Part: "sandbox", Name: "Networks of Docker", State: CheckWarning, Words: fmt.Sprintf("about %d are left, and each running job needs one", free), Fix: "Remove networks that nothing uses, or raise default-address-pools in the daemon.json of Docker."})
		}
	case c.host:
		point.Words = "ready. bubblewrap keeps each job apart"
		var err error
		if c.sandbox, err = c.in.HostSandbox(ctx, c.config); err != nil {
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
			point.Fix = "Turn on the host sandbox: " + docsLink + "guides/host-sandbox.md"
		}
	}
	c.add(point)
	return point.State != CheckProblem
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
	return "not ready. It cannot start on this computer", "Turn on the host sandbox: " + docsLink + "guides/host-sandbox.md"
}

func dockerSandboxProblem(err error, image string) (words, fix string) {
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
		if !strings.Contains(image, "@") { // Its own ID, so it comes from no registry.
			return "not ready. Docker does not have the pinned image", "Build it again with make up in your copy of the repository, which also pins the new one."
		}
		return "not ready. Docker does not have the pinned image", "Start the Worker again. It gets a published image by itself."
	case "gateway":
		return "not ready. The model gateway does not answer", "Start the gateway, and compare its address and secret with the configuration."
	}
	return "not ready. Its settings have a mistake", "Correct sandbox in the configuration: " + docsLink + "reference/docker-sandbox.md"
}

// checkSignIn says which agents can sign in, as far as this computer knows, by the rules of the running Worker: see
// credentialReadiness, readyAgents and newHarnessRuns. A key that an admin saved in Factory is not visible here, so a
// login that is missing here is only a warning.
func (c *workerChecker) checkSignIn(agents []*checkedAgent) {
	required := c.config.RequireHarnessCredentials()
	for _, agent := range agents {
		point := CheckPoint{Part: "sign-in", Name: agent.name, State: CheckWarning}
		agent.signedIn = true
		switch native := agent.native; {
		case !isNativeAdapter(native.adapter) && !required:
			point.State, point.Words = CheckOK, "its login is not checked. The configuration does not ask for that"
		case !isNativeAdapter(native.adapter) && !(nativeHarness{}).credentialsReady():
			// Without a native agent the Worker looks at the login of Pi, whatever the program is.
			agent.signedIn = false
			point.Words, point.Fix = "gets no work, because require_harness_credentials asks for a login of Pi on this computer", piLoginFix()
		case !isNativeAdapter(native.adapter):
			point.State, point.Words = CheckOK, "the login of Pi that require_harness_credentials asks for is on this computer"
		case native.credentialsReady():
			point.State, point.Words = CheckOK, "has a login on this computer"
		case native.hasOperatorLogin():
			agent.signedIn = false
			point.Words, point.Fix = "its login is missing, so it gets no work", "Give the Worker the variables of the login: "+docsLink+"guides/sandbox-login.md"
		case c.docker && !required:
			point.State, point.Words = CheckOK, "uses a key of the model gateway. That is not checked here, and keys from Factory are off"
		case c.docker:
			point.State, point.Words = CheckOK, "uses a key from Factory. Look at it under Users > Agents"
		case !required:
			point.Words, point.Fix = "no login found on this computer. Keys from Factory are off, so it must bring its own", ownLoginFix(native.adapter)
		case len(native.apiKeyProviders()) > 0:
			point.Words, point.Fix = "no login on this computer, so it needs a key from Factory", "Save a key in Factory under Users > Agents, if it has none."
		default:
			agent.signedIn = false
			point.Words, point.Fix = "no login on this computer, so it cannot work yet", piLoginFix()
		}
		c.add(point)
	}
}

// ownLoginFix names what the Worker looks for when it gets no keys from Factory.
func ownLoginFix(adapter string) string {
	switch adapter {
	case "claude":
		return "Set ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN for the Worker."
	case "codex":
		return "Set CODEX_API_KEY for the Worker."
	case "gemini":
		return "Set GEMINI_API_KEY for the Worker."
	case "opencode":
		return "Set ANTHROPIC_API_KEY or OPENAI_API_KEY for the Worker."
	}
	return piLoginFix()
}

// piLoginFix knows that a Worker looks for the login of Pi only in the folder that this variable names.
func piLoginFix() string {
	if os.Getenv("PI_CODING_AGENT_DIR") == "" {
		return "Set PI_CODING_AGENT_DIR for the Worker to the folder of Pi, such as ~/.pi/agent, and run pi and then /login."
	}
	return "Run pi and then /login on this computer."
}

func (c *workerChecker) checkCapabilities(ctx context.Context, agents []*checkedAgent) {
	for _, agent := range agents {
		for _, item := range agent.native.capabilities(ctx) {
			// Labels can repeat. The profile and the ID find the promise in the configuration.
			point := CheckPoint{Part: "capabilities", Name: fmt.Sprintf("%s (%s, %s)", item.Label, agent.profile, item.ID), State: CheckOK, Words: "the configuration promises it. This cannot be checked here"}
			switch item.State {
			case "available":
				point.Words = "found"
			case "missing":
				point.State, point.Words, point.Fix = CheckWarning, "the configuration promises it, and it is not here", "Install it, or remove it from capabilities in the configuration."
			}
			c.add(point)
		}
	}
}
