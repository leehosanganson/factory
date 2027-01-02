package restserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/leehosanganson/factory/internal/webresearch"
)

const configFileLimit = 1 << 20
const maxParallelSubtasks = 8

const (
	PersistenceBackendMemory   = "memory"
	PersistenceBackendSQLite   = "sqlite"
	PersistenceBackendPostgres = "postgres"
)

const (
	defaultListenAddress    = "127.0.0.1:8080"
	defaultRequestBodyBytes = 512 << 10
	defaultTaskBytes        = 256 << 10
	defaultQueueCapacity    = 32
	defaultWorkers          = 2
	defaultMaxRecords       = 1000
	defaultMaxEventsPerJob  = 200
	defaultRegistryBytes    = 256 << 20
	defaultJobTimeout       = 30 * time.Minute
	defaultHarnessOutput    = 1 << 20

	maxRequestBodyBytes   = 2 << 20
	maxTaskBytes          = 256 << 10
	maxQueueCapacity      = 1024
	maxWorkers            = 64
	maxRecords            = 1000
	maxEventsPerJob       = 200
	maxRegistryBytes      = 256 << 20
	maxJobTimeout         = 24 * time.Hour
	maxHarnessOutput      = 16 << 20
	maxVerificationChecks = 16
	maxVerificationArgs   = 32
	maxVerificationBytes  = 16 << 10
)

var aliasPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
var principalIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// Config contains server-only settings. It is independent of the CLI config.
type Config struct {
	WorkCopyDays       int                     `json:"work_copy_days,omitempty"`
	Mode               string                  `json:"mode"`
	Execution          *ExecutionConfig        `json:"execution,omitempty"`
	ListenAddress      string                  `json:"listen_address"`
	Repositories       map[string]string       `json:"repositories"`
	Harness            HarnessConfig           `json:"harness"`
	VerificationChecks [][]string              `json:"verification_checks,omitempty"`
	AutoChecks         *bool                   `json:"auto_checks,omitempty"`
	ParallelSubtasks   *ParallelSubtasksConfig `json:"parallel_subtasks,omitempty"`
	APIKeyFile         string                  `json:"api_key_file"`
	Principals         []PrincipalConfig       `json:"principals,omitempty"`
	FileStore          *FileStoreConfig        `json:"file_store,omitempty"`
	Persistence        PersistenceConfig       `json:"persistence"`
	Provider           ProviderConfig          `json:"provider"`
	WebUI              WebUIConfig             `json:"web_ui,omitempty"`
	WorkerListener     *WorkerListenerConfig   `json:"worker_listener,omitempty"`
	WorkerController   *WorkerControllerConfig `json:"worker_controller,omitempty"`
	RemoteWorkerAPI    *RemoteWorkerAPIConfig  `json:"remote_worker_api,omitempty"`
	GitHubWebhook      GitHubWebhookConfig     `json:"github_webhook,omitempty"`
	WorkersEnabled     *bool                   `json:"workers_enabled,omitempty"`
	WorkerID           string                  `json:"worker_id,omitempty"`
	Limits             Limits                  `json:"limits"`
	// WebResearch is validated but inactive: only standalone Workers run notebooks.
	WebResearch *webresearch.Config `json:"web_research,omitempty"`
}

// ExecutionConfig selects the operator-owned REST job execution mode.
type ExecutionConfig struct {
	Mode string `json:"mode"`
}

// ParallelSubtasksConfig opts REST jobs into Factory's planner-driven parallel
// implementation and its existing declared-scope and integration safeguards.
type ParallelSubtasksConfig struct {
	Enabled        bool `json:"enabled"`
	MaxConcurrency *int `json:"max_concurrency,omitempty"`
}

// HarnessConfig is a fixed executable and argument vector selected by the operator.
type HarnessConfig struct {
	Executable string   `json:"executable"`
	Args       []string `json:"args"`
}

// Limits bounds incoming work and local-process execution.
type Limits struct {
	RequestBodyBytes int    `json:"request_body_bytes"`
	TaskBytes        int    `json:"task_bytes"`
	QueueCapacity    int    `json:"queue_capacity"`
	Workers          int    `json:"workers"`
	MaxRecords       int    `json:"max_records"`
	MaxEventsPerJob  int    `json:"max_events_per_job"`
	RegistryBytes    int64  `json:"registry_bytes"`
	JobTimeout       string `json:"job_timeout"`
	HarnessOutput    int    `json:"harness_output_bytes"`
}

// PersistenceConfig selects a volatile memory, file-backed SQLite, or
// explicitly configured PostgreSQL store. The PostgreSQL connection string is
// either inline (DSN) or in a private file (DSNFile); loading a config reads
// the file into DSN and clears DSNFile.
type PersistenceConfig struct {
	Backend string `json:"backend"`
	Path    string `json:"path,omitempty"`
	DSN     string `json:"dsn,omitempty"`
	DSNFile string `json:"dsn_file,omitempty"`
}

// PrincipalConfig binds a stable caller identity and role to a protected bearer-token file.
type PrincipalConfig struct {
	ID        string `json:"id"`
	Role      string `json:"role"`
	TokenFile string `json:"token_file"`
	Enabled   bool   `json:"enabled"`
	// DisplayName is the name shown for the principal, such as an owner on a
	// request. When omitted, the principal ID is shown instead.
	DisplayName string `json:"display_name,omitempty"`
}

// principalDisplayNameMaxRunes caps a principal display name.
const principalDisplayNameMaxRunes = 80

// validatePrincipalDisplayName accepts an omitted name or one that is already
// trimmed, 1 to 80 runes, and free of control characters.
func validatePrincipalDisplayName(name string) error {
	if name == "" {
		return nil
	}
	if strings.TrimSpace(name) != name {
		return errors.New("must not start or end with spaces")
	}
	if utf8.RuneCountInString(name) > principalDisplayNameMaxRunes {
		return fmt.Errorf("must be at most %d characters", principalDisplayNameMaxRunes)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errors.New("must not contain control characters")
		}
	}
	return nil
}

type WebUIConfig struct {
	SetupDirectory       string `json:"setup_directory,omitempty"`
	Enabled              bool   `json:"enabled"`
	OperatorID           string `json:"operator_id,omitempty"`
	LocalReadOnlyPreview bool   `json:"local_read_only_preview,omitempty"`
	PasswordFile         string `json:"password_file,omitempty"`
	// ModelKeySecretFile seals AI model API keys entered in the browser. It
	// must be kept apart from setup_directory, where the sealed keys are stored.
	ModelKeySecretFile string `json:"model_key_secret_file,omitempty"`
	// SignInProviders needs setup_directory, where account links are stored.
	SignInProviders *SignInProvidersConfig `json:"sign_in_providers,omitempty"`
}

