package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
)

// newProviderPublisher builds the publisher for the configured provider
// backend, or nil when no backend is configured. The server, the PostgreSQL
// Worker, and the remote Worker all use it.
func newProviderPublisher(config restserver.ProviderConfig) (restprovider.Publisher, error) {
	switch config.Backend {
	case "":
		return nil, nil
	case restserver.ProviderBackendGitHub:
		token, err := restserver.LoadProviderToken(config.TokenFile)
		if err != nil {
			return nil, err
		}
		return restprovider.NewGitHubPublisherWithTokenPush(token.Value(), &http.Client{Timeout: 20 * time.Second}, restprovider.GitPushBranchWithToken), nil
	case restserver.ProviderBackendGitLab:
		token, err := restserver.LoadProviderToken(config.TokenFile)
		if err != nil {
			return nil, err
		}
		gitLab := restprovider.GitLabConfig{BaseURL: config.GitLabBaseURL(), Token: token.Value(), CAFile: config.CAFile, Timeout: 20 * time.Second}
		if config.CAFile != "" {
			pool, err := restserver.LoadProviderCA(config.CAFile)
			if err != nil {
				return nil, errors.New("configured GitLab CA file is unavailable or invalid")
			}
			gitLab.RootCAs = pool
		}
		return restprovider.NewGitLabPublisher(gitLab)
	default:
		return nil, errors.New("configured provider backend is unsupported")
	}
}

// providerToken is the token newProviderPublisher uses, so that what a check
// prints can be cleared of it. It is "" when no provider is configured.
func providerToken(config restserver.ProviderConfig) string {
	if config.Backend == "" {
		return ""
	}
	token, err := restserver.LoadProviderToken(config.TokenFile)
	if err != nil {
		return ""
	}
	return token.Value()
}

// minRedactedSecret keeps a password that is a common word from hiding that word everywhere.
const minRedactedSecret = 8

// redactServerSecrets returns a function that hides the secrets a server or a separate worker process
// is configured with: the provider token, the API key, the webhook, sign-in, Worker API and model key
// secrets, and the database password. Sign-in passwords and teammates' tokens are stored only as hashes.
func redactServerSecrets(config restserver.Config) func(string) string {
	var secrets []string
	add := func(secret string) {
		if len(secret) >= minRedactedSecret && !slices.Contains(secrets, secret) {
			secrets = append(secrets, secret)
		}
	}
	add(providerToken(config.Provider))
	files := []string{config.APIKeyFile, config.WebUI.ModelKeySecretFile}
	if providers := config.WebUI.SignInProviders; providers != nil {
		if providers.OIDC != nil && providers.OIDC.Valid(config.WebUI.SetupDirectory) {
			files = append(files, providers.OIDC.ClientSecretFile)
		}
		for _, provider := range []*restserver.SignInProviderConfig{providers.Google, providers.GitHub} {
			if provider != nil {
				files = append(files, provider.ClientSecretFile)
			}
		}
	}
	for _, file := range files {
		if token, err := restserver.LoadProviderToken(file); err == nil {
			add(token.Value())
		}
	}
	if secret, err := restserver.LoadWebhookSecret(config.GitHubWebhook.SecretFile); err == nil {
		add(string(secret.Value()))
	}
	if config.RemoteWorkerAPI != nil {
		if secret, err := restserver.LoadRemoteWorkerSecret(config.RemoteWorkerAPI.SecretFile); err == nil {
			add(string(secret.Value()))
		}
	}
	if config.Persistence.DSN != "" {
		// The address can hold the password before its host or as a parameter, and escapes it in either place.
		if dsn, err := pgconn.ParseConfig(config.Persistence.DSN); err == nil && len(dsn.Password) >= minRedactedSecret {
			_, user, _ := strings.Cut(url.UserPassword("", dsn.Password).String(), ":")
			for _, form := range []string{dsn.Password, user, url.QueryEscape(dsn.Password)} {
				add(form)
			}
		}
	}
	return func(text string) string {
		for _, secret := range secrets {
			text = redactSecret(text, secret)
		}
		return text
	}
}

// serverChecks is what the all-in-one server and a separate worker process share: how to hide their
// secrets in what a check prints, and how to run a project's own checks with that.
func serverChecks(config restserver.Config, store any, resultsBase string) (func(string) string, func(context.Context, restjobs.Snapshot, string) (restworker.ProjectCheckResult, error)) {
	redact := redactServerSecrets(config)
	return redact, projectChecks(config.AutoChecksEnabled(), savedProjectChecks(store), filepath.Join(resultsBase, "check-cache"), redact)
}

// providerUnavailable is the startup error when the provider check fails.
func providerUnavailable(backend string) error {
	if backend == restserver.ProviderBackendGitLab {
		return errors.New("configured GitLab provider is unavailable")
	}
	return errors.New("configured GitHub provider is unavailable")
}

// connectedGitHubFile is the setup file for connected GitHub projects, or ""
// when they are off. Connected projects always publish to GitHub, so a server
// whose provider backend is GitLab does not offer them.
func connectedGitHubFile(config restserver.Config, modelKeysFile, name string) string {
	if modelKeysFile == "" || config.Provider.Backend == restserver.ProviderBackendGitLab {
		return ""
	}
	return filepath.Join(config.WebUI.SetupDirectory, name)
}
