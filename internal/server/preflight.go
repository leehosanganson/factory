package restserver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CheckLocalPrerequisites inspects configured local files and repository metadata
// without creating files, opening listeners/databases, or contacting providers.
// Returned messages contain config field names only.
func CheckLocalPrerequisites(config Config) []string {
	var issues []string
	if config.GitHubWebhook.Enabled() && config.Persistence.Backend != PersistenceBackendPostgres {
		issues = append(issues, "github_webhook requires PostgreSQL persistence")
	}
	if _, err := LoadAPIKey(config.APIKeyFile); err != nil {
		issues = append(issues, "api_key_file: unavailable or invalid")
	}
	for _, principal := range config.Principals {
		if principal.Enabled {
			if _, err := loadPrincipalTokenDigest(principal.TokenFile, principal.ID); err != nil {
				issues = append(issues, "principals: unavailable or invalid token verifier")
				break
			}
		}
	}
	if config.WebUI.PasswordFile != "" {
		if _, err := LoadPasswordAccounts(config.WebUI.PasswordFile, config.Principals, config.WebUI.OperatorID); err != nil {
			issues = append(issues, "web_ui.password_file: unavailable or invalid")
		}
	}
	if config.WebUI.ModelKeySecretFile != "" {
		if _, err := LoadModelKeySecret(config.WebUI.ModelKeySecretFile); err != nil {
			issues = append(issues, "web_ui.model_key_secret_file: unavailable or invalid")
		}
	}
	if providers := config.WebUI.SignInProviders; providers != nil {
		for _, provider := range []struct {
			name   string
			config *SignInProviderConfig
		}{{"google", providers.Google}, {"github", providers.GitHub}} {
			if provider.config == nil {
				continue
			}
			if _, err := LoadSignInClientSecret(provider.config.ClientSecretFile); err != nil {
				issues = append(issues, "web_ui.sign_in_providers."+provider.name+".client_secret_file: unavailable or invalid")
			}
		}
	}
	if config.GitHubWebhook.Enabled() {
		if _, err := LoadWebhookSecret(config.GitHubWebhook.SecretFile); err != nil {
			issues = append(issues, "github_webhook.secret_file: unavailable or invalid")
		}
	}
	if config.RemoteWorkerAPI != nil && config.RemoteWorkerAPI.Enabled {
		if _, err := LoadRemoteWorkerSecret(config.RemoteWorkerAPI.SecretFile); err != nil {
			issues = append(issues, "remote_worker_api.secret_file: unavailable or invalid")
		}
		if file := config.RemoteWorkerAPI.CertificateFile; file != "" {
			if _, err := CertificateFingerprint(file); err != nil {
				issues = append(issues, "remote_worker_api.certificate_file: unavailable or invalid")
			}
		}
	}
	if config.Persistence.Backend == PersistenceBackendSQLite {
		if err := checkSQLitePathMetadata(config.Persistence.Path); err != nil {
			issues = append(issues, "persistence.path: unavailable or unsafe")
		}
	}
	if config.Persistence.DSNFile != "" {
		if _, err := LoadPostgresDSN(config.Persistence.DSNFile); err != nil {
			issues = append(issues, "persistence.dsn_file: unavailable or invalid")
		}
	}
	if config.WorkersEnabledValue() {
		if config.Provider.Backend != "" {
			if _, err := LoadProviderToken(config.Provider.TokenFile); err != nil {
				issues = append(issues, "provider.token_file: unavailable or invalid")
			}
		}
		if config.Provider.CAFile != "" {
			if _, err := LoadProviderCA(config.Provider.CAFile); err != nil {
				issues = append(issues, "provider.ca_file: unavailable or invalid")
			}
		}
		if err := config.ValidateRepositoryRoots(); err != nil {
			issues = append(issues, "repositories: local checkout validation failed")
		}
		if _, err := exec.LookPath(config.Harness.Executable); err != nil {
			issues = append(issues, "harness.executable: not found")
		}
	}
	return issues
}

func checkSQLitePathMetadata(path string) error {
	if !filepath.IsAbs(path) || strings.TrimSpace(path) == "" {
		return errors.New("invalid database path")
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil || !parent.IsDir() || parent.Mode().Perm()&0o077 != 0 {
		return errors.New("database parent is unavailable or not private")
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return errors.New("database file is unavailable or unsafe")
	}
	return nil
}
