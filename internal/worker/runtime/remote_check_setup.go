package runtime

import (
	"context"
	"go/version"
	"regexp"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/harness"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restworkflow "github.com/leehosanganson/factory/internal/workflow"
	"golang.org/x/mod/modfile"
)

func knownCheckProgram(name string) bool {
	switch name {
	case "cmp", "go", "make", "npm", "node", "python3", "cargo", "dotnet", "git":
		return true
	}
	return false
}

var (
	shellMissing   = regexp.MustCompile(`^(?:(?:[^: ]*/)?(?:sh|bash|dash|zsh): )?(?:(?:line )?[0-9]+: )?([a-z0-9]+): (?:command )?not found$`)
	makeMissing    = regexp.MustCompile(`^make(?:\[[0-9]+\])?: ([a-z0-9]+): No such file or directory$`)
	makeError      = regexp.MustCompile(`^make(?:\[[0-9]+\])?: \*\*\* \[[^\]]+\] Error 127$`)
	simpleCommand  = regexp.MustCompile(`^[ \t]*([a-z0-9]+)(?:[ \t]+[a-zA-Z0-9_./-]+)*[ \t]*$`)
	execMissing    = regexp.MustCompile(`(?:^|: )exec: "([a-z0-9]+)": executable file not found in \$PATH$`)
	goTooOld       = regexp.MustCompile(`^go: go\.mod requires go >= ([0-9.]+) \(running go ([0-9.]+)(?:; GOTOOLCHAIN=[a-z]+)?\)$`)
	releaseVersion = regexp.MustCompile(`^1\.[0-9]{1,4}(?:\.[0-9]{1,4})?$`)
)

// Output only nominates a candidate. Unknown lines or a cut log may contain
// another failure, so the setup finding must not replace the failure count.
func setupCandidate(check *restjobs.VerificationCheck) restjobs.CheckSetup {
	var found restjobs.CheckSetup
	mixed := check.OutputTruncated
	for line := range strings.SplitSeq(check.Output, "\n") {
		line = strings.TrimSpace(line)
		var candidate restjobs.CheckSetup
		if match := shellMissing.FindStringSubmatch(line); match != nil {
			candidate.Program = match[1]
		} else if match := makeMissing.FindStringSubmatch(line); match != nil {
			candidate.Program = match[1]
		} else if match := execMissing.FindStringSubmatch(line); match != nil {
			candidate.Program = match[1]
		} else if match := goTooOld.FindStringSubmatch(line); match != nil {
			candidate.Program, candidate.Minimum, candidate.Installed = "go", match[1], match[2]
		} else {
			if line != "" && !(found.Program != "" && found.Minimum == "" && makeError.MatchString(line)) {
				mixed = true
			}
			continue
		}
		if !knownCheckProgram(candidate.Program) || found.Program != "" && found != candidate {
			return restjobs.CheckSetup{}
		}
		found = candidate
	}
	found.Mixed = mixed
	return found
}

func diagnoseCheck(ctx context.Context, runner restworkflow.ProcessPipelineCheckRunner, workdir string, argv, env []string, missingCommand bool, check *restjobs.VerificationCheck) {
	command := argv[0]
	program := restjobs.CheckSetup{Program: command, Environment: "host"}
	if runner.Sandbox != nil {
		program.Environment = "sandbox"
	}
	probe := func(name string) (bool, string) {
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		job := hostsandbox.Job{WorkDir: workdir, StateDir: runner.StateDir, ReadWrite: runner.ReadWrite}
		missing, installed := runner.Sandbox.CheckProgram(probeCtx, job, env, command, name)
		if !releaseVersion.MatchString(installed) || !version.IsValid("go"+installed) {
			installed = ""
		}
		return missing, installed
	}
	switch check.Outcome {
	case restjobs.VerificationPassed:
		if len(argv) == 3 && (command == "/bin/sh" || command == "sh") && argv[1] == "-c" {
			if match := simpleCommand.FindStringSubmatch(argv[2]); match != nil {
				program.Program = match[1]
			}
		}
		if !knownCheckProgram(program.Program) {
			return
		}
		if program.Program == "go" {
			_, program.Installed = probe(program.Program)
		}
		check.Confirmed = &[]restjobs.CheckSetup{program}
	case restjobs.VerificationFailed:
		if missingCommand && knownCheckProgram(command) {
			check.Setup = &program
			return
		}
		candidate := setupCandidate(check)
		if candidate.Program == "" {
			return
		}
		missing, installed := probe(candidate.Program)
		if candidate.Minimum != "" {
			if installed != candidate.Installed || !releaseVersion.MatchString(candidate.Minimum) || !version.IsValid("go"+candidate.Minimum) || version.Compare("go"+installed, "go"+candidate.Minimum) >= 0 {
				return
			}
			const limit = 1 << 20
			data, err := harness.ReadAgentFile(workdir, "go.mod", limit+1)
			if err != nil || len(data) > limit {
				return
			}
			module, err := modfile.ParseLax("go.mod", data, nil)
			if err != nil || module.Go == nil || module.Go.Version != candidate.Minimum {
				return
			}
		} else if !missing {
			return
		}
		candidate.Environment = program.Environment
		check.Setup = &candidate
	}
}
