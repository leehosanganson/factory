package sandbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// JobDir is the reserved snapshot directory that carries the job to the
// helper: JobFile and, for a thread, the agent's resume state under
// JobStateDir. A project that has this path cannot be sent. JobNotesDir holds
// the project's notes, which the agent reads at AgentNotesDir and which never
// come back.
const (
	JobDir        = ".factory-job"
	JobFile       = JobDir + "/job.json"
	JobStateDir   = JobDir + "/state"
	JobNotesDir   = JobDir + "/notes"
	AgentNotesDir = ScratchDir + "/job/notes"
	// JobBeforeDir and JobChangedFile say what a build changed, for a job with Review; see ReviewFiles.
	JobBeforeDir   = JobDir + "/before"
	JobChangedFile = JobDir + "/changed"
)

// HandInDir is the folder in the agent's state where it leaves pull request text, notes and tickets. The
// agent sees it at AgentHandInDir. The helper brings back no link, so it names each one with an empty file at the same
// path under HandInLinks, for the person to see that it was refused.
const (
	HandInDir       = "hand-in"
	PullRequestFile = "pull-request.md"
	HandInLinks     = ".links"
	HandInReport    = "report.json"
	AgentHandInDir  = ScratchDir + "/job/state/" + HandInDir
)

const (
	jobSpecVersion    = 1
	maxJobSpecBytes   = 2 << 20
	MaxPromptBytes    = 1 << 20
	maxChecks         = 32
	maxCheckArgs      = 64
	maxCheckArgBytes  = 4096
	maxCheckNameBytes = 128
	maxCheckSeconds   = 3600
)

// JobMode says what the helper does with a job.
type JobMode string

const (
	// ModeAgent runs the agent on the prompt, then the checks, and returns
	// the changed files, the reply, and the agent's state.
	ModeAgent  JobMode = "agent"
	ModeChecks JobMode = "checks"
	// ModeValidate only checks that the agent can reach its model.
	ModeValidate JobMode = "validate"
)

// gatewayProviders lists, per agent, the providers the model gateway serves
// to it.
var gatewayProviders = map[string][]string{
	"claude":   {"anthropic"},
	"codex":    {"openai"},
	"gemini":   {"google"},
	"opencode": {"anthropic", "openai"},
	"pi":       {"anthropic", "openai"},
}

// GatewayProviders lists the providers the model gateway serves to adapter. It
// is empty for an agent that cannot run in a sandbox.
func GatewayProviders(adapter string) []string {
	return slices.Clone(gatewayProviders[adapter])
}

// JobSpec is the job a sandbox helper runs, sent as JobFile in the snapshot
// rather than on a command line or in the environment.
type JobSpec struct {
	Notebook    bool    `json:"notebook,omitempty"`
	Version     int     `json:"version"`
	Mode        JobMode `json:"mode"`
	Adapter     string  `json:"adapter"`
	Provider    string  `json:"provider"`
	Model       string  `json:"model"`
	PullRequest bool    `json:"pull_request,omitempty"`
	HandIn      bool    `json:"hand_in,omitempty"`
	NoProof     bool    `json:"no_proof,omitempty"`
	// Review is an independent check of what a build left. Only the reply and the agent's report on its turn come back, never a file or the state.
	Review        bool        `json:"review,omitempty"`
	Prompt        string      `json:"prompt,omitempty"`
	FreshHistory  string      `json:"fresh_history,omitempty"`
	Resume        bool        `json:"resume,omitempty"`
	TextOnly      bool        `json:"text_only,omitempty"`
	ReplyLimit    int         `json:"reply_limit,omitempty"`
	Checks        []CheckSpec `json:"checks,omitempty"`
	SkipUnchanged bool        `json:"skip_unchanged,omitempty"`
	// MergePaths holds NUL-terminated paths relative to the project commit. Nil means unavailable.
	MergePaths []byte `json:"merge_paths,omitzero"`
	// LoginEnv names the operator's login variables the agent uses in place
	// of the gateway's routes; see ValidateLogin. Only names travel here.
	LoginEnv []string `json:"login_env,omitempty"`
}

