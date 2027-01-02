package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// secretIgnores keeps secret-looking files and dependency folders out of the
// first commit and out of later work. Lines are added only when missing.
var secretIgnores = []string{
	"# Added by Factory: keep secrets and dependency folders out of version control.",
	".env",
	".env.*",
	"*.pem",
	"id_*",
	".npmrc",
	".aws/",
	"node_modules/",
	".venv/",
}

// SetUp turns a folder without version control into a project: git init on
// branch main, a .gitignore that leaves secrets out, and a first commit. An
// already versioned folder is left as it is.
func (f *Folder) SetUp(ctx context.Context, name string) error {
	unlock := f.lockProject(name)
	defer unlock()
	dir, err := f.project(name)
	if err != nil {
		return err
	}
	if err := refuseNotebook(dir); err != nil {
		return err
	}
	state, err := gitDirState(dir)
	if err != nil {
		return err
	}
	if state == gitReal {
		return nil
	}
	if state == gitOther {
		return ErrUnsupportedLayout
	}
	if err := f.checkSize(dir); err != nil {
		return err
	}
	return f.initialize(ctx, dir, "Starting point")
}

// NewEmpty creates a new project folder with version control and a first commit.
func (f *Folder) NewEmpty(ctx context.Context, name string) error {
	unlock := f.lockProject(name)
	defer unlock()
	if !ValidName(name) {
		return ErrBadName
	}
	dir := filepath.Join(f.root, name)
	if _, err := os.Lstat(dir); err == nil {
		return ErrAlreadyExists
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return ErrBadInput
	}
	if err := f.initialize(ctx, dir, "Starting point"); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	return nil
}

// initialize runs the set-up steps. If a later step fails, it removes the
// .git directory it created so a half-made repository is not left behind.
func (f *Folder) initialize(ctx context.Context, dir, message string) (err error) {
	if _, err := git(ctx, dir, "init", "--quiet", "--initial-branch=main", "--template="); err != nil {
		return ErrUnsupportedLayout
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(filepath.Join(dir, ".git"))
		}
	}()
	if err := writeIgnore(dir); err != nil {
		return err
	}
	if _, err := git(ctx, dir, "config", "user.name", factoryName); err != nil {
		return ErrUnsupportedLayout
	}
	if _, err := git(ctx, dir, "config", "user.email", factoryEmail); err != nil {
		return ErrUnsupportedLayout
	}
	if _, err := git(ctx, dir, "add", "--all"); err != nil {
		return ErrUnsupportedLayout
	}
	if _, err := git(ctx, dir, "commit", "--quiet", "--allow-empty", "-m", message); err != nil {
		return ErrUnsupportedLayout
	}
	return nil
}

// writeIgnore adds the missing secret and dependency patterns to .gitignore.
// An existing .gitignore must be a regular file, so a symlink cannot make
// Factory write outside the project.
func writeIgnore(dir string) error {
	path := filepath.Join(dir, ".gitignore")
	existing := ""
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil || !info.Mode().IsRegular():
		return ErrUnsupportedLayout
	default:
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return ErrUnsupportedLayout
		}
		existing = string(data)
	}
	present := map[string]bool{}
	for _, line := range strings.Split(existing, "\n") {
		present[strings.TrimSpace(line)] = true
	}
	var add []string
	for _, line := range secretIgnores {
		if !present[line] {
			add = append(add, line)
		}
	}
	if len(add) == 0 {
		return nil
	}
	content := existing
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += strings.Join(add, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return ErrUnsupportedLayout
	}
	return nil
}
