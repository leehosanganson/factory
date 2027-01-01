package restserver

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/sandbox"
	"github.com/leehosanganson/factory/internal/webresearch"
)

// DefaultWorkspaceRetention is how long the files of a finished ticket stay when nothing is set.
const DefaultWorkspaceRetention = "24h"

// RemoteWorkerConfig contains only local execution choices and Controller
// credentials. It deliberately has no persistence or human API fields.
type RemoteWorkerConfig struct {
	// SourcePath is the absolute path of the file this config was loaded from. It is not part of the JSON.
	SourcePath           string         `json:"-"`
	CommitName           string         `json:"commit_name,omitempty"`
	CommitEmail          string         `json:"commit_email,omitempty"`
	Provider             ProviderConfig `json:"provider,omitempty"`
	RequirePiCredentials bool           `json:"require_pi_credentials,omitempty"`
	// RequireCredentials makes the Worker report whether its native harness
	// (Pi, Claude Code, Codex, OpenCode, or Gemini CLI) has credentials, and run Harness settings checks.
	RequireCredentials bool   `json:"require_harness_credentials,omitempty"`
	ControllerBaseURL  string `json:"controller_base_url"`
	AllowInsecureHTTP  bool   `json:"allow_insecure_http,omitempty"`
	SharedSecretFile   string `json:"shared_secret_file"`
	// ClientCertFile and ClientKeyFile are the certificate this Worker shows to
	// a Controller entrance that asks for one. They come together or not at all.
	ClientCertFile string `json:"client_cert_file,omitempty"`
	ClientKeyFile  string `json:"client_key_file,omitempty"`
	// ServerCertificateFile is the only certificate this Worker trusts for the Controller. Empty means those that the
	// computer trusts.
	ServerCertificateFile string `json:"server_certificate_file,omitempty"`
	WorkerID              string `json:"worker_id"`
	// WorkspaceRetention is how long the files of a finished ticket stay, as a Go duration. Empty is 24 hours.
	WorkspaceRetention string                         `json:"workspace_retention,omitempty"`
	MaxConcurrentJobs  int                            `json:"max_concurrent_jobs,omitempty"`
	Repositories       map[string]string              `json:"repositories"`
	HarnessProfiles    map[string]RemoteHarnessConfig `json:"harness_profiles"`
	VerificationChecks [][]string                     `json:"verification_checks,omitempty"`
	// AutoChecks runs advisory checks detected from project files when no
	// verification_checks are configured. Nil means enabled.
	AutoChecks *bool `json:"auto_checks,omitempty"`
	// ProjectsFolder is the absolute path of the mounted projects folder. Empty
	// means this Worker does not offer folder projects.
	ProjectsFolder string             `json:"projects_folder,omitempty"`
	Limits         RemoteWorkerLimits `json:"limits"`
	// Sandbox runs each attempt in a locked-down container that reaches models
	// only through the model gateway. It is off when nil or not enabled.
	Sandbox *RemoteSandboxConfig `json:"sandbox,omitempty"`
	// HostSandbox runs native agents and checks as ordinary programs on this machine, confined by the operating system
	// to their job's folders. It is off when nil or not enabled. Enabled but unavailable, the Worker does not start.
	HostSandbox *RemoteHostSandboxConfig `json:"host_sandbox,omitempty"`
	// WebResearch lets the Worker search the web and read result pages
	// before a notebook agent starts, only when the hand-off asks for it.
	WebResearch *webresearch.Config `json:"web_research,omitempty"`
	// FormerWorkerIDs are the IDs this Worker had before, oldest first. The Controller gives it the next runs of the
	// tickets it worked on under them, because it still has their files.
	FormerWorkerIDs []string `json:"former_worker_ids,omitempty"`
}

// RemoteSandboxConfig is the Worker's Docker sandbox. See
// docs/roadmap/docker-sandbox-execution.md.
type RemoteSandboxConfig struct {
	Enabled bool `json:"enabled"`
	// Image is the agent image pinned as name@sha256:<digest> or by its
	// image ID, sha256:<id>.
	Image string `json:"image"`
	// DockerBinary is an absolute path to the docker CLI. Default: docker on
	// PATH. DOCKER_HOST in the Worker's environment selects a separate
	// sandbox host.
	DockerBinary string `json:"docker_binary,omitempty"`
	// Runtime is auto (the default: gVisor when the daemon has it), runsc,
	// or runc.
	Runtime       string               `json:"runtime,omitempty"`
	RequireGVisor bool                 `json:"require_gvisor,omitempty"`
	Limits        RemoteSandboxLimits  `json:"limits,omitempty"`
	Gateway       RemoteSandboxGateway `json:"gateway"`
	// Logins opts an agent adapter into the operator's own login in place of
	// the gateway's key: the sandbox gets the named variables from the
	// Worker's environment, where job code can read them. See "Operator
	// login" in docs/roadmap/docker-sandbox-execution.md.
	Logins map[string]RemoteSandboxLogin `json:"logins,omitempty"`
}

