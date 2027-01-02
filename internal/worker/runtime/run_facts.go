package runtime

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/workers"
)

// agentVersionsPeriod is how soon a version is read again although its program is the same file, because an agent that
// did not answer in time can do so later.
const agentVersionsPeriod = 10 * time.Minute

// agentVersionsPause keeps a program whose folder changes all the time from being started for every claim.
const agentVersionsPause = 30 * time.Second

// workerProfile names the description that fits this Worker, and its version.
func workerProfile(config restserver.RemoteWorkerConfig) string {
	in := WorkerCheckInput{System: goruntime.GOOS, Image: os.Getenv("FACTORY_IMAGE_ROLE") == "remote-worker"}
	profile, err := workers.Load(profileFolder(in, config.Sandbox != nil && config.Sandbox.Enabled))
	if err != nil {
		return ""
	}
	return profile.Name + "/" + profile.Version
}

// setRunFacts says in a claim what would do the work. They are headers, because a server that does not know them
// ignores a header and refuses a field. A version that is not known is left out.
func (c *remoteWorkerClient) setRunFacts(header http.Header) {
	if c.profile != "" {
		header.Set("Factory-Worker-Profile", c.profile)
	}
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	var agents []string
	for _, name := range sortedRunNames(c.harnessRuns) {
		native := c.harnessRuns[name].native
		// The server knows an agent that an admin made by its setup, which is in the list too.
		if name == "" || c.harnessRuns[name].harness != "" || !isNativeAdapter(native.adapter) {
			continue
		}
		var version string
		if native.sandbox != nil {
			version = native.sandbox.agentVersions[strings.TrimPrefix(native.adapter, "a2a-")]
		} else if c.versions != nil {
			version = c.versions.of(agentProgram{native.name(), native.executable})
		}
		agent := name + "=" + native.adapter
		if version != "" {
			agent += "/" + version
		}
		agents = append(agents, agent)
	}
	if len(agents) > 0 {
		header.Set("Factory-Agent-Versions", strings.Join(agents, ", "))
	}
}

// agentPrograms are the different programs of the agents.
func (c *remoteWorkerClient) agentPrograms() []agentProgram {
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	var programs []agentProgram
	seen := map[agentProgram]bool{}
	for _, name := range sortedRunNames(c.harnessRuns) {
		native := c.harnessRuns[name].native
		if program := (agentProgram{native.name(), native.executable}); isNativeAdapter(native.adapter) && !seen[program] {
			seen[program] = true
			programs = append(programs, program)
		}
	}
	return programs
}

type agentProgram struct{ name, executable string }

// agentVersions knows the versions of the agents on this computer. It starts them beside the work, so a program that
// hangs delays no claim. A claim only looks whether the file is still the one that said its version.
type agentVersions struct {
	programs []agentProgram
	ask      func(ctx context.Context, path string) (string, error)
	changed  chan struct{}
	pause    time.Duration

	mu    sync.Mutex
	known map[agentProgram]knownVersion
}

type knownVersion struct {
	file programFile
	// version is "" when the program did not say one.
	version string
}

func newAgentVersions(programs []agentProgram, ask func(context.Context, string) (string, error)) *agentVersions {
	return &agentVersions{programs: programs, ask: ask, changed: make(chan struct{}, 1), pause: agentVersionsPause, known: map[agentProgram]knownVersion{}}
}

// of is the version of a program, or "" when it is not known or the program has changed since.
func (v *agentVersions) of(program agentProgram) string {
	file, found := findProgramFile(program.executable)
	v.mu.Lock()
	known, asked := v.known[program]
	v.mu.Unlock()
	if !found {
		return ""
	}
	if asked && known.file.same(file) {
		return known.version
	}
	select {
	case v.changed <- struct{}{}:
	default:
	}
	return ""
}

// run asks each program now, when its file changed, and after each period.
func (v *agentVersions) run(ctx context.Context) {
	again := time.NewTicker(agentVersionsPeriod)
	defer again.Stop()
	all := true
	for {
		for _, program := range v.programs {
			v.read(ctx, program, all)
		}
		select {
		case <-ctx.Done():
			return
		case <-again.C:
			all = true
		case <-v.changed:
			all = false
			select {
			case <-ctx.Done():
				return
			case <-time.After(v.pause):
			}
		}
	}
}