// SignInProvidersConfig names the OAuth apps registered for sign-in.
type SignInProvidersConfig struct {
	Google *SignInProviderConfig `json:"google,omitempty"`
	GitHub *SignInProviderConfig `json:"github,omitempty"`
	OIDC   *OIDCConfig           `json:"oidc,omitempty"`
}

const maxOIDCIssuerBytes = 512

// OIDCConfig describes the team sign-in service.
type OIDCConfig struct {
	SignInProviderConfig
	Name   string `json:"name"`
	Issuer string `json:"issuer"`
}

// SignInProviderConfig is one OAuth app: its public client ID and the file
// that holds its client secret.
type SignInProviderConfig struct {
	ClientID         string `json:"client_id"`
	ClientSecretFile string `json:"client_secret_file"`
}

// GitHubWebhookConfig enables one authenticated issues.labeled delivery route.
type GitHubWebhookConfig struct {
	SecretFile   string            `json:"secret_file"`
	TriggerLabel string            `json:"trigger_label"`
	Sources      map[string]string `json:"sources,omitempty"`
	Owners       map[string]string `json:"owners,omitempty"`
	Generations  map[string]int64  `json:"owner_generations,omitempty"`
}

func (c GitHubWebhookConfig) Enabled() bool {
	return c.SecretFile != "" || c.TriggerLabel != "" || len(c.Sources) != 0 || len(c.Owners) != 0 || len(c.Generations) != 0
}

// WorkerListenerConfig enables the isolated authenticated worker identity API.
type WorkerListenerConfig struct {
	ListenAddress         string                       `json:"listen_address"`
	MaxClientCertLifetime string                       `json:"max_client_cert_lifetime"`
	ServerCertFile        string                       `json:"server_cert_file"`
	ServerKeyFile         string                       `json:"server_key_file"`
	ClientCAFile          string                       `json:"client_ca_file"`
	MappingFile           string                       `json:"mapping_file,omitempty"`
	Certificates          []WorkerCertificatePrincipal `json:"certificates,omitempty"`
}

// RemoteWorkerAPIConfig enables the PostgreSQL pull API, for computers with the shared secret and for those that joined.
type RemoteWorkerAPIConfig struct {
	Enabled    bool   `json:"enabled"`
	SecretFile string `json:"secret_file,omitempty"`
	// CertificateFile is the certificate this server shows when it is not one that every computer trusts. A computer that
	// joins gets its fingerprint and trusts only that certificate.
	CertificateFile string `json:"certificate_file,omitempty"`
}

// WorkerControllerConfig connects a worker process to its authenticated session controller.
type WorkerControllerConfig struct {
	BaseURL        string `json:"base_url"`
	ClientCertFile string `json:"client_cert_file"`
	ClientKeyFile  string `json:"client_key_file"`
	ServerCAFile   string `json:"server_ca_file"`
}

// WorkerCertificatePrincipal maps an exact client certificate DER fingerprint to an identity.
type WorkerCertificatePrincipal struct {
	SHA256      string `json:"sha256"`
	PrincipalID string `json:"principal_id"`
	Enabled     bool   `json:"enabled"`
}

type ProviderConfig struct {
	Backend   string `json:"backend,omitempty"`
	TokenFile string `json:"token_file,omitempty"`
	// BaseURL is the GitLab server's HTTPS origin; empty means https://gitlab.com.
	BaseURL string `json:"base_url,omitempty"`
	// CAFile is a PEM bundle for a GitLab server signed by a private
	// certificate authority.
	CAFile       string            `json:"ca_file,omitempty"`
	BaseBranch   string            `json:"base_branch,omitempty"`
	Repositories map[string]string `json:"repositories,omitempty"`
}

// DefaultConfig returns conservative resource limits and a loopback-only listener.
// Aliases, harness, and key path remain deployment-specific.
func DefaultConfig() Config {
	return Config{
		Mode:           "local_process",
		Execution:      &ExecutionConfig{Mode: "local"},
		ListenAddress:  defaultListenAddress,
		WorkCopyDays:   7,
		Persistence:    PersistenceConfig{Backend: PersistenceBackendMemory},
		WorkersEnabled: boolPointer(true),
		Limits: Limits{
			RequestBodyBytes: defaultRequestBodyBytes,
			TaskBytes:        defaultTaskBytes,
			QueueCapacity:    defaultQueueCapacity,
			Workers:          defaultWorkers,
			MaxRecords:       defaultMaxRecords,
			MaxEventsPerJob:  defaultMaxEventsPerJob,
			RegistryBytes:    defaultRegistryBytes,
			JobTimeout:       defaultJobTimeout.String(),
			HarnessOutput:    defaultHarnessOutput,
		},
	}
}

// LoadConfig reads a strict JSON config. Omitted resource limits receive defaults.
// When only persistence.dsn_file cannot be used, it returns the otherwise
// validated config with an error wrapping ErrDSNFile.
func LoadConfig(path string) (Config, error) { return loadConfig(path, true) }

// LoadControlPlaneConfig requires PostgreSQL persistence and explicitly disabled local workers.
func LoadControlPlaneConfig(path string) (Config, error) {
	config, err := LoadConfig(path)
	if err != nil {
		return Config{}, err
	}
	if config.Persistence.Backend != PersistenceBackendPostgres {
		return Config{}, errors.New("control-plane mode requires PostgreSQL persistence")
	}
	if config.WorkersEnabledValue() {
		return Config{}, errors.New("control-plane mode requires workers_enabled: false")
	}
	return config, nil
}

// LoadWorkerConfig validates the same strict operator config without requiring or loading API caller credentials.
func LoadWorkerConfig(path string) (Config, error) {
	config, err := loadConfig(path, false)
	if err != nil {
		return Config{}, err
	}
	if config.Persistence.Backend != PersistenceBackendPostgres {
		return Config{}, errors.New("worker mode requires PostgreSQL persistence")
	}
	if config.WorkerController == nil {
		return Config{}, errors.New("worker mode requires worker_controller configuration")
	}
	return config, nil
}

// Keep the configured source spelling as the key for all three webhook maps.
func matchWebhookSources[T any](sources map[string]string, settings map[string]T) bool {
	names := make(map[string]string, len(sources))
	for source := range sources {
		names[strings.ToLower(source)] = source
	}
	for key, value := range settings {
		if source, ok := names[strings.ToLower(key)]; ok && key != source {
			if _, duplicate := settings[source]; duplicate {
				return false
			}
			settings[source] = value
			delete(settings, key)
		}
	}
	return true
}

