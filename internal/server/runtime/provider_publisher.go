package runtime

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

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

// minRedactedPassword keeps a password that is a common word from hiding that word everywhere.
const minRedactedPassword = 8

// redactServerSecrets returns a function that hides the secrets a server or a separate worker process
// holds as text: the provider token and the database password. It holds API keys only as hashes.
func redactServerSecrets(config restserver.Config) func(string) string {
	secrets := []string{providerToken(config.Provider)}
	if dsn, err := url.Parse(config.Persistence.DSN); err == nil && dsn.User != nil {
		if password, _ := dsn.User.Password(); len(password) >= minRedactedPassword {
			_, encoded, _ := strings.Cut(dsn.User.String(), ":")
			secrets = append(secrets, password, encoded)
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
