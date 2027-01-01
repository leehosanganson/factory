package sandbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Paths in a result bundle. The patch carries whole files: PatchFilesDir
// holds each changed or added project file at its project path, and
// PatchDeleted lists deleted project paths, one per line.
const (
	PatchFilesDir  = "patch/files"
	PatchDeleted   = "patch/deleted.txt"
	EvidenceStatus = "evidence/status.json"
	EvidenceReply  = "evidence/reply.txt"
	EvidenceChecks = "evidence/checks.json"
	// EvidenceCheckOutput is what each check printed, in the order of
	// EvidenceChecks. It is a file of its own because a Worker refuses unknown
	// fields in a file it knows, but not a file it does not know.
	EvidenceCheckOutput = "evidence/check-output.json"
)

const (
	statusVersion   = 1
	maxStatusBytes  = 1 << 20
	maxChecksBytes  = 64 << 10
	maxSkippedPaths = 1000
	// JSON can use six bytes per output byte.
	maxCheckOutputBytes = maxChecks * (6*restjobs.MaxVerificationOutputBytes + 256)
)

// Outcome is how the agent's run ended. A failed run is still a complete
// result: its logs and status come back, and the helper exits normally.
type Outcome string

const (
	OutcomeSucceeded Outcome = "succeeded"
	OutcomeFailed    Outcome = "failed"
)

// Reason is a fixed code for a failed outcome; it never carries text from the
// agent or the project.
type Reason string

const (
	// ReasonAgentFailed: the agent did not complete its turn.
	ReasonAgentFailed Reason = "agent_failed"
	// ReasonResultTooLarge: the changed files did not fit the result limits.
	ReasonResultTooLarge Reason = "result_too_large"
	// ReasonTokenInChanges: a changed file, its name, or a skipped path held
	// the run's gateway token, so no changes came back.
	ReasonTokenInChanges Reason = "token_in_changes"
	// ReasonStopped: the run was asked to stop, so the agent did not finish.
	// The result holds the changes and the state as the agent left them.
	ReasonStopped Reason = "stopped"
)

// failureReasons also holds the harness validation reasons: a validation job
// fails with the reason the agent's validation reports.
var failureReasons = map[Reason]bool{
	ReasonAgentFailed: true, ReasonResultTooLarge: true, ReasonTokenInChanges: true, ReasonStopped: true,
	harness.ReasonUnknownProvider: true, harness.ReasonCredentialsUnavailable: true, harness.ReasonAuthenticationRejected: true,
	harness.ReasonModelUnavailable: true, harness.ReasonProviderUnreachable: true, harness.ReasonQuotaExhausted: true, harness.ReasonTimeout: true, harness.ReasonUnknown: true,
}

// ValidationReason maps a harness validation failure to a Reason.
func ValidationReason(err error) Reason {
	var invalid harness.ValidationError
	if errors.As(err, &invalid) && failureReasons[Reason(invalid.Reason)] {
		return Reason(invalid.Reason)
	}
	return harness.ReasonUnknown
}

// Status is EvidenceStatus: how the run ended and what it left out.
type Status struct {
	Usage          *harness.Usage `json:"usage,omitempty"`
	Version        int            `json:"version"`
	Outcome        Outcome        `json:"outcome"`
	Reason         Reason         `json:"reason,omitempty"`
	ReplyTruncated bool           `json:"reply_truncated,omitempty"`
	Skipped        []Skipped      `json:"skipped,omitempty"`
	SkippedCapped  bool           `json:"skipped_capped,omitempty"`
	// ProjectUnchanged confirms a clean Git comparison inside the sandbox.
	ProjectUnchanged bool `json:"project_unchanged,omitempty"`
	// StateDropped reports that the agent's state could not be returned,
	// because it was too large or unreadable; the next job on the thread then
	// starts a new conversation.
	StateDropped bool `json:"state_dropped,omitempty"`
	// StateWithheld counts the state files left out because they held the
	// run's gateway token; the rest of the state was returned.
	StateWithheld int `json:"state_withheld,omitempty"`
}

// CheckOutcome uses the job evidence's check outcome values.
type CheckOutcome string

const (
	CheckPassed       CheckOutcome = restjobs.VerificationPassed
	CheckFailed       CheckOutcome = restjobs.VerificationFailed
	CheckNotCompleted CheckOutcome = restjobs.VerificationNotCompleted
)

// CheckReason says why a check did not complete.
type CheckReason string

const (
	// CheckMissingTool: the check's program is not in the sandbox image.
	CheckMissingTool CheckReason = "missing_tool"
	// CheckCannotRun: the program exists but could not start.
	CheckCannotRun CheckReason = "cannot_run"
	CheckTimeout   CheckReason = "timeout"
	CheckBudget    CheckReason = "budget"
	// CheckInterrupted leaves the reason for the stop to the Worker.
	CheckInterrupted CheckReason = "interrupted"
	// CheckNotRun: the check skipped itself or an earlier configured check failed.
	CheckNotRun CheckReason = "not_run"
)