func loadConfig(path string, requireAuth bool) (Config, error) {
	if path == "" {
		return Config{}, errors.New("REST server config path must not be empty")
	}
	file, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open REST server config: %w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, configFileLimit+1))
	if err != nil {
		return Config{}, fmt.Errorf("read REST server config: %w", err)
	}
	if len(data) > configFileLimit {
		return Config{}, fmt.Errorf("REST server config exceeds %d bytes", configFileLimit)
	}
	if err := validateConfigJSON(data); err != nil {
		if errors.Is(err, errFileStoreSchema) {
			return Config{}, errFileStoreSchema
		}
		return Config{}, fmt.Errorf("parse REST server config: invalid JSON schema")
	}
	if err := validateRequiredConfigFields(data); err != nil {
		return Config{}, fmt.Errorf("parse REST server config: %w", err)
	}
	if err := validateParallelSubtasksConfig(data); err != nil {
		return Config{}, fmt.Errorf("parse REST server config: %w", err)
	}

	config := DefaultConfig()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		var typeError *json.UnmarshalTypeError
		if errors.As(err, &typeError) && typeError.Field != "" {
			return Config{}, fmt.Errorf("parse REST server config: field %s has invalid type", typeError.Field)
		}
		return Config{}, fmt.Errorf("parse REST server config: invalid JSON schema")
	}
	if config.WorkCopyDays < 1 || config.WorkCopyDays > 365 {
		return Config{}, errors.New("work_copy_days must be an integer from 1 to 365")
	}
	if val, ok := os.LookupEnv("FACTORY_WORK_COPY_DAYS"); ok {
		days, err := strconv.Atoi(val)
		if err != nil || days < 1 || days > 365 {
			return Config{}, errors.New("FACTORY_WORK_COPY_DAYS must be an integer from 1 to 365")
		}
		config.WorkCopyDays = days
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("parse REST server config: expected one JSON value")
	}
	if requireAuth && config.WorkerController != nil {
		return Config{}, errors.New("worker_controller is only valid in worker mode")
	}
	if !requireAuth {
		config.APIKeyFile = ""
	}
	if hook := &config.GitHubWebhook; hook.Enabled() {
		if !matchWebhookSources(hook.Sources, hook.Owners) || !matchWebhookSources(hook.Sources, hook.Generations) {
			return Config{}, errors.New("duplicate github_webhook repository setting")
		}
	}
	if err := config.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid REST server config: %w", err)
	}
	if requireAuth {
		if err := config.ValidateServerAuth(); err != nil {
			return Config{}, fmt.Errorf("invalid REST server config: %w", err)
		}
	} else {
		config.Principals = nil
	}
	if config.Persistence.DSNFile != "" {
		dsn, err := LoadPostgresDSN(config.Persistence.DSNFile)
		if err != nil {
			// The rest of the config is valid: the error wraps ErrDSNFile and
			// the config is returned so preflight can still check the other
			// prerequisites and report this file by field name.
			return config, fmt.Errorf("invalid REST server config: %w", err)
		}
		config.Persistence.DSN, config.Persistence.DSNFile = dsn, ""
	}
	return config, nil
}

// validatePostgresDSN checks a PostgreSQL URL; its errors never include the value.
func validatePostgresDSN(dsn string) error {
	if strings.TrimSpace(dsn) == "" || strings.ContainsRune(dsn, 0) {
		return errors.New("must be a valid PostgreSQL connection string")
	}
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Hostname() == "" || strings.Trim(parsed.Path, "/") == "" {
		return errors.New("must be a PostgreSQL URL with a host and database name")
	}
	if _, err := url.ParseQuery(parsed.RawQuery); err != nil {
		return errors.New("must be a valid PostgreSQL URL")
	}
	if _, err := pgx.ParseConfig(dsn); err != nil {
		return errors.New("must be a valid PostgreSQL URL")
	}
	return nil
}

