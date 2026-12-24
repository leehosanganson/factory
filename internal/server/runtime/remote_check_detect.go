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

var makefileCheckTargetPattern = regexp.MustCompile(`(?m)^(test|check|lint)\s*:([^=]|$)`)

// detectChecks reads project files in worktree and returns the checks the
// project's own tooling defines. It never runs a program, installs anything,
// or uses the network; a tool must already be on PATH to be used. Results
// are ordered by ID, at most one per ID, and capped at maxDetectedChecks.
// When two sources define the same ID, the Makefile wins because its author
// encoded the intended commands, then go.mod, then package.json.
func detectChecks(worktree string) []detectedCheck {
	found := make(map[string][]string)
	for _, source := range []func(string) map[string][]string{detectMakefileChecks, detectGoChecks, detectNodeChecks} {
		for id, argv := range source(worktree) {
			if _, ok := found[id]; !ok {
				found[id] = argv
			}
		}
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
	if targets["test"] {
		checks[restjobs.VerificationCheckTests] = []string{"make", "test"}
	}
	if targets[restjobs.VerificationCheckLint] {
		checks[restjobs.VerificationCheckLint] = []string{"make", restjobs.VerificationCheckLint}
	} else if targets["check"] {
		checks[restjobs.VerificationCheckLint] = []string{"make", "check"}
	}
	return checks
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