var checkReasons = map[CheckReason]bool{CheckMissingTool: true, CheckCannotRun: true, CheckTimeout: true, CheckBudget: true, CheckInterrupted: true, CheckNotRun: true}

// CheckResult is one entry of EvidenceChecks, in plan order.
type CheckResult struct {
	Name        string       `json:"name"`
	Outcome     CheckOutcome `json:"outcome"`
	Reason      CheckReason  `json:"reason,omitempty"`
	CheckOutput `json:"-"`
}

// CheckOutput is one entry of EvidenceCheckOutput: the end of what the check
// printed, and how long it ran.
type CheckOutput struct {
	Output          string `json:"output,omitempty"`
	OutputTruncated bool   `json:"output_truncated,omitempty"`
	DurationMS      int64  `json:"duration_ms,omitempty"`
}

// Result is the validated evidence of a result bundle.
type Result struct {
	Status Status
	Reply  string
	Checks []CheckResult
}

// ReadResult reads and validates the evidence in a result bundle. Every value
// is bounded and drawn from a fixed set, so the worker can store and show it.
func ReadResult(bundle Bundle) (Result, error) {
	var result Result
	data, found, err := readBundleFile(bundle, EvidenceStatus, maxStatusBytes)
	if err != nil {
		return Result{}, err
	}
	if !found {
		return Result{}, fmt.Errorf("%w: result has no status", ErrMalformed)
	}
	if err := decodeStrict(data, &result.Status); err != nil || !result.Status.valid() {
		return Result{}, fmt.Errorf("%w: invalid result status", ErrMalformed)
	}
	reply, found, err := readBundleFile(bundle, EvidenceReply, restjobs.MaxTaskReplyBytes)
	if err != nil {
		return Result{}, err
	}
	if found && result.Status.Outcome != OutcomeSucceeded || !restjobs.ValidTaskReply(string(reply), result.Status.ReplyTruncated) {
		return Result{}, fmt.Errorf("%w: invalid result reply", ErrMalformed)
	}
	result.Reply = string(reply)
	data, found, err = readBundleFile(bundle, EvidenceChecks, maxChecksBytes)
	if err != nil {
		return Result{}, err
	}
	if found {
		if err := decodeStrict(data, &result.Checks); err != nil || !validCheckResults(result.Checks) {
			return Result{}, fmt.Errorf("%w: invalid result checks", ErrMalformed)
		}
	}
	data, found, err = readBundleFile(bundle, EvidenceCheckOutput, maxCheckOutputBytes)
	if err != nil {
		return Result{}, err
	}
	if found {
		var outputs []CheckOutput
		if err := decodeStrict(data, &outputs); err != nil || len(outputs) != len(result.Checks) {
			return Result{}, fmt.Errorf("%w: invalid check output", ErrMalformed)
		}
		for i, output := range outputs {
			// The Worker cuts it again for the outcome, so a check that passed may have the larger limit here.
			if !restjobs.ValidCheckOutput(restjobs.VerificationFailed, output.Output, output.DurationMS) {
				return Result{}, fmt.Errorf("%w: invalid check output", ErrMalformed)
			}
			result.Checks[i].CheckOutput = output
		}
	}
	return result, nil
}

func (s Status) valid() bool {
	if !s.Usage.Valid() || s.Version != statusVersion || len(s.Skipped) > maxSkippedPaths || s.StateWithheld < 0 || s.StateWithheld > ResultLimits().MaxEntries || s.StateDropped && s.StateWithheld != 0 {
		return false
	}
	switch s.Outcome {
	case OutcomeSucceeded:
		if s.Reason != "" {
			return false
		}
	case OutcomeFailed:
		if !failureReasons[s.Reason] {
			return false
		}
	default:
		return false
	}
	for _, skip := range s.Skipped {
		if !validPath(skip.Path) || len(skip.Path) > ResultLimits().MaxPathBytes || !skipReasons[skip.Reason] {
			return false
		}
	}
	return true
}

func validCheckResults(checks []CheckResult) bool {
	if len(checks) > maxChecks {
		return false
	}
	for _, check := range checks {
		if !validCheckName(check.Name) {
			return false
		}
		switch check.Outcome {
		case CheckPassed, CheckFailed:
			if check.Reason != "" {
				return false
			}
		case CheckNotCompleted:
			if !checkReasons[check.Reason] {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// readBundleFile reads name from bundle, refusing more than max bytes.
func readBundleFile(bundle Bundle, name string, max int64) ([]byte, bool, error) {
	for _, file := range bundle.Files {
		if file.Path != name {
			continue
		}
		if file.Size > max {
			return nil, true, fmt.Errorf("%w: %s is larger than %d bytes", ErrLimit, name, max)
		}
		data, err := os.ReadFile(filepath.Join(bundle.Dir, filepath.FromSlash(name)))
		return data, true, err
	}
	return nil, false, nil
}

func decodeStrict(data []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}
