// Package projectsfolder manages the user's projects folder. Each first-level
// folder is a project. Factory reads and writes only inside the folder's root,
// and it runs git with hooks and user configuration disabled.
package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// Plain-words errors. The API layer shows these messages to people, so they
// describe what happened and what to do next.
var (
	ErrRootInvalid       = errors.New("the projects folder is missing or is not a folder")
	ErrBadName           = errors.New("this folder name cannot be used as a project name; rename the folder")
	ErrNotFound          = errors.New("this project folder was not found")
	ErrNotVersioned      = errors.New("this folder is not set up for version control yet")
	ErrUnsupportedLayout = errors.New("this folder uses a version control layout Factory cannot use")
	ErrTooLarge          = errors.New("this project is larger than 200 MB or 5000 files, so Factory cannot use it yet")
	errInUse             = errors.New("this project is in use; try again in a moment")
	ErrAlreadyExists     = errors.New("a folder with this name already exists")
	ErrDirty             = errors.New("the project has changes that are not saved yet; save or discard them, then try again")
	ErrDetached          = errors.New("the project is not on a branch; check out a branch, then try again")
	ErrNoResult          = errors.New("there is no saved result to apply")
	ErrAlreadyApplied    = errors.New("these changes are already in the project")
	ErrConflict          = errors.New("the result conflicts with files in the project; nothing was changed")
	ErrNotLatest         = errors.New("undo is only available right after Apply, before anything else is saved to the project")
	ErrBranchExists      = errors.New("a different result is already saved under this name")
	ErrBadInput          = errors.New("the request is not valid")
	ErrWouldOverwrite    = errors.New("the result would replace files that version control does not hold, such as ignored files; move or delete those files, then try again")
	ErrSecretsTracked    = errors.New("this project has secret-looking files in version control; stop tracking them, then try again")
	ErrNotReady          = errors.New("this project is not ready for a job; check its state in your projects folder")
)

// Limits caps what Factory reads from one project and how many projects it lists.
type Limits struct {
	MaxProjects int
	MaxFiles    int
	MaxBytes    int64
}

// DefaultLimits are the limits for the projects folder.
var DefaultLimits = Limits{MaxProjects: 50, MaxFiles: 5000, MaxBytes: 200 << 20}

// Folder is a projects folder whose real path is fixed when it is opened.
type Folder struct {
	root   string
	limits Limits
	// mu guards busy; each project's lock serializes its Git calls, so a scan, a
	// publish, an apply or an undo never interleave in one repository.
	mu   sync.Mutex
	busy map[string]*sync.Mutex
}

// checkUnsafe refuses a project whose own Git settings are not allowed, before any
// operation maps Git failures to layout errors, so the refusal reaches the caller unchanged.
func (f *Folder) checkUnsafe(ctx context.Context, name string) error {
	dir, err := f.project(name)
	if err != nil {
		return nil
	}
	if err := checkProjectConfig(ctx, dir); errors.Is(err, ErrUnsafeGitConfig) {
		return err
	}
	return nil
}

// lockProject takes the project's lock and returns the function that releases it.
func (f *Folder) lockProject(name string) func() {
	lock := f.projectLock(name)
	lock.Lock()
	return lock.Unlock
}

func (f *Folder) projectLock(name string) *sync.Mutex {
	f.mu.Lock()
	if f.busy == nil {
		f.busy = map[string]*sync.Mutex{}
	}
	lock := f.busy[name]
	if lock == nil {
		lock = &sync.Mutex{}
		f.busy[name] = lock
	}
	f.mu.Unlock()
	return lock
}

// projectLockWait is how long tryLockProject waits for a project in use.
const projectLockWait = 200 * time.Millisecond

// tryLockProject is lockProject for reads that can do without a project: it reports false when the project stays in use.
func (f *Folder) tryLockProject(name string) (func(), bool) {
	lock := f.projectLock(name)
	for deadline := time.Now().Add(projectLockWait); !lock.TryLock(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			return nil, false
		}
	}
	return lock.Unlock, true
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}$`)

// ValidName reports whether a folder name can be a project alias.
func ValidName(name string) bool { return namePattern.MatchString(name) }

// Open resolves path to its real location. Every later operation stays under it.
func Open(path string, limits Limits) (*Folder, error) {
	if !filepath.IsAbs(path) {
		return nil, ErrRootInvalid
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, ErrRootInvalid
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return nil, ErrRootInvalid
	}
	return &Folder{root: real, limits: limits}, nil
}

// Root returns the resolved projects folder path.
func (f *Folder) Root() string { return f.root }

// project returns the directory of a top-level project. Lstat rejects symlinks,
// so the result is always a real directory directly under the root.
func (f *Folder) project(name string) (string, error) {
	if !ValidName(name) {
		return "", ErrBadName
	}
	dir := filepath.Join(f.root, name)
	info, err := os.Lstat(dir)
	if err != nil {
		return "", ErrNotFound
	}
	if !info.IsDir() {
		return "", ErrUnsupportedLayout
	}
	return dir, nil
}

// Ready returns the project's directory when a job may run in it: the project
// is versioned, within the size limit, and tracks no secret-looking files.
func (f *Folder) Ready(ctx context.Context, name string) (string, error) {
	unlock := f.lockProject(name)
	defer unlock()
	return f.readyLocked(ctx, name)
}

// readyLocked is Ready for a caller that already holds the project's lock.
func (f *Folder) readyLocked(ctx context.Context, name string) (string, error) {
	if project := f.inspect(ctx, name, nil); project.State != StateReady {
		return "", ErrNotReady
	}
	return f.versionedProject(name)
}

// versionedProject also requires a real .git directory, not a file or symlink
// that could point outside the root.
func (f *Folder) versionedProject(name string) (string, error) {
	dir, err := f.project(name)
	if err != nil {
		return "", err
	}
	gitDir, err := gitDirState(dir)
	if err != nil {
		return "", err
	}
	if gitDir == gitNone {
		return "", ErrNotVersioned
	}
	if gitDir != gitReal {
		return "", ErrUnsupportedLayout
	}
	return dir, nil
}

type gitState int

const (
	gitNone gitState = iota
	gitReal
	gitOther
)

func gitDirState(dir string) (gitState, error) {
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if os.IsNotExist(err) {
		return gitNone, nil
	}
	if err != nil {
		return gitNone, ErrUnsupportedLayout
	}
	if info.IsDir() {
		return gitReal, nil
	}
	return gitOther, nil
}