// Validate checks server-only configuration without consulting CLI settings.
func (c Config) Validate() error {
	if err := c.validateFileStore(); err != nil {
		return err
	}
	if c.Mode != "local_process" {
		return errors.New("mode must be local_process")
	}
	switch c.Persistence.Backend {
	case PersistenceBackendMemory:
		if c.Persistence.Path != "" || c.Persistence.DSN != "" || c.Persistence.DSNFile != "" {
			return errors.New("persistence.path, persistence.dsn and persistence.dsn_file are only valid with their matching backend")
		}
	case PersistenceBackendSQLite:
		if !filepath.IsAbs(c.Persistence.Path) || strings.TrimSpace(c.Persistence.Path) == "" || strings.ContainsRune(c.Persistence.Path, 0) {
			return errors.New("persistence.path must be an absolute SQLite database file path")
		}
		if c.Persistence.DSN != "" || c.Persistence.DSNFile != "" {
			return errors.New("persistence.dsn and persistence.dsn_file are only valid with postgres backend")
		}
	case PersistenceBackendPostgres:
		if c.Persistence.Path != "" {
			return errors.New("persistence.path is only valid with sqlite backend")
		}
		if c.Persistence.DSNFile != "" {
			if c.Persistence.DSN != "" {
				return errors.New("set persistence.dsn or persistence.dsn_file, not both")
			}
			if !filepath.IsAbs(c.Persistence.DSNFile) || strings.ContainsRune(c.Persistence.DSNFile, 0) {
				return errors.New("persistence.dsn_file must be an absolute path")
			}
			break
		}
		if err := validatePostgresDSN(c.Persistence.DSN); err != nil {
			return fmt.Errorf("persistence.dsn %w", err)
		}
	default:
		return errors.New("persistence.backend must be memory, sqlite, or postgres")
	}
	executionMode := "local"
	if c.Execution != nil {
		executionMode = c.Execution.Mode
	}
	switch executionMode {
	case "local":
	case "kubernetes":
		if c.Persistence.Backend != PersistenceBackendPostgres {
			return errors.New("execution.mode kubernetes requires PostgreSQL persistence")
		}
		return errors.New("Kubernetes execution is not implemented")
	default:
		return errors.New("execution.mode must be local or kubernetes")
	}
	if c.RemoteWorkerAPI != nil {
		if c.RemoteWorkerAPI.Enabled {
			if c.Persistence.Backend != PersistenceBackendPostgres {
				return errors.New("remote_worker_api requires PostgreSQL persistence")
			}
			if !filepath.IsAbs(c.RemoteWorkerAPI.SecretFile) || strings.TrimSpace(c.RemoteWorkerAPI.SecretFile) == "" || strings.ContainsRune(c.RemoteWorkerAPI.SecretFile, 0) {
				return errors.New("remote_worker_api.secret_file must be an absolute path")
			}
			if file := c.RemoteWorkerAPI.CertificateFile; file != "" && (!filepath.IsAbs(file) || strings.ContainsRune(file, 0)) {
				return errors.New("remote_worker_api.certificate_file must be an absolute path")
			}
		} else if c.RemoteWorkerAPI.CertificateFile != "" {
			return errors.New("remote_worker_api.certificate_file requires remote_worker_api.enabled")
		} else if c.RemoteWorkerAPI.SecretFile != "" {
			return errors.New("remote_worker_api.secret_file requires remote_worker_api.enabled")
		}
	}
	if c.WorkerController != nil {
		controller := c.WorkerController
		parsed, err := url.Parse(controller.BaseURL)
		if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") || strings.ContainsRune(controller.BaseURL, 0) {
			return errors.New("worker_controller.base_url must be an HTTPS origin URL")
		}
		for _, path := range []struct{ name, value string }{{"client_cert_file", controller.ClientCertFile}, {"client_key_file", controller.ClientKeyFile}, {"server_ca_file", controller.ServerCAFile}} {
			if !filepath.IsAbs(path.value) || strings.TrimSpace(path.value) == "" || strings.ContainsRune(path.value, 0) {
				return fmt.Errorf("worker_controller.%s must be an absolute path", path.name)
			}
		}
	}
	if c.Provider.Backend != "" && c.Provider.Backend != ProviderBackendGitHub && c.Provider.Backend != ProviderBackendGitLab {
		return errors.New("provider.backend must be github or gitlab when configured")
	}
	if err := c.Provider.validateServer(); err != nil {
		return err
	}
	if c.Provider.Backend != "" {
		if !filepath.IsAbs(c.Provider.TokenFile) || strings.TrimSpace(c.Provider.TokenFile) == "" || strings.ContainsRune(c.Provider.TokenFile, 0) {
			return errors.New("provider.token_file must be an absolute path")
		}
		if !validBranchName(c.Provider.BaseBranch) {
			return errors.New("provider.base_branch must be a valid branch name")
		}
		if len(c.Provider.Repositories) != len(c.Repositories) {
			return errors.New("provider.repositories must map every configured repository alias")
		}
		for alias, repo := range c.Provider.Repositories {
			if _, ok := c.Repositories[alias]; !ok || !c.Provider.validRepository(repo) {
				if c.Provider.Backend == ProviderBackendGitLab {
					return errors.New("provider.repositories must map configured aliases to valid GitLab project paths such as group/subgroup/project")
				}
				return errors.New("provider.repositories must map configured aliases to valid owner/repository names")
			}
		}
	} else if c.Provider.TokenFile != "" || c.Provider.BaseBranch != "" || len(c.Provider.Repositories) != 0 {
		return errors.New("provider settings require provider.backend github or gitlab")
	}
	if err := validateListenAddress(c.ListenAddress); err != nil {
		return err
	}
	if c.WorkerListener != nil {
		if c.Persistence.Backend == PersistenceBackendMemory {
			return errors.New("worker_listener requires SQLite or PostgreSQL persistence")
		}
		listener := c.WorkerListener
		maxClientCertLifetime, err := time.ParseDuration(listener.MaxClientCertLifetime)
		if err != nil || maxClientCertLifetime <= 0 {
			return errors.New("worker_listener.max_client_cert_lifetime must be a positive duration")
		}
		if err := validateListenAddress(listener.ListenAddress); err != nil {
			return fmt.Errorf("worker_listener.%w", err)
		}
		if listener.ListenAddress == c.ListenAddress {
			return errors.New("worker_listener.listen_address must be distinct from listen_address")
		}
		for _, path := range []struct{ name, value string }{{"server_cert_file", listener.ServerCertFile}, {"server_key_file", listener.ServerKeyFile}, {"client_ca_file", listener.ClientCAFile}} {
			if !filepath.IsAbs(path.value) || strings.TrimSpace(path.value) == "" || strings.ContainsRune(path.value, 0) {
				return fmt.Errorf("worker_listener.%s must be an absolute path", path.name)
			}
		}
		if listener.MappingFile != "" && (!filepath.IsAbs(listener.MappingFile) || strings.TrimSpace(listener.MappingFile) == "" || strings.ContainsRune(listener.MappingFile, 0)) {
			return errors.New("worker_listener.mapping_file must be an absolute path")
		}
		if listener.MappingFile == "" && len(listener.Certificates) == 0 {
			return errors.New("worker_listener requires mapping_file")
		}
		if listener.MappingFile != "" && len(listener.Certificates) != 0 {
			return errors.New("worker_listener must not combine mapping_file and certificates")
		}
		fingerprints := make(map[string]struct{}, len(listener.Certificates))
		hasEnabledCertificate := false
		for index, certificate := range listener.Certificates {
			if !principalIDPattern.MatchString(certificate.PrincipalID) || certificate.PrincipalID == "legacy-shared" {
				return fmt.Errorf("worker_listener.certificates[%d].principal_id is invalid", index)
			}
			if !workerCertificateFingerprintPattern.MatchString(certificate.SHA256) {
				return fmt.Errorf("worker_listener.certificates[%d] requires a lowercase SHA-256 fingerprint", index)
			}
			if _, ok := fingerprints[certificate.SHA256]; ok {
				return errors.New("worker_listener contains duplicate certificate fingerprints")
			}
			fingerprints[certificate.SHA256] = struct{}{}
			hasEnabledCertificate = hasEnabledCertificate || certificate.Enabled
		}
		if listener.MappingFile == "" && !hasEnabledCertificate {
			return errors.New("worker_listener requires at least one enabled certificate mapping")
		}
	}
	if c.GitHubWebhook.Enabled() {
		if c.Persistence.Backend != PersistenceBackendPostgres {
			return errors.New("github_webhook requires PostgreSQL persistence")
		}
		if len(c.GitHubWebhook.Generations) != len(c.GitHubWebhook.Sources) {
			return errors.New("github_webhook.owner_generations must map every configured source")
		}
		for source, generation := range c.GitHubWebhook.Generations {
			if _, ok := c.GitHubWebhook.Sources[source]; !ok || generation < 1 {
				return errors.New("github_webhook.owner_generations must map every configured source to a positive generation")
			}
		}
		if !filepath.IsAbs(c.GitHubWebhook.SecretFile) || strings.TrimSpace(c.GitHubWebhook.SecretFile) == "" || strings.ContainsRune(c.GitHubWebhook.SecretFile, 0) {
			return errors.New("github_webhook.secret_file must be an absolute path")
		}
		if len(c.GitHubWebhook.TriggerLabel) == 0 || len(c.GitHubWebhook.TriggerLabel) > 100 || strings.TrimSpace(c.GitHubWebhook.TriggerLabel) != c.GitHubWebhook.TriggerLabel || strings.ContainsAny(c.GitHubWebhook.TriggerLabel, "\r\n") || strings.IndexFunc(c.GitHubWebhook.TriggerLabel, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return errors.New("github_webhook.trigger_label must be a nonempty exact GitHub label name of at most 100 bytes")
		}
		if len(c.GitHubWebhook.Sources) == 0 || len(c.GitHubWebhook.Sources) != len(c.GitHubWebhook.Owners) {
			return errors.New("github_webhook.sources and owners must map the same configured sources")
		}
		principalIDs := make(map[string]PrincipalConfig, len(c.Principals))
		for _, principal := range c.Principals {
			if principal.Enabled {
				principalIDs[principal.ID] = principal
			}
		}
		seen := map[string]bool{}
		for source, alias := range c.GitHubWebhook.Sources {
			if seen[strings.ToLower(source)] {
				return errors.New("duplicate github_webhook source repository")
			}
			seen[strings.ToLower(source)] = true
			parts := strings.Split(source, "/")
			if len(parts) != 2 || !validGitHubRepository(source) || parts[0] == "." || parts[0] == ".." || parts[1] == "." || parts[1] == ".." {
				return errors.New("github_webhook.sources must use exact owner/repository names")
			}
			if _, ok := c.Repositories[alias]; !ok {
				return errors.New("github_webhook.sources must map to configured repository aliases")
			}
			owner, ok := principalIDs[c.GitHubWebhook.Owners[source]]
			if !ok || !principalIDPattern.MatchString(c.GitHubWebhook.Owners[source]) || owner.ID == "" {
				return errors.New("github_webhook.owners must map each source to an enabled Factory principal")
			}
		}
		for source := range c.GitHubWebhook.Owners {
			if _, ok := c.GitHubWebhook.Sources[source]; !ok {
				return errors.New("github_webhook.owners must map each source to an enabled Factory principal")
			}
		}
	}
	if len(c.Repositories) == 0 {
		return errors.New("repositories must contain at least one alias")
	}
	for alias, root := range c.Repositories {
		if !aliasPattern.MatchString(alias) {
			return fmt.Errorf("repository alias %q is invalid", alias)
		}
		if !filepath.IsAbs(root) || strings.TrimSpace(root) == "" || strings.ContainsRune(root, 0) {
			return fmt.Errorf("repository %q root must be an absolute path", alias)
		}
	}
	if strings.TrimSpace(c.Harness.Executable) == "" || strings.ContainsRune(c.Harness.Executable, 0) || strings.ContainsAny(c.Harness.Executable, "{}") {
		return errors.New("harness executable must be nonempty and contain no placeholders")
	}
	if err := validateHarnessArgs(c.Harness.Args); err != nil {
		return err
	}
	if err := validateVerificationChecks(c.VerificationChecks); err != nil {
		return err
	}
	if c.ParallelSubtasks != nil && c.ParallelSubtasks.MaxConcurrency != nil && (*c.ParallelSubtasks.MaxConcurrency < 1 || *c.ParallelSubtasks.MaxConcurrency > maxParallelSubtasks) {
		return fmt.Errorf("parallel_subtasks.max_concurrency must be between 1 and %d when set", maxParallelSubtasks)
	}
	if c.APIKeyFile != "" && (!filepath.IsAbs(c.APIKeyFile) || strings.TrimSpace(c.APIKeyFile) == "" || strings.ContainsRune(c.APIKeyFile, 0)) {
		return errors.New("api_key_file must be an absolute path")
	}
	principalIDs := make(map[string]struct{}, len(c.Principals))
	hasEnabledOperator := false
	for index, principal := range c.Principals {
		if !principalIDPattern.MatchString(principal.ID) || principal.ID == "legacy-shared" {
			return fmt.Errorf("principals[%d].id is invalid", index)
		}
		if _, exists := principalIDs[principal.ID]; exists {
			return errors.New("principals must not contain duplicate IDs")
		}
		principalIDs[principal.ID] = struct{}{}
		switch principal.Role {
		case "submitter", "operator":
		default:
			return fmt.Errorf("principals[%d].role must be submitter or operator", index)
		}
		if !filepath.IsAbs(principal.TokenFile) || strings.TrimSpace(principal.TokenFile) == "" || strings.ContainsRune(principal.TokenFile, 0) {
			return fmt.Errorf("principals[%d].token_file must be an absolute path", index)
		}
		if err := validatePrincipalDisplayName(principal.DisplayName); err != nil {
			return fmt.Errorf("principals[%d].display_name %v", index, err)
		}
		if principal.Enabled && principal.Role == "operator" {
			hasEnabledOperator = true
		}
	}
	if c.Principals != nil && !hasEnabledOperator && c.APIKeyFile != "" {
		return errors.New("principals must contain at least one enabled operator")
	}
	if c.WebUI.SetupDirectory != "" && (!c.WebUI.Enabled || !filepath.IsAbs(c.WebUI.SetupDirectory) || c.WebUI.PasswordFile != "") {
		return errors.New("web_ui.setup_directory requires enabled web UI, an absolute path, and no password_file")
	}
	if c.WebUI.ModelKeySecretFile != "" && (c.WebUI.SetupDirectory == "" || !filepath.IsAbs(c.WebUI.ModelKeySecretFile) || strings.ContainsRune(c.WebUI.ModelKeySecretFile, 0) || strings.HasPrefix(filepath.Clean(c.WebUI.ModelKeySecretFile), filepath.Clean(c.WebUI.SetupDirectory)+string(filepath.Separator))) {
		return errors.New("web_ui.model_key_secret_file requires web_ui.setup_directory and an absolute path outside it")
	}
	if providers := c.WebUI.SignInProviders; providers != nil {
		if c.WebUI.SetupDirectory == "" || providers.Google == nil && providers.GitHub == nil && providers.OIDC == nil {
			return errors.New("web_ui.sign_in_providers requires web_ui.setup_directory and at least one provider")
		}
		if providers.OIDC != nil && len(providers.OIDC.Issuer) > maxOIDCIssuerBytes {
			return fmt.Errorf("web_ui.sign_in_providers.oidc.issuer must not exceed %d bytes", maxOIDCIssuerBytes)
		}
		for name, provider := range map[string]*SignInProviderConfig{"google": providers.Google, "github": providers.GitHub} {
			if provider != nil && !provider.valid(c.WebUI.SetupDirectory) {
				return fmt.Errorf("web_ui.sign_in_providers.%s requires a client_id and an absolute client_secret_file outside web_ui.setup_directory", name)
			}
		}
	}
	if c.WebUI.PasswordFile != "" && (!c.WebUI.Enabled || !filepath.IsAbs(c.WebUI.PasswordFile) || strings.ContainsRune(c.WebUI.PasswordFile, 0)) {
		return errors.New("web_ui.password_file requires enabled web UI and an absolute path")
	}
	if c.WebUI.LocalReadOnlyPreview {
		host, _, _ := net.SplitHostPort(c.ListenAddress)
		if !c.WebUI.Enabled || !net.ParseIP(host).IsLoopback() {
			return errors.New("web_ui.local_read_only_preview requires web_ui.enabled and a literal loopback listen_address")
		}
	}
	if c.WebUI.Enabled {
		if !principalIDPattern.MatchString(c.WebUI.OperatorID) {
			return errors.New("web_ui.operator_id must identify an enabled named operator")
		}
		found := false
		for _, principal := range c.Principals {
			if principal.ID == c.WebUI.OperatorID && principal.Role == "operator" && principal.Enabled {
				found = true
				break
			}
		}
		if !found {
			return errors.New("web_ui.operator_id must identify an enabled named operator")
		}
	} else if c.WebUI.OperatorID != "" {
		return errors.New("web_ui.operator_id requires web_ui.enabled")
	}
	if c.WorkerID != "" && !postgresWorkerIDPattern.MatchString(c.WorkerID) {
		return errors.New("worker_id must contain only letters, digits, dot, underscore, colon, or hyphen")
	}
	if err := c.Limits.validate(); err != nil {
		return err
	}
	if c.WebResearch != nil {
		if err := c.WebResearch.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func enabledNamedOperator(principals []PrincipalConfig) bool {
	for _, principal := range principals {
		if principal.Enabled && principal.Role == "operator" {
			return true
		}
	}
	return false
}

func validateListenAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || strings.TrimSpace(host) == "" || strings.ContainsAny(host, " \t\r\n") {
		return errors.New("listen_address must be a host:port address")
	}
	var portNumber int
	if _, err := fmt.Sscanf(port, "%d", &portNumber); err != nil || portNumber < 1 || portNumber > 65535 || fmt.Sprintf("%d", portNumber) != port {
		return errors.New("listen_address port must be between 1 and 65535")
	}
	return nil
}

var postgresWorkerIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
var workerCertificateFingerprintPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func boolPointer(value bool) *bool { return &value }

func (c Config) WorkersEnabledValue() bool { return c.WorkersEnabled == nil || *c.WorkersEnabled }

// AutoChecksEnabled reports whether local workers may run the project's own
// checks, found from project files, when no verification_checks are configured.
// A missing auto_checks means enabled.
func (c Config) AutoChecksEnabled() bool { return c.AutoChecks == nil || *c.AutoChecks }

func (c Config) ValidateServerAuth() error {
	if !filepath.IsAbs(c.APIKeyFile) || strings.TrimSpace(c.APIKeyFile) == "" || strings.ContainsRune(c.APIKeyFile, 0) || !enabledNamedOperator(c.Principals) {
		return errors.New("REST server config requires api_key_file and at least one enabled named operator")
	}
	return nil
}

var providerBranchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
var providerRepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func validBranchName(value string) bool {
	return providerBranchPattern.MatchString(value) && !strings.Contains(value, "..") && !strings.Contains(value, "//")
}
func validGitHubRepository(value string) bool {
	return providerRepositoryPattern.MatchString(value) && !strings.Contains(value, "..")
}

func validateVerificationChecks(checks [][]string) error {
	if len(checks) > maxVerificationChecks {
		return fmt.Errorf("verification_checks must contain at most %d commands", maxVerificationChecks)
	}
	for index, check := range checks {
		if len(check) == 0 || len(check) > maxVerificationArgs || strings.TrimSpace(check[0]) == "" {
			return fmt.Errorf("verification check %d must contain an executable and at most %d arguments", index, maxVerificationArgs)
		}
		totalBytes := 0
		for _, arg := range check {
			if strings.TrimSpace(arg) == "" || strings.ContainsRune(arg, 0) {
				return fmt.Errorf("verification check %d contains an empty or invalid argument", index)
			}
			totalBytes += len(arg)
		}
		if totalBytes > maxVerificationBytes {
			return fmt.Errorf("verification check %d exceeds %d bytes", index, maxVerificationBytes)
		}
	}
	return nil
}

