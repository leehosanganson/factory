package projectsfolder

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// State is the readiness of one project, shown as a chip in the dashboard.
type State string

const (
	StateReady       State = "ready"
	StateNeedsSetup  State = "needs_version_control"
	StateTooLarge    State = "too_large"
	StateRename      State = "rename"
	StateUnsupported State = "unsupported"
	// StateSecretsTracked means HEAD tracks secret-looking files; such a project is not offered for requests.
	StateSecretsTracked State = "secrets_tracked"
	// StateUnsafeGitConfig means the project's own Git settings ask Git to run programs or
	// move the work tree; Factory refuses the project until they are removed.
	StateUnsafeGitConfig State = "unsafe_git_config"
)

// Project describes one first-level folder of the projects folder.
type Project struct {
	Name      string
	Alias     string
	UpdatedAt time.Time
	Versioned bool
	State     State
	Reason    string
	// Kind is NotebookKind for a ready notebook, and empty for any other project.
	Kind string
	// Title is the notebook's title. It is empty for any other project.
	Title string
}

// skipDirs are never measured or copied: they are version control internals or
// large dependency folders.
var skipDirs = map[string]bool{".git": true, "node_modules": true, ".venv": true}

var errOverLimit = errors.New("over limit")

// Scan lists first-level folders in name order. Dot folders are hidden and do
// not count. taken reports aliases already used by GitHub or link projects.
// The result is capped at Limits.MaxProjects; truncated says whether more existed.
func (f *Folder) Scan(ctx context.Context, taken func(alias string) bool) (projects []Project, truncated bool, err error) {
	entries, err := os.ReadDir(f.root)
	if err != nil {
		return nil, false, ErrRootInvalid
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if len(projects) == f.limits.MaxProjects {
			truncated = true
			break
		}
		unlock := f.lockProject(entry.Name())
		projects = append(projects, f.inspect(ctx, entry.Name(), taken))
		unlock()
	}
	return projects, truncated, nil
}

func (f *Folder) inspect(ctx context.Context, name string, taken func(string) bool) Project {
	project := Project{Name: name}
	if !ValidName(name) {
		project.State = StateRename
		project.Reason = "This folder name cannot be a project name. Rename this folder using lowercase letters, numbers and dashes."
		return project
	}
	project.Alias = name
	if taken != nil && taken(name) {
		project.State = StateRename
		project.Reason = "Another project already uses this name. Rename this folder."
		return project
	}
	dir, err := f.project(name)
	if err != nil {
		project.State = StateUnsupported
		project.Reason = "This item is not a folder Factory can use."
		return project
	}
	if meta, ok, err := readNotebookMeta(dir); err != nil || ok {
		// Notes live in the database now, so an old notebook folder is never set up or run, with or without Git.
		project.State = StateUnsupported
		project.Reason = "These notes are in an old folder format, so Factory does not use this folder."
		if err != nil {
			project.Reason = "This folder could not be read, so Factory cannot use it."
		}
		project.Kind, project.Title = NotebookKind, meta.Title
		return project
	}
	gitDir, err := gitDirState(dir)
	if err != nil || gitDir == gitOther {
		project.State = StateUnsupported
		project.Reason = "This folder uses a version control layout Factory cannot use."
		return project
	}
	if err := f.checkSize(dir); err != nil {
		if errors.Is(err, ErrTooLarge) {
			project.State = StateTooLarge
			project.Reason = "This project is larger than 200 MB or 5000 files, so Factory cannot use it yet."
			return project
		}
		project.State = StateUnsupported
		project.Reason = "This folder could not be read, so Factory cannot use it."
		return project
	}
	project.Versioned = gitDir == gitReal
	if project.Versioned {
		if err := checkProjectConfig(ctx, dir); err != nil {
			if errors.Is(err, ErrUnsafeGitConfig) {
				project.State = StateUnsafeGitConfig
				project.Reason = unsafeGitConfigReason
				return project
			}
			project.State = StateUnsupported
			project.Reason = "This project could not be read, so Factory cannot use it."
			return project
		}
		secrets, err := f.TrackedSecrets(ctx, name)
		if err != nil {
			project.State = StateUnsupported
			project.Reason = "This project could not be read, so Factory cannot use it."
			return project
		}
		if len(secrets) > 0 {
			project.State = StateSecretsTracked
			project.Reason = "Version control holds secret-looking files. Stop tracking them (remove them from version control and commit), then try again. Factory will not use this project until they are removed."
			return project
		}
		project.State = StateReady
		project.Reason = "Ready to use."
		if stamp, err := git(ctx, dir, "log", "-1", "--format=%cI", "HEAD", "--"); err == nil {
			project.UpdatedAt, _ = time.Parse(time.RFC3339, stamp)
		}
		return project
	}
	project.State = StateNeedsSetup
	project.Reason = "Set up version control so Factory can save results in this project."
	return project
}

// checkSize walks dir without following symlinks and fails when the project
// exceeds the file or byte limit. Version control internals and dependency
// folders are skipped, as they are never copied for work.
func (f *Folder) checkSize(dir string) error {
	_, _, err := f.measure(dir)
	return err
}

// measure is checkSize with the number of files and bytes it counted.
func (f *Folder) measure(dir string) (files int, bytes int64, err error) {
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != dir && entry.IsDir() && skipDirs[entry.Name()] {
			return filepath.SkipDir
		}
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files++
		bytes += info.Size()
		if files > f.limits.MaxFiles || bytes > f.limits.MaxBytes {
			return errOverLimit
		}
		return nil
	})
	if errors.Is(err, errOverLimit) {
		return files, bytes, ErrTooLarge
	}
	return files, bytes, err
}
