package runtime

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	restprovider "github.com/leehosanganson/factory/internal/provider"
)

// remoteWorkerGitLinkProject is a public link project the Controller assigned
// with a claim. It carries no credential and no publication policy.
type remoteWorkerGitLinkProject struct {
	Alias string `json:"alias"`
	URL   string `json:"url"`
}

func validRemoteWorkerGitLinkProject(project remoteWorkerGitLinkProject) bool {
	normalized, ok := restprovider.NormalizeGitLinkURL(project.URL)
	return remoteProjectAliasPattern.MatchString(project.Alias) && ok && normalized == project.URL
}

// prepareGitLinkProject copies a link project into <projects root>/<alias>.
// Every attempt copies it again, so no file from an earlier attempt can reach
// this one. The copy goes to a temporary directory first, so an interrupted
// copy never leaves a half-made alias directory behind.
func prepareGitLinkProject(ctx context.Context, project remoteWorkerGitLinkProject) (string, error) {
	if !validRemoteWorkerGitLinkProject(project) {
		return "", errors.New("project claim is invalid")
	}
	root, err := remoteProjectsRoot()
	if err != nil {
		return "", errors.New("project directory is unavailable")
	}
	path := filepath.Join(root, project.Alias)
	if rel, err := filepath.Rel(root, path); err != nil || rel != project.Alias {
		return "", errors.New("project directory escapes the projects root")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", errors.New("project directory is unavailable")
	}
	unlock := lockRemoteProject(project.Alias)
	defer unlock()
	if err := os.RemoveAll(path); err != nil {
		return "", errors.New("project directory could not be cleared")
	}
	staging, err := os.MkdirTemp(root, ".clone-"+project.Alias+"-")
	if err != nil {
		return "", errors.New("project clone could not start")
	}
	defer os.RemoveAll(staging)
	copied := filepath.Join(staging, "repository")
	if err := restprovider.CloneGitLink(ctx, project.URL, copied); err != nil {
		return "", err
	}
	if err := os.Rename(copied, path); err != nil {
		return "", errors.New("project clone could not be placed")
	}
	return path, nil
}