func validateHarnessArgs(args []string) error {
	if len(args) == 0 {
		return errors.New("harness args must not be empty")
	}
	counts := map[string]int{"{task}": 0, "{system_prompt}": 0}
	for index, arg := range args {
		if strings.ContainsRune(arg, 0) {
			return fmt.Errorf("harness argument %d contains NUL", index)
		}
		remaining := arg
		for _, placeholder := range []string{"{task}", "{system_prompt}"} {
			counts[placeholder] += strings.Count(remaining, placeholder)
			remaining = strings.ReplaceAll(remaining, placeholder, "")
		}
		if strings.ContainsAny(remaining, "{}") {
			return fmt.Errorf("harness argument %d contains an unsupported placeholder", index)
		}
	}
	if counts["{task}"] != 1 || counts["{system_prompt}"] != 1 {
		return errors.New("harness args must contain {task} and {system_prompt} exactly once each")
	}
	return nil
}

func (l Limits) validate() error {
	if l.RequestBodyBytes < 1 || l.RequestBodyBytes > maxRequestBodyBytes {
		return fmt.Errorf("limits.request_body_bytes must be between 1 and %d", maxRequestBodyBytes)
	}
	if l.TaskBytes < 1 || l.TaskBytes > maxTaskBytes || l.TaskBytes > l.RequestBodyBytes {
		return fmt.Errorf("limits.task_bytes must be positive, at most %d, and no greater than request_body_bytes", maxTaskBytes)
	}
	if l.QueueCapacity < 1 || l.QueueCapacity > maxQueueCapacity {
		return fmt.Errorf("limits.queue_capacity must be between 1 and %d", maxQueueCapacity)
	}
	if l.Workers < 1 || l.Workers > maxWorkers {
		return fmt.Errorf("limits.workers must be between 1 and %d", maxWorkers)
	}
	timeout, err := time.ParseDuration(l.JobTimeout)
	if err != nil || timeout <= 0 || timeout > maxJobTimeout {
		return fmt.Errorf("limits.job_timeout must be positive and no greater than %s", maxJobTimeout)
	}
	if l.MaxRecords < 1 || l.MaxRecords > maxRecords {
		return fmt.Errorf("limits.max_records must be between 1 and %d", maxRecords)
	}
	if l.MaxEventsPerJob < 1 || l.MaxEventsPerJob > maxEventsPerJob {
		return fmt.Errorf("limits.max_events_per_job must be between 1 and %d", maxEventsPerJob)
	}
	if l.RegistryBytes < 1 || l.RegistryBytes > maxRegistryBytes {
		return fmt.Errorf("limits.registry_bytes must be between 1 and %d", maxRegistryBytes)
	}
	if l.HarnessOutput < 1 || l.HarnessOutput > maxHarnessOutput {
		return fmt.Errorf("limits.harness_output_bytes must be between 1 and %d", maxHarnessOutput)
	}
	return nil
}

