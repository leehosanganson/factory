package restserver

import (
	"crypto/x509"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"syscall"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	ProviderBackendGitHub = restjobs.ProviderGitHub
	ProviderBackendGitLab = restjobs.ProviderGitLab
	DefaultGitLabBaseURL  = "https://gitlab.com"
	providerCAFileLimit   = 1 << 20
)

// GitLabBaseURL is the configured GitLab origin without a trailing slash, or
// https://gitlab.com when none is set.
func (p ProviderConfig) GitLabBaseURL() string {
	if p.BaseURL == "" {
		return DefaultGitLabBaseURL
	}
	return strings.TrimSuffix(p.BaseURL, "/")
}

// RemotePublicationPolicy binds an alias to this process's trusted target.
func (p ProviderConfig) RemotePublicationPolicy(alias string) restjobs.RemotePublicationPolicy {
	policy := restjobs.RemotePublicationPolicy{Provider: p.Backend, Repository: p.Repositories[alias], BaseBranch: p.BaseBranch}
	if p.Backend == ProviderBackendGitLab {
		policy.BaseURL = p.GitLabBaseURL()
	}
	return policy
}

// validateServer checks base_url and ca_file, which only a GitLab backend uses.
func (p ProviderConfig) validateServer() error {
	if p.Backend != ProviderBackendGitLab {
		if p.BaseURL != "" || p.CAFile != "" {
			return errors.New("provider.base_url and provider.ca_file require provider.backend gitlab")
		}
		return nil
	}
	if p.BaseURL != "" && !validGitLabBaseURL(p.BaseURL) {
		return errors.New("provider.base_url must be an HTTPS origin such as https://gitlab.example.com, with no path")
	}
	if p.CAFile != "" && (!filepath.IsAbs(p.CAFile) || strings.TrimSpace(p.CAFile) == "" || strings.ContainsRune(p.CAFile, 0)) {
		return errors.New("provider.ca_file must be an absolute path")
	}
	return nil
}

func (p ProviderConfig) validRepository(repository string) bool {
	if p.Backend == ProviderBackendGitLab {
		return restjobs.ValidGitLabProjectPath(repository)
	}
	return validGitHubRepository(repository)
}

// validGitLabBaseURL accepts an HTTPS origin, with an optional trailing slash,
// and nothing else: no user, path prefix, query or fragment.
func validGitLabBaseURL(raw string) bool {
	return restjobs.ValidGitLabOrigin(strings.TrimSuffix(raw, "/"))
}

// LoadProviderCA returns the system roots plus the certificates in path, a PEM
// file that must be a regular file no one but its owner can change. The CA is
// public, so any owner is accepted, but a symbolic link is followed only to a
// root-owned file, as for operator secret files (see OpenSecretFile).
func LoadProviderCA(path string) (*x509.CertPool, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("provider CA file path must be absolute")
	}
	file, info, viaSymlink, err := openNoFollowOrLink(path)
	if err != nil {
		return nil, errors.New("open provider CA file")
	}
	defer file.Close()
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 || (viaSymlink && stat.Uid != 0) {
		return nil, errors.New("provider CA file must be a regular file that only its owner can change")
	}
	data, err := io.ReadAll(io.LimitReader(file, providerCAFileLimit+1))
	if err != nil || len(data) > providerCAFileLimit {
		return nil, errors.New("provider CA file is unreadable or too large")
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(data) {
		return nil, errors.New("provider CA file has no PEM certificate")
	}
	return pool, nil
}
