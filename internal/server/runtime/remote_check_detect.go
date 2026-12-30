package runtime

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// detectedCheck is a project check the Worker infers from files in the
// worktree. Detected checks are advisory; see runRemoteCheckPlan.
type detectedCheck struct {
	ID   string
	Argv []string
}

// maxDetectedChecks bounds the advisory checks run for one job.
const maxDetectedChecks = 4

// npmDefaultTestScript is what `npm init` writes when no test is configured.
const npmDefaultTestScript = `echo "Error: no test specified" && exit 1`

var makefileCheckTargetPattern = regexp.MustCompile(`(?m)^(test-changed|test|check|lint)[ \t]*:([^=]|$)`)

// detectChecks reads project files in worktree and returns the checks the
// project's own tooling defines. It never runs a program, installs anything,
// or uses the network; a tool must already be on PATH to be used. Results
// are ordered by ID, at most one per ID, and capped at maxDetectedChecks.
// When two sources define the same ID, the Makefile wins because its author
// encoded the intended commands, then go.mod, then package.json.
func detectChecks(worktree string) []detectedCheck {
	found := make(map[string][]string)
	add := func(checks map[string][]string) {
		for id, argv := range checks {
			if _, ok := found[id]; !ok {
				found[id] = argv
			}
		}
	}
	add(detectMakefileChecks(worktree))
	add(detectGoChecks(worktree))
	// Do not reintroduce an opaque script through the package.json fallback.
	if strings.Join(found[restjobs.VerificationCheckTests], " ") != "make test-changed" {
		add(detectNodeChecks(worktree))
	}
	var checks []detectedCheck
	for _, id := range []string{restjobs.VerificationCheckTests, restjobs.VerificationCheckLint, restjobs.VerificationCheckVet} {
		if argv, ok := found[id]; ok && len(checks) < maxDetectedChecks {
			checks = append(checks, detectedCheck{ID: id, Argv: argv})
		}
	}
	return checks
}

func detectMakefileChecks(worktree string) map[string][]string {
	data, err := harness.ReadAgentFile(worktree, "Makefile", 1<<20)
	if err != nil || !toolOnPath("make") {
		return nil
	}
	targets := make(map[string]bool)
	for _, match := range makefileCheckTargetPattern.FindAllSubmatch(data, -1) {
		targets[string(match[1])] = true
	}
	checks := make(map[string][]string)
	if targets["test-changed"] {
		checks[restjobs.VerificationCheckTests] = []string{"make", "test-changed"}
	} else if targets["test"] {
		checks[restjobs.VerificationCheckTests] = []string{"make", "test"}
	}
	if targets[restjobs.VerificationCheckLint] && (!targets["test-changed"] || quickMakeCheck(string(data), "lint")) {
		checks[restjobs.VerificationCheckLint] = []string{"make", restjobs.VerificationCheckLint}
	} else if targets["check"] && (!targets["test-changed"] || quickMakeCheck(string(data), "check")) {
		checks[restjobs.VerificationCheckLint] = []string{"make", "check"}
	}
	return checks
}

// Do not follow arbitrary prerequisites or shell scripts back into a full test
// run. Only keep a standalone check with simple, known quick commands.
func quickMakeCheck(makefile, name string) bool {
	found := false
	inCheck := false
	for line := range strings.SplitSeq(makefile, "\n") {
		// Make expands $(shell …) in a recipe line even when the shell would see only a comment.
		if inCheck && strings.HasPrefix(line, "\t") && strings.Contains(line, "#") {
			return false
		}
		code, _, _ := strings.Cut(line, "#")
		code = strings.TrimSpace(code)
		if code == "" {
			continue
		}
		if !strings.HasPrefix(line, "\t") {
			target, rest, ok := strings.Cut(code, ":")
			if !ok || strings.ContainsAny(target, " \t$=\\") || strings.HasSuffix(code, "\\") {
				return false
			}
			inCheck = target == name
			found = found || inCheck
			if inCheck && strings.TrimSpace(rest) != "" {
				return false
			}
			continue
		}
		if inCheck {
			cmd := strings.TrimLeft(strings.TrimSpace(line), "@- ")
			if strings.ContainsAny(cmd, "&;|$`\\") {
				return false
			}
			switch cmd {
			case "true", ":", "go vet ./...":
			default:
				if !strings.HasPrefix(cmd, "echo ") && !strings.HasPrefix(cmd, "gofmt ") {
					return false
				}
			}
		}
	}
	return found
}

func detectGoChecks(worktree string) map[string][]string {
	if !regularFile(filepath.Join(worktree, "go.mod")) || !toolOnPath("go") {
		return nil
	}
	return map[string][]string{
		restjobs.VerificationCheckVet:   {"go", restjobs.VerificationCheckVet, "./..."},
		restjobs.VerificationCheckTests: {"go", "test", "./..."},
	}
}

func detectNodeChecks(worktree string) map[string][]string {
	data, err := harness.ReadAgentFile(worktree, "package.json", 1<<20)
	if err != nil {
		return nil
	}
	var manifest struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil
	}
	if !directory(filepath.Join(worktree, "node_modules")) {
		return nil
	}
	runner := "npm"
	switch {
	case regularFile(filepath.Join(worktree, "pnpm-lock.yaml")):
		runner = "pnpm"
	case regularFile(filepath.Join(worktree, "yarn.lock")):
		runner = "yarn"
	}
	if !toolOnPath(runner) {
		return nil
	}
	checks := make(map[string][]string)
	if script := strings.TrimSpace(manifest.Scripts["test"]); script != "" && script != npmDefaultTestScript {
		checks[restjobs.VerificationCheckTests] = []string{runner, "run", "test"}
	}
	if script := strings.TrimSpace(manifest.Scripts[restjobs.VerificationCheckLint]); script != "" {
		checks[restjobs.VerificationCheckLint] = []string{runner, "run", restjobs.VerificationCheckLint}
	}
	return checks
}

func toolOnPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func directory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