func validateConfigJSON(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := consumeConfigJSONValue(decoder, ""); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("expected one JSON value")
	}
	return nil
}

func (p OIDCConfig) Valid(setupDirectory string) bool {
	return len(p.Issuer) <= maxOIDCIssuerBytes && p.SignInProviderConfig.valid(setupDirectory) && strings.TrimSpace(p.Name) != "" && len(p.Name) <= 128 && printable(p.Name)
}

func (p SignInProviderConfig) valid(setupDirectory string) bool {
	if p.ClientID == "" || len(p.ClientID) > 256 || strings.IndexFunc(p.ClientID, func(r rune) bool { return r <= ' ' || r >= 0x7f }) >= 0 {
		return false
	}
	return filepath.IsAbs(p.ClientSecretFile) && !strings.ContainsRune(p.ClientSecretFile, 0) && !strings.HasPrefix(filepath.Clean(p.ClientSecretFile), filepath.Clean(setupDirectory)+string(filepath.Separator))
}

func consumeConfigJSONValue(decoder *json.Decoder, parent string) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	if token == nil {
		return errors.New("null values are not allowed")
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := keyToken.(string)
			if !ok {
				return errors.New("invalid JSON key")
			}
			if _, duplicate := seen[key]; duplicate {
				return errors.New("duplicate JSON key")
			}
			seen[key] = struct{}{}
			if !configFieldAllowed(parent, key) {
				return errors.New("unknown JSON field")
			}
			child := configChild(key)
			if parent == "sign_in_providers" && key == "oidc" {
				child = "oidc"
			} else if parent == "sign_in_providers" {
				child = "sign_in_provider"
			}
			if err := consumeConfigJSONValue(decoder, child); err != nil {
				if child == "file_store" {
					return errFileStoreSchema
				}
				return err
			}
		}
		_, err = decoder.Token()
		return err
	case '[':
		for decoder.More() {
			if err := consumeConfigJSONValue(decoder, parent); err != nil {
				return err
			}
		}
		_, err = decoder.Token()
		return err
	default:
		return errors.New("invalid JSON delimiter")
	}
}

func configFieldAllowed(parent, key string) bool {
	var fields map[string]struct{}
	switch parent {
	case "":
		fields = map[string]struct{}{"mode": {}, "execution": {}, "listen_address": {}, "repositories": {}, "harness": {}, "verification_checks": {}, "auto_checks": {}, "parallel_subtasks": {}, "api_key_file": {}, "principals": {}, "file_store": {}, "persistence": {}, "provider": {}, "web_ui": {}, "worker_listener": {}, "worker_controller": {}, "remote_worker_api": {}, "github_webhook": {}, "work_copy_days": {}, "workers_enabled": {}, "worker_id": {}, "limits": {}, "web_research": {}}
	case "execution":
		fields = map[string]struct{}{"mode": {}}
	case "harness":
		fields = map[string]struct{}{"executable": {}, "args": {}}
	case "parallel_subtasks":
		fields = map[string]struct{}{"enabled": {}, "max_concurrency": {}}
	case "principals":
		fields = map[string]struct{}{"id": {}, "role": {}, "token_file": {}, "enabled": {}, "display_name": {}}
	case "file_store":
		fields = map[string]struct{}{"kind": {}, "path": {}, "endpoint": {}, "bucket": {}, "region": {}, "prefix": {}, "access_key_id_file": {}, "secret_access_key_file": {}, "ca_file": {}, "allow_http": {}}
	case "persistence":
		fields = map[string]struct{}{"backend": {}, "path": {}, "dsn": {}, "dsn_file": {}}
	case "web_ui":
		fields = map[string]struct{}{"enabled": {}, "operator_id": {}, "local_read_only_preview": {}, "password_file": {}, "setup_directory": {}, "model_key_secret_file": {}, "sign_in_providers": {}}
	case "sign_in_providers":
		fields = map[string]struct{}{"google": {}, "github": {}, "oidc": {}}
	case "oidc":
		fields = map[string]struct{}{"name": {}, "issuer": {}, "client_id": {}, "client_secret_file": {}}
	case "sign_in_provider":
		fields = map[string]struct{}{"client_id": {}, "client_secret_file": {}}
	case "worker_listener":
		fields = map[string]struct{}{"listen_address": {}, "max_client_cert_lifetime": {}, "server_cert_file": {}, "server_key_file": {}, "client_ca_file": {}, "mapping_file": {}, "certificates": {}}
	case "worker_controller":
		fields = map[string]struct{}{"base_url": {}, "client_cert_file": {}, "client_key_file": {}, "server_ca_file": {}}
	case "remote_worker_api":
		fields = map[string]struct{}{"enabled": {}, "secret_file": {}, "certificate_file": {}}
	case "github_webhook":
		fields = map[string]struct{}{"secret_file": {}, "trigger_label": {}, "sources": {}, "owners": {}, "owner_generations": {}}
	case "github_webhook_sources", "github_webhook_owners", "github_webhook_owner_generations":
		return validGitHubRepository(key)
	case "certificates":
		fields = map[string]struct{}{"sha256": {}, "principal_id": {}, "enabled": {}}
	case "provider":
		if key == "backend" || key == "token_file" || key == "base_branch" || key == "base_url" || key == "ca_file" {
			return true
		}
		if key == "repositories" {
			return true
		}
	case "web_research":
		fields = map[string]struct{}{"enabled": {}, "kind": {}, "search_url": {}, "max_searches": {}, "max_pages": {}}
	case "limits":
		fields = map[string]struct{}{"request_body_bytes": {}, "task_bytes": {}, "queue_capacity": {}, "workers": {}, "max_records": {}, "max_events_per_job": {}, "registry_bytes": {}, "job_timeout": {}, "harness_output_bytes": {}}
	case "repositories":
		return aliasPattern.MatchString(key)
	default:
		return true
	}
	_, ok := fields[key]
	return ok
}

