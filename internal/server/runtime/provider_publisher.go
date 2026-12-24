package runtime

import (
	"errors"
	"net/http"
	"path/filepath"
	"time"

	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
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