// CheckSpec is one check command. A plan's checks are either all advisory,
// whose effects on the files are not returned and whose failures do not stop
// the plan, or all configured, whose effects are returned and whose first
// failure stops the plan.
type CheckSpec struct {
	Name           string   `json:"name"`
	Argv           []string `json:"argv"`
	Advisory       bool     `json:"advisory,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds"`
}

// Validate reports whether s is a job the helper can run.
func (s JobSpec) Validate() error {
	if s.Notebook && (s.Mode != ModeAgent || s.TextOnly || len(s.Checks) > 0 || s.SkipUnchanged) {
		return ErrMalformed
	}
	if s.Review && (s.Mode != ModeAgent || s.TextOnly || s.Notebook || s.PullRequest || s.HandIn || s.Resume || len(s.Checks) > 0 || s.SkipUnchanged) {
		return errors.New("an independent check takes only a prompt")
	}
	if s.Version != jobSpecVersion {
		return fmt.Errorf("unsupported sandbox job version %d", s.Version)
	}
	providers, ok := gatewayProviders[s.Adapter]
	if !ok {
		return fmt.Errorf("agent %q cannot run in a sandbox", s.Adapter)
	}
	if !slices.Contains(providers, s.Provider) {
		return fmt.Errorf("agent %q cannot reach provider %q through the model gateway", s.Adapter, s.Provider)
	}
	if !harness.ValidChoice(s.Model) {
		return errors.New("invalid sandbox job model")
	}
	if s.LoginEnv != nil {
		if err := ValidateLogin(s.Adapter, s.LoginEnv); err != nil {
			return err
		}
	}
	if s.FreshHistory != "" && (!s.Resume || len(s.Prompt)+len(s.FreshHistory) > MaxPromptBytes || !utf8.ValidString(s.FreshHistory)) {
		return errors.New("invalid fresh session history")
	}
	if s.SkipUnchanged && (s.Mode != ModeAgent || s.TextOnly || len(s.Checks) > 0 && !s.Checks[0].Advisory) {
		return errors.New("only advisory checks can be skipped on an unchanged project")
	}
	if s.TextOnly && (s.Mode != ModeAgent || !harness.SupportsTextOnly(s.Adapter) || s.Resume || len(s.Checks) != 0) {
		return errors.New("invalid text-only sandbox job")
	}
	switch s.Mode {
	case ModeAgent:
		if s.Prompt == "" || len(s.Prompt) > MaxPromptBytes || !utf8.ValidString(s.Prompt) {
			return errors.New("invalid sandbox job prompt")
		}
		if s.ReplyLimit < 1 || s.ReplyLimit > restjobs.MaxTaskReplyBytes {
			return errors.New("invalid sandbox job reply limit")
		}
		return validChecks(s.Checks)
	case ModeChecks:
		if s.Prompt != "" || s.Resume || len(s.Checks) == 0 {
			return errors.New("a checks-only job takes checks without a prompt")
		}
		return validChecks(s.Checks)
	case ModeValidate:
		if s.Prompt != "" || s.Resume || s.ReplyLimit != 0 || len(s.Checks) != 0 {
			return errors.New("a sandbox validation job takes no prompt, resume, reply, or checks")
		}
		return nil
	}
	return fmt.Errorf("unknown sandbox job mode %q", s.Mode)
}

var loginNamePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// ValidateLogin checks an operator login for adapter: the names of the
// variables, in the worker's own environment, that hold the agent's native
// login. The sandbox gets them by name, and reaches the providers only
// through the gateway's tunnel. A name that would steer the sandbox, the
// worker, or Docker is refused. Codex must list CODEX_API_KEY, the only
// variable it authenticates with, and Gemini must list only GEMINI_API_KEY, so
// no Google sign-in or Vertex AI setting reaches its CLI.
func ValidateLogin(adapter string, names []string) error {
	if _, ok := gatewayProviders[adapter]; !ok {
		return fmt.Errorf("agent %q cannot use an operator login in a sandbox", adapter)
	}
	if len(names) == 0 {
		return errors.New("an operator login must name at least one environment variable")
	}
	for i, name := range names {
		if err := checkLoginName(name); err != nil {
			return err
		}
		if slices.Contains(names[:i], name) {
			return fmt.Errorf("operator login variable %s is listed twice", name)
		}
	}
	if adapter == "codex" && !slices.Contains(names, "CODEX_API_KEY") {
		return errors.New("a Codex operator login must list CODEX_API_KEY, the only variable Codex authenticates with")
	}
	if adapter == "gemini" && !slices.Equal(names, []string{"GEMINI_API_KEY"}) {
		return errors.New("a Gemini operator login must list only GEMINI_API_KEY: in a sandbox Gemini CLI signs in only with a Gemini API key, not with Google sign-in or Vertex AI")
	}
	return nil
}

