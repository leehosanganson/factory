package runtime

import (
	"context"
	"errors"
	"fmt"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restworkflow "github.com/leehosanganson/factory/internal/workflow"
	"io"
	"os"
)

func remoteCheckEvidence(checks [][]string) restjobs.VerificationEvidence {
	evidence := restjobs.VerificationEvidence{Checks: make([]restjobs.VerificationCheck, len(checks)), Limitations: []string{restjobs.LimitationAgentNotVerdict}}
	if len(checks) == 0 {
		evidence.Limitations = append(evidence.Limitations, restjobs.LimitationNoChecksConfigured)
	}
	for i := range checks {
		evidence.Checks[i] = restjobs.VerificationCheck{Name: fmt.Sprintf("check-%02d", i+1), Outcome: restjobs.VerificationNotCompleted}
	}
	return evidence
}

func runRemoteChecks(ctx context.Context, workdir string, checks [][]string) (restjobs.VerificationEvidence, error) {
	evidence := remoteCheckEvidence(checks)
	runner := restworkflow.ProcessPipelineCheckRunner{}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + workdir, "PWD=" + workdir}
	for i, args := range checks {
		if len(args) == 0 {
			return evidence, errors.New("invalid configured check")
		}
		_, err := runner.Run(ctx, workdir, args, io.Discard, env)
		if err != nil {
			evidence.Checks[i].Outcome = restjobs.VerificationFailed
			if ctx.Err() != nil {
				evidence.Checks[i].Outcome = restjobs.VerificationCanceled
				return evidence, ctx.Err()
			}
			return evidence, errors.New("configured Worker check did not pass")
		}
		evidence.Checks[i].Outcome = restjobs.VerificationPassed
	}
	return evidence, nil
}