// RemoteSandboxLogin names the variables in the Worker's environment that
// hold an agent's native login. The config holds names only, never values.
type RemoteSandboxLogin struct {
	Env []string `json:"env"`
}

// RemoteHostSandboxConfig is the operator's choice for the host sandbox. See "Host sandbox" in docs/features/rest-worker.md.
type RemoteHostSandboxConfig struct {
	Enabled bool `json:"enabled"`
	// ReadOnly lists extra folders the agents may read, such as a shared toolchain. Each must be an absolute path that
	// exists, and none may be "/" or the home folder.
	ReadOnly []string `json:"read_only,omitempty"`
}

// RemoteSandboxLimits bounds each sandbox container. Zero values take the
// sandbox defaults.
type RemoteSandboxLimits struct {
	MemoryBytes  int64   `json:"memory_bytes,omitempty"`
	ScratchBytes int64   `json:"scratch_bytes,omitempty"`
	CPUs         float64 `json:"cpus,omitempty"`
	PIDs         int     `json:"pids,omitempty"`
	// RunTimeout bounds one attempt's container. It must not exceed
	// limits.job_timeout. Default: limits.job_timeout.
	RunTimeout string `json:"run_timeout,omitempty"`
}

// RemoteSandboxGateway is how the Worker reaches the model gateway's admin
// API, and how sandboxes reach the gateway on their attempt networks.
type RemoteSandboxGateway struct {
	AdminURL        string `json:"admin_url"`
	AdminSecretFile string `json:"admin_secret_file"`
	// URL is the gateway's origin on attempt networks; its host is
	// Container, which Docker's DNS resolves there.
	URL       string `json:"url"`
	Container string `json:"container"`
	// MaxRequests and MaxBytes are each attempt's budget, which all its
	// containers share when steer notes interrupt the agent. Zero takes the
	// gateway's defaults.
	MaxRequests int   `json:"max_requests,omitempty"`
	MaxBytes    int64 `json:"max_bytes,omitempty"`
}

// DockerConfig is the sandbox backend's config for this Worker. The runtime
// is left to sandbox.Preflight, which resolves the runtime mode.
func (c RemoteWorkerConfig) DockerConfig() (sandbox.DockerConfig, error) {
	s := c.Sandbox
	if s == nil || !s.Enabled {
		return sandbox.DockerConfig{}, errors.New("the sandbox is not enabled")
	}
	runTimeout, err := time.ParseDuration(cmp.Or(s.Limits.RunTimeout, c.Limits.JobTimeout))
	if err != nil {
		return sandbox.DockerConfig{}, errors.New("sandbox.limits.run_timeout must be a positive duration")
	}
	return sandbox.DockerConfig{
		Binary:       s.DockerBinary,
		Image:        s.Image,
		MemoryBytes:  s.Limits.MemoryBytes,
		ScratchBytes: s.Limits.ScratchBytes,
		CPUs:         s.Limits.CPUs,
		PIDs:         s.Limits.PIDs,
		RunTimeout:   runTimeout,
		WorkerID:     c.WorkerID,
		Gateway:      s.Gateway.Container,
	}, nil
}

// AutoChecksEnabled reports whether the Worker may detect project checks.
func (c RemoteWorkerConfig) AutoChecksEnabled() bool {
	return c.AutoChecks == nil || *c.AutoChecks
}

// RemoteHarnessConfig is a locally trusted harness and its repository scope.
type RemoteHarnessConfig struct {
	Capabilities []CapabilityDeclaration `json:"capabilities,omitempty"`
	Adapter      string                  `json:"adapter,omitempty"`
	Executable   string                  `json:"executable"`
	Args         []string                `json:"args"`
	Repositories []string                `json:"repositories"`
}

// RemoteWorkerLimits bounds execution on this Worker.
type RemoteWorkerLimits struct {
	JobTimeout         string `json:"job_timeout"`
	HarnessOutputBytes int    `json:"harness_output_bytes"`
}