// MinLoginValueBytes is the shortest operator login value accepted. The
// sandbox's helper removes every login value it finds, by exact match, from
// what the sandbox returns, so a short value would also match ordinary text,
// garbling logs and failing changes that merely contain it. Real provider
// keys and sign-in tokens are tens of characters long.
const MinLoginValueBytes = 8

// CheckLoginValue checks the value of operator login variable name. Its
// error names the variable, never the value.
func CheckLoginValue(name, value string) error {
	if value == "" {
		return fmt.Errorf("operator login variable %s has no value", name)
	}
	if len(value) < MinLoginValueBytes {
		return fmt.Errorf("operator login variable %s is shorter than %d characters", name, MinLoginValueBytes)
	}
	return nil
}

// checkLoginName refuses a login variable name that is not an upper-case
// environment name, or that names the sandbox's own PATH, HOME, or proxy, a
// provider endpoint, or a Factory or Docker setting.
func checkLoginName(name string) error {
	if !loginNamePattern.MatchString(name) {
		return fmt.Errorf("operator login variable %q must be 1 to 64 upper-case letters, digits, or '_', starting with a letter", name)
	}
	if name == "PATH" || name == "HOME" || strings.HasPrefix(name, "FACTORY_") || strings.HasPrefix(name, "DOCKER_") || strings.HasSuffix(name, "_PROXY") || strings.HasSuffix(name, "_BASE_URL") {
		return fmt.Errorf("operator login variable %s is reserved", name)
	}
	return nil
}

func validChecks(checks []CheckSpec) error {
	if len(checks) > maxChecks {
		return errors.New("too many sandbox checks")
	}
	names := map[string]bool{}
	for _, check := range checks {
		if !validCheckName(check.Name) || names[check.Name] {
			return errors.New("invalid or duplicate sandbox check name")
		}
		names[check.Name] = true
		if check.Advisory != checks[0].Advisory {
			return errors.New("sandbox checks must be all advisory or all configured")
		}
		if len(check.Argv) == 0 || len(check.Argv) > maxCheckArgs || check.Argv[0] == "" {
			return errors.New("invalid sandbox check command")
		}
		for _, arg := range check.Argv {
			if len(arg) > maxCheckArgBytes || !utf8.ValidString(arg) || strings.IndexByte(arg, 0) >= 0 {
				return errors.New("invalid sandbox check argument")
			}
		}
		if check.TimeoutSeconds < 1 || check.TimeoutSeconds > maxCheckSeconds {
			return errors.New("invalid sandbox check timeout")
		}
	}
	return nil
}

func validCheckName(name string) bool {
	if name == "" || len(name) > maxCheckNameBytes || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Encode validates s and returns it as JSON for JobFile.
func (s JobSpec) Encode() ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

// DecodeJobSpec parses and validates a JobFile. It refuses unknown fields, so
// a newer worker's job never runs with parts silently ignored.
func DecodeJobSpec(data []byte) (JobSpec, error) {
	if len(data) > maxJobSpecBytes {
		return JobSpec{}, errors.New("sandbox job is too large")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var spec JobSpec
	if err := decoder.Decode(&spec); err != nil {
		return JobSpec{}, fmt.Errorf("invalid sandbox job: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return JobSpec{}, errors.New("invalid sandbox job: trailing data")
	}
	return spec, spec.Validate()
}