func (v *agentVersions) read(ctx context.Context, program agentProgram, all bool) {
	before, found := findProgramFile(program.executable)
	v.mu.Lock()
	known, asked := v.known[program]
	v.mu.Unlock()
	if !found || ctx.Err() != nil || !all && asked && known.file.same(before) {
		return
	}
	version := ""
	if before.isAgent() {
		output, err := v.ask(ctx, before.start)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			version = plainAgentVersion(program.name, output)
		}
	}
	// When the file changed meanwhile, the next claim sees that and has it read again.
	v.mu.Lock()
	defer v.mu.Unlock()
	v.known[program] = knownVersion{before, version}
}

// plainAgentVersion leaves out a trial version, such as 2.0.0-beta.1, because its three numbers alone name another one.
func plainAgentVersion(name, output string) string {
	version := workers.AgentVersion(name, output)
	if version == "" || strings.Contains(output, version+"-") || strings.Contains(output, version+"+") {
		return ""
	}
	return version
}

// programFile is enough to see that a program was replaced. A package manager can give a new file an old date, so the
// folder counts too.
type programFile struct {
	// start is the path that an agent is started with, and path the real file behind it.
	start, path  string
	file, folder os.FileInfo
}

func findProgramFile(executable string) (programFile, bool) {
	start, err := exec.LookPath(executable)
	if err == nil {
		start, err = filepath.Abs(start)
	}
	path := ""
	if err == nil {
		path, err = filepath.EvalSymlinks(start)
	}
	if err != nil {
		return programFile{}, false
	}
	file, err := os.Stat(path)
	if err != nil {
		return programFile{}, false
	}
	folder, err := os.Stat(filepath.Dir(path))
	return programFile{start, path, file, folder}, err == nil
}

// isAgent is false for a file that can start another program, such as a script of a person or of a version manager:
// that program can change while this file stays the same, and a wrong version is worse than none.
func (p programFile) isAgent() bool {
	file, err := os.Open(p.path)
	if err != nil {
		return false
	}
	defer file.Close()
	text, err := io.ReadAll(io.LimitReader(file, 64<<10))
	// Nobody can change the agents in Factory's own image.
	inImage := os.Getenv("FACTORY_IMAGE_ROLE") == "remote-worker" && strings.HasPrefix(p.path, "/opt/factory/agent-tools/")
	return err == nil && (inImage || isAgentFile(p.path, string(text)))
}

func isAgentFile(path, text string) bool {
	if !strings.HasPrefix(text, "#!") {
		// These start the version that the person chose last.
		return !slices.Contains([]string{"mise", "volta-shim", "proto-shim"}, filepath.Base(path))
	}
	inStore := strings.HasPrefix(path, "/nix/store/")
	first, _, _ := strings.Cut(text[2:], "\n")
	if slices.ContainsFunc(strings.Fields(first), func(word string) bool { return filepath.Base(word) == "node" }) {
		return inStore || strings.Contains(path, "/node_modules/")
	}
	return inStore && startsOnlyStorePrograms(text)
}

// startsOnlyStorePrograms knows the scripts that Nix makes around a program. Their last line starts a file in the store,
// which cannot change.
func startsOnlyStorePrograms(text string) bool {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	last := len(lines) - 1
	for _, line := range lines[:last] {
		if slices.Contains(strings.Fields(line), "exec") {
			return false
		}
	}
	found := false
	for _, word := range strings.Fields(lines[last]) {
		word = strings.Trim(word, `"'`)
		switch {
		case strings.HasPrefix(word, "/nix/store/"):
			found = true
		case slices.Contains([]string{"exec", "-a", "$0", "$@"}, word), strings.HasPrefix(word, "-") && !strings.ContainsAny(word, "/$"):
		default:
			return false
		}
	}
	return found
}

func (p programFile) same(other programFile) bool {
	same := func(a, b os.FileInfo) bool {
		return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
	}
	return p.path == other.path && same(p.file, other.file) && same(p.folder, other.folder)
}