// MaxWorkerAgents is how many native agents one Worker can offer. The Controller refuses a longer report.
const MaxWorkerAgents = 16

const maxWorkerConcurrency = 8

var errWorkerConcurrency = fmt.Errorf("max_concurrent_jobs must be an integer from 1 to %d", maxWorkerConcurrency)

// MaxCreatedAgents is how many agents admins can make of all Workers' harness setups together.
const MaxCreatedAgents = 16

var remoteWorkerProfileNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// LoadRemoteWorkerConfig reads a strict standalone configuration. It does not
// read server, API-caller, or database settings.
func LoadRemoteWorkerConfig(path string) (RemoteWorkerConfig, error) {
	if path == "" {
		return RemoteWorkerConfig{}, errors.New("remote Worker config path must not be empty")
	}
	file, err := os.Open(path)
	if err != nil {
		return RemoteWorkerConfig{}, fmt.Errorf("open remote Worker config: %w", err)
	}
	defer file.Close()
	sourcePath, err := filepath.Abs(path)
	if err != nil {
		return RemoteWorkerConfig{}, fmt.Errorf("open remote Worker config: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(file, configFileLimit+1))
	if err != nil || len(data) > configFileLimit {
		return RemoteWorkerConfig{}, errors.New("read remote Worker config: invalid or oversized config")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return RemoteWorkerConfig{}, errors.New("parse remote Worker config: invalid schema")
	}
	for name, raw := range fields {
		if !strings.EqualFold(name, "max_concurrent_jobs") {
			continue
		}
		var jobs *int
		if json.Unmarshal(raw, &jobs) != nil || jobs == nil {
			return RemoteWorkerConfig{}, fmt.Errorf("invalid remote Worker config: %w", errWorkerConcurrency)
		}
	}
	if err := validateUniqueJSON(data); err != nil {
		return RemoteWorkerConfig{}, errors.New("parse remote Worker config: invalid JSON")
	}
	if raw, exists := fields["allow_insecure_http"]; exists && string(bytes.TrimSpace(raw)) != "true" && string(bytes.TrimSpace(raw)) != "false" {
		return RemoteWorkerConfig{}, errors.New("parse remote Worker config: allow_insecure_http must be a boolean")
	}
	if raw, exists := fields["auto_checks"]; exists && string(bytes.TrimSpace(raw)) != "true" && string(bytes.TrimSpace(raw)) != "false" {
		return RemoteWorkerConfig{}, errors.New("parse remote Worker config: auto_checks must be a boolean")
	}
	config := RemoteWorkerConfig{MaxConcurrentJobs: 1}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil || decoder.Decode(new(any)) != io.EOF {
		return RemoteWorkerConfig{}, errors.New("parse remote Worker config: invalid schema")
	}
	if config.MaxConcurrentJobs < 1 || config.MaxConcurrentJobs > maxWorkerConcurrency {
		return RemoteWorkerConfig{}, fmt.Errorf("invalid remote Worker config: %w", errWorkerConcurrency)
	}
	if err := config.Validate(); err != nil {
		return RemoteWorkerConfig{}, fmt.Errorf("invalid remote Worker config: %w", err)
	}
	config.SourcePath = sourcePath
	return config, nil
}

// MaxFormerWorkerIDs is how many former IDs a Worker may have.
const MaxFormerWorkerIDs = 16

// ValidateFormerWorkerIDs checks the former IDs of the Worker that is now called current.
func ValidateFormerWorkerIDs(current string, former []string) error {
	if len(former) > MaxFormerWorkerIDs {
		return fmt.Errorf("former_worker_ids lists more than %d IDs", MaxFormerWorkerIDs)
	}
	for i, id := range former {
		switch {
		case !postgresWorkerIDPattern.MatchString(id):
			return errors.New("former_worker_ids contains an invalid ID")
		case id == current:
			return errors.New("former_worker_ids must not contain worker_id")
		case slices.Contains(former[:i], id):
			return errors.New("former_worker_ids contains a duplicate ID")
		}
	}
	return nil
}

func (c RemoteWorkerConfig) Validate() error {
	if c.ProjectsFolder != "" && !filepath.IsAbs(c.ProjectsFolder) {
		return errors.New("projects_folder must be an absolute path")
	}
	parsed, err := url.Parse(c.ControllerBaseURL)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" && parsed.Path != "/" || strings.ContainsRune(c.ControllerBaseURL, 0) {
		return errors.New("controller_base_url must be an HTTPS origin or an HTTP localhost origin")
	}
	switch parsed.Scheme {
	case "https":
	case "http":
		if !c.AllowInsecureHTTP && !isLoopbackHost(parsed.Hostname()) {
			return errors.New("HTTP Controller URLs are allowed only on loopback unless allow_insecure_http is enabled")
		}
	default:
		return errors.New("controller_base_url must use HTTPS, except for loopback HTTP or explicit allow_insecure_http")
	}
	if !filepath.IsAbs(c.SharedSecretFile) || strings.TrimSpace(c.SharedSecretFile) == "" || strings.ContainsRune(c.SharedSecretFile, 0) {
		return errors.New("shared_secret_file must be an absolute path")
	}
	if c.ClientCertFile != "" || c.ClientKeyFile != "" {
		if parsed.Scheme != "https" {
			return errors.New("client_cert_file needs an HTTPS controller_base_url")
		}
		for _, path := range []string{c.ClientCertFile, c.ClientKeyFile} {
			if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
				return errors.New("client_cert_file and client_key_file must both be absolute paths")
			}
		}
	}
	if file := c.ServerCertificateFile; file != "" {
		if parsed.Scheme != "https" {
			return errors.New("server_certificate_file needs an HTTPS controller_base_url")
		}
		if !filepath.IsAbs(file) || strings.ContainsRune(file, 0) {
			return errors.New("server_certificate_file must be an absolute path")
		}
	}
	if !postgresWorkerIDPattern.MatchString(c.WorkerID) {
		return errors.New("worker_id is invalid")
	}
	if err := ValidateFormerWorkerIDs(c.WorkerID, c.FormerWorkerIDs); err != nil {
		return err
	}
	if retention, err := time.ParseDuration(cmp.Or(c.WorkspaceRetention, DefaultWorkspaceRetention)); err != nil || retention < 0 {
		return errors.New("workspace_retention must be a nonnegative duration")
	}
	if c.MaxConcurrentJobs < 0 || c.MaxConcurrentJobs > maxWorkerConcurrency {
		return errWorkerConcurrency
	}
	if len(c.Repositories) == 0 || len(c.HarnessProfiles) == 0 {
		return errors.New("repositories and harness_profiles must not be empty")
	}
	for alias, root := range c.Repositories {
		if !aliasPattern.MatchString(alias) || !filepath.IsAbs(root) || strings.TrimSpace(root) == "" || strings.ContainsRune(root, 0) {
			return errors.New("repositories must map valid aliases to absolute local paths")
		}
	}
	supportedRepositories := make(map[string]struct{})
	generic, native := 0, 0
	for _, profile := range c.HarnessProfiles {
		if nativeAdapter(profile.Adapter) {
			native++
		} else if profile.Adapter == "" {
			generic++
		}
	}
	if generic > 0 && native > 0 {
		return errors.New("generic harness profiles cannot be mixed with native agent profiles")
	}
	if native > MaxWorkerAgents {
		return fmt.Errorf("harness_profiles lists %d agents; a Worker runs at most %d", native, MaxWorkerAgents)
	}
	// Several agents may run one program, but an agent's name is also its state folder and its mention, and neither
	// tells upper and lower case apart everywhere.
	folded := make(map[string]string, len(c.HarnessProfiles))
	for name, profile := range c.HarnessProfiles {
		if !remoteWorkerProfileNamePattern.MatchString(name) || strings.TrimSpace(profile.Executable) == "" || strings.ContainsAny(profile.Executable, "{}") || strings.ContainsRune(profile.Executable, 0) {
			return errors.New("harness profile name or executable is invalid")
		}
		if !validDeclarations(profile) {
			return errors.New("invalid harness capabilities")
		}
		switch profile.Adapter {
		case "":
			if c.MaxConcurrentJobs > 1 {
				return errors.New("max_concurrent_jobs greater than 1 requires the pi, a2a-pi, claude, codex, opencode, or gemini adapter")
			}
			if err := validateHarnessArgs(profile.Args); err != nil {
				return fmt.Errorf("harness profile %q: %w", name, err)
			}
		case "pi", "a2a-pi", "claude", "codex", "opencode", "gemini":
			if !filepath.IsAbs(profile.Executable) || len(profile.Args) != 0 {
				return fmt.Errorf("%s requires an absolute executable and no args", profile.Adapter)
			}
			if other, taken := folded[strings.ToLower(name)]; taken {
				return fmt.Errorf("harness profiles %q and %q differ only in upper and lower case; give each agent its own name", min(name, other), max(name, other))
			}
			folded[strings.ToLower(name)] = name
		default:
			return fmt.Errorf("harness profile %q: unknown adapter", name)
		}
		if len(profile.Repositories) == 0 {
			return fmt.Errorf("harness profile %q must support at least one repository", name)
		}
		seen := make(map[string]struct{}, len(profile.Repositories))
		for _, alias := range profile.Repositories {
			if _, ok := c.Repositories[alias]; !ok {
				return fmt.Errorf("harness profile %q references an unknown repository", name)
			}
			if _, ok := seen[alias]; ok {
				return fmt.Errorf("harness profile %q contains a duplicate repository", name)
			}
			seen[alias] = struct{}{}
			supportedRepositories[alias] = struct{}{}
		}
	}
	if c.Provider.Backend != "" {
		if strings.TrimSpace(c.CommitName) == "" || strings.TrimSpace(c.CommitEmail) == "" || strings.ContainsAny(c.CommitName+c.CommitEmail, "\x00\r\n") {
			return errors.New("remote publication requires a human commit identity")
		}
		if (c.Provider.Backend != ProviderBackendGitHub && c.Provider.Backend != ProviderBackendGitLab) || !filepath.IsAbs(c.Provider.TokenFile) || !validBranchName(c.Provider.BaseBranch) || len(c.Provider.Repositories) == 0 {
			return errors.New("invalid remote Worker provider configuration")
		}
		if err := c.Provider.validateServer(); err != nil {
			return errors.New("invalid remote Worker provider configuration: " + err.Error())
		}
		for _, profile := range c.HarnessProfiles {
			if !isPublishableAdapter(profile.Adapter) {
				return errors.New("remote Worker publication requires pi, a2a-pi, claude, codex, opencode, or gemini")
			}
		}
		for alias, repository := range c.Provider.Repositories {
			if _, ok := c.Repositories[alias]; !ok || !c.Provider.validRepository(repository) {
				return errors.New("invalid remote Worker provider repository")
			}
		}
	} else if c.Provider.TokenFile != "" || c.Provider.BaseBranch != "" || len(c.Provider.Repositories) != 0 || c.Provider.BaseURL != "" || c.Provider.CAFile != "" {
		return errors.New("provider settings require github or gitlab backend")
	}
	if len(supportedRepositories) > 16 {
		return errors.New("harness_profiles support more than 16 repository aliases")
	}
	if len(c.VerificationChecks) > 0 {
		if err := validateVerificationChecks(c.VerificationChecks); err != nil {
			return err
		}
	}
	if _, err := time.ParseDuration(c.Limits.JobTimeout); err != nil || strings.TrimSpace(c.Limits.JobTimeout) == "" {
		return errors.New("limits.job_timeout must be a positive duration")
	}
	timeout, _ := time.ParseDuration(c.Limits.JobTimeout)
	if timeout <= 0 || timeout > maxJobTimeout || c.Limits.HarnessOutputBytes < 1 || c.Limits.HarnessOutputBytes > maxHarnessOutput {
		return errors.New("limits are outside supported bounds")
	}
	if c.Sandbox != nil && c.Sandbox.Enabled {
		if err := c.validateSandbox(timeout); err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
	}
	if c.HostSandbox != nil && c.HostSandbox.Enabled {
		if c.Sandbox != nil && c.Sandbox.Enabled {
			return errors.New("host_sandbox and sandbox cannot both be enabled")
		}
		if generic > 0 {
			return errors.New("host_sandbox cannot confine a harness profile without an adapter: use the pi, a2a-pi, claude, codex, or opencode adapter, or turn host_sandbox off")
		}
		for _, profile := range c.HarnessProfiles {
			// Gemini CLI accepts its system settings only from a file root owns. In the sandbox every file of another user
			// has no known owner, so Gemini would run without the settings that switch off a repository's hooks.
			if profile.Adapter == "gemini" {
				return errors.New("host_sandbox does not support the gemini adapter: remove that harness profile, or turn host_sandbox off")
			}
		}
	}
	if c.WebResearch != nil {
		if err := c.WebResearch.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// validateSandbox checks the sandbox block of an enabled sandbox.
func (c RemoteWorkerConfig) validateSandbox(jobTimeout time.Duration) error {
	s := c.Sandbox
	for name, profile := range c.HarnessProfiles {
		switch profile.Adapter {
		case "claude", "codex", "opencode", "pi", "gemini":
		default:
			return fmt.Errorf("harness profile %q: sandboxed jobs support the claude, codex, opencode, pi, and gemini adapters", name)
		}
	}
	for adapter, login := range s.Logins {
		if err := sandbox.ValidateLogin(adapter, login.Env); err != nil {
			return fmt.Errorf("logins.%s: %w", adapter, err)
		}
	}
	if s.DockerBinary != "" && (!filepath.IsAbs(s.DockerBinary) || strings.ContainsRune(s.DockerBinary, 0)) {
		return errors.New("docker_binary must be an absolute path")
	}
	switch s.Runtime {
	case "", sandbox.RuntimeAuto, sandbox.RuntimeRunsc:
	case sandbox.RuntimeRunc:
		if s.RequireGVisor {
			return errors.New("require_gvisor needs runtime auto or runsc, not runc")
		}
	default:
		return errors.New("runtime must be auto, runsc, or runc")
	}
	if s.Limits.RunTimeout != "" {
		runTimeout, err := time.ParseDuration(s.Limits.RunTimeout)
		if err != nil || runTimeout <= 0 || runTimeout > jobTimeout {
			return errors.New("limits.run_timeout must be a positive duration no longer than limits.job_timeout")
		}
	}
	g := s.Gateway
	admin, err := url.Parse(g.AdminURL)
	if err != nil || admin.Hostname() == "" || admin.User != nil || admin.RawQuery != "" || admin.Fragment != "" || admin.Path != "" && admin.Path != "/" ||
		admin.Scheme != "https" && (admin.Scheme != "http" || !c.AllowInsecureHTTP && !isLoopbackHost(admin.Hostname())) {
		return errors.New("gateway.admin_url must be an HTTPS origin, a loopback HTTP origin, or an HTTP origin with allow_insecure_http")
	}
	if !filepath.IsAbs(g.AdminSecretFile) || strings.ContainsRune(g.AdminSecretFile, 0) {
		return errors.New("gateway.admin_secret_file must be an absolute path")
	}
	sandboxURL, err := url.Parse(g.URL)
	if err != nil || sandboxURL.Scheme != "http" && sandboxURL.Scheme != "https" || sandboxURL.User != nil || sandboxURL.Path != "" || sandboxURL.RawQuery != "" || sandboxURL.Fragment != "" || g.Container == "" || sandboxURL.Hostname() != g.Container {
		return errors.New("gateway.url must be an http or https origin whose host is gateway.container")
	}
	if g.MaxRequests < 0 || g.MaxBytes < 0 {
		return errors.New("gateway budgets must not be negative")
	}
	docker, err := c.DockerConfig()
	if err != nil {
		return err
	}
	_, err = sandbox.NewDocker(docker)
	return err
}

// validateUniqueJSON rejects duplicate object keys without imposing a schema;
// the typed decoder below applies strict field validation.
func validateUniqueJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := consumeUniqueJSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("expected one JSON value")
	}
	return nil
}

func consumeUniqueJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil || token == nil {
		return errors.New("invalid JSON value")
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]struct{}{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok {
				return errors.New("invalid object key")
			}
			if _, ok := seen[name]; ok {
				return errors.New("duplicate object key")
			}
			seen[name] = struct{}{}
			if err := consumeUniqueJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	case '[':
		for decoder.More() {
			if err := consumeUniqueJSONValue(decoder); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	default:
		return errors.New("invalid JSON delimiter")
	}
}

// nativeAdapter reports whether the adapter drives a coding agent the Worker runs itself.
func nativeAdapter(adapter string) bool {
	switch adapter {
	case "pi", "a2a-pi", "claude", "codex", "opencode", "gemini":
		return true
	}
	return false
}

// isPublishableAdapter lists the native adapters whose runs can be published to GitHub.
func isPublishableAdapter(adapter string) bool {
	return adapter == "pi" || adapter == "a2a-pi" || adapter == "claude" || adapter == "codex" || adapter == "opencode" || adapter == "gemini"
}

// RequireHarnessCredentials accepts the original Pi-specific key as an alias.
func (c RemoteWorkerConfig) RequireHarnessCredentials() bool {
	return c.RequireCredentials || c.RequirePiCredentials
}