func validateParallelSubtasksConfig(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return errors.New("invalid root object")
	}
	value, exists := fields["parallel_subtasks"]
	if !exists {
		return nil
	}
	var parallel map[string]json.RawMessage
	if err := json.Unmarshal(value, &parallel); err != nil {
		return errors.New("parallel_subtasks must be an object")
	}
	if concurrency, exists := parallel["max_concurrency"]; exists && bytes.Equal(bytes.TrimSpace(concurrency), []byte("null")) {
		return errors.New("parallel_subtasks.max_concurrency must be an integer when set")
	}
	return nil
}

func validateRequiredConfigFields(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return errors.New("invalid root object")
	}
	for _, field := range []string{"mode", "repositories", "harness"} {
		if _, ok := fields[field]; !ok {
			return fmt.Errorf("required field %q is missing", field)
		}
	}
	var harness map[string]json.RawMessage
	if err := json.Unmarshal(fields["harness"], &harness); err != nil {
		return errors.New("harness must be an object")
	}
	for _, field := range []string{"executable", "args"} {
		if _, ok := harness[field]; !ok {
			return fmt.Errorf("required harness field %q is missing", field)
		}
	}
	if raw, exists := fields["file_store"]; exists {
		var settings map[string]json.RawMessage
		if json.Unmarshal(raw, &settings) != nil {
			return errFileStoreSchema
		}
		var kind string
		if json.Unmarshal(settings["kind"], &kind) != nil {
			return errors.New("file_store.kind is required")
		}
		for field := range settings {
			if field != "kind" && (kind == "folder" && field != "path" || kind == "s3" && field == "path") {
				return fmt.Errorf("file_store.%s does not apply to this kind", field)
			}
		}
	}
	if raw, exists := fields["execution"]; exists {
		var execution map[string]json.RawMessage
		if err := json.Unmarshal(raw, &execution); err != nil {
			return errors.New("execution must be an object")
		}
		if _, exists := execution["mode"]; !exists {
			return errors.New("required execution field \"mode\" is missing")
		}
	}
	if raw, exists := fields["web_ui"]; exists {
		var webUI map[string]json.RawMessage
		if err := json.Unmarshal(raw, &webUI); err != nil {
			return errors.New("web_ui must be an object")
		}
		if _, exists := webUI["enabled"]; !exists {
			return errors.New("required web_ui field \"enabled\" is missing")
		}
		var enabled bool
		_ = json.Unmarshal(webUI["enabled"], &enabled)
		if enabled {
			if _, exists := webUI["operator_id"]; !exists {
				return errors.New("required web_ui field \"operator_id\" is missing")
			}
		}
	}
	var principals []map[string]json.RawMessage
	if raw, exists := fields["principals"]; exists {
		if err := json.Unmarshal(raw, &principals); err != nil {
			return errors.New("principals must be an array")
		}
	}
	for index, principal := range principals {
		for _, field := range []string{"id", "role", "token_file", "enabled"} {
			if _, ok := principal[field]; !ok {
				return fmt.Errorf("required principal %d field %q is missing", index, field)
			}
		}
		if raw, ok := principal["display_name"]; ok && string(raw) == `""` {
			return fmt.Errorf("principal %d field \"display_name\" must not be empty; omit it to show the principal ID", index)
		}
	}
	if raw, exists := fields["remote_worker_api"]; exists {
		var remoteAPI map[string]json.RawMessage
		if err := json.Unmarshal(raw, &remoteAPI); err != nil || remoteAPI == nil {
			return errors.New("remote_worker_api must be an object")
		}
		if _, exists := remoteAPI["enabled"]; !exists {
			return errors.New("required remote_worker_api field \"enabled\" is missing")
		}
		var enabled bool
		if err := json.Unmarshal(remoteAPI["enabled"], &enabled); err != nil {
			return errors.New("remote_worker_api.enabled must be a boolean")
		}
		if enabled {
			if _, exists := remoteAPI["secret_file"]; !exists {
				return errors.New("required remote_worker_api field \"secret_file\" is missing when enabled")
			}
		}
	}
	if raw, exists := fields["worker_controller"]; exists {
		var controller map[string]json.RawMessage
		if err := json.Unmarshal(raw, &controller); err != nil {
			return errors.New("worker_controller must be an object")
		}
		for _, field := range []string{"base_url", "client_cert_file", "client_key_file", "server_ca_file"} {
			if _, ok := controller[field]; !ok {
				return fmt.Errorf("required worker_controller field %q is missing", field)
			}
		}
	}
	if raw, exists := fields["worker_listener"]; exists {
		var listener map[string]json.RawMessage
		if err := json.Unmarshal(raw, &listener); err != nil {
			return errors.New("worker_listener must be an object")
		}
		for _, field := range []string{"listen_address", "max_client_cert_lifetime", "server_cert_file", "server_key_file", "client_ca_file"} {
			if _, ok := listener[field]; !ok {
				return fmt.Errorf("required worker_listener field %q is missing", field)
			}
		}
		if _, hasMappingFile := listener["mapping_file"]; !hasMappingFile {
			if _, hasCertificates := listener["certificates"]; !hasCertificates {
				return errors.New("worker_listener requires mapping_file")
			}
		}
		var certificates []map[string]json.RawMessage
		if raw, exists := listener["certificates"]; exists {
			if err := json.Unmarshal(raw, &certificates); err != nil {
				return errors.New("worker_listener.certificates must be an array")
			}
		}
		for index, certificate := range certificates {
			for _, field := range []string{"sha256", "principal_id", "enabled"} {
				if _, ok := certificate[field]; !ok {
					return fmt.Errorf("required worker_listener certificate %d field %q is missing", index, field)
				}
			}
		}
	}
	return nil
}

func configChild(key string) string {
	switch key {
	case "harness", "limits", "parallel_subtasks", "principals", "persistence", "file_store", "provider", "web_ui", "sign_in_providers", "worker_listener", "worker_controller", "remote_worker_api", "github_webhook", "certificates", "repositories", "verification_checks", "execution", "web_research":
		return key
	case "sources":
		return "github_webhook_sources"
	case "owners":
		return "github_webhook_owners"
	case "owner_generations":
		return "github_webhook_owner_generations"
	default:
		return ""
	}
}
