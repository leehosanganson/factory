package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

// ErrReservedPath reports a project that has JobDir.
var ErrReservedPath = errors.New("reserved sandbox path")

// SkipReason says why a project path was left out of a snapshot or a result.
type SkipReason string

const (
	SkipSymlink SkipReason = "symlink"
	// SkipSubmodule covers submodules and nested repositories, whose files
	// belong to another repository.
	SkipSubmodule SkipReason = "submodule"
	// SkipNotRegular covers anything else that is not a regular file.
	SkipNotRegular SkipReason = "not_regular"
	// SkipUnsafeName covers names a bundle cannot carry, such as names with
	// control characters or backslashes.
	SkipUnsafeName SkipReason = "unsafe_name"
	// SkipGitMetadata covers paths inside a .git directory.
	SkipGitMetadata SkipReason = "git_metadata"
)

var skipReasons = map[SkipReason]bool{SkipSymlink: true, SkipSubmodule: true, SkipNotRegular: true, SkipUnsafeName: true, SkipGitMetadata: true}

// Skipped is one path that a snapshot or result left out, and why.
type Skipped struct {
	Path   string     `json:"path"`
	Reason SkipReason `json:"reason"`
}

// Snapshot lists the files to send into a sandbox and the project paths it
// leaves out, so the job can say what the agent did not see.
type Snapshot struct {
	Files   []SourceFile
	Skipped []Skipped
}

// BuildSnapshot lists the project files under project that Git sees (tracked,
// and untracked but not ignored), plus JobFile for spec and the agent state
// under stateDir. It writes JobFile into scratch, which the caller owns and
// must keep until the snapshot is sent. An empty stateDir sends no state.
// A text-only job sends only JobFile, without reading the project or state.
func BuildSnapshot(ctx context.Context, project string, spec JobSpec, stateDir, scratch string) (Snapshot, error) {
	data, err := spec.Encode()
	if err != nil {
		return Snapshot{}, err
	}
	jobFile := filepath.Join(scratch, "job.json")
	if err := os.WriteFile(jobFile, data, 0o600); err != nil {
		return Snapshot{}, err
	}
	job := SourceFile{Name: JobFile, Path: jobFile}
	if spec.TextOnly {
		return Snapshot{Files: []SourceFile{job}}, nil
	}
	var files []SourceFile
	var skipped []Skipped
	if spec.Notebook {
		files, err = TreeFiles(project)
	} else {
		files, skipped, err = ProjectFiles(ctx, project)
	}
	if err != nil {
		return Snapshot{}, err
	}
	files = append(files, job)
	if stateDir != "" {
		state, err := TreeFiles(stateDir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Snapshot{}, fmt.Errorf("read agent state: %w", err)
		}
		for _, file := range state {
			files = append(files, SourceFile{Name: JobStateDir + "/" + file.Name, Path: file.Path})
		}
	}
	return Snapshot{Files: files, Skipped: skipped}, nil
}

// ProjectFiles lists the regular files in the Git project at dir that are
// tracked, or untracked and not ignored. It never includes .git metadata,
// symlinks, files behind a symlinked folder, or submodule contents; it lists
// those it leaves out. A project that uses JobDir is refused.
func ProjectFiles(ctx context.Context, dir string) ([]SourceFile, []Skipped, error) {
	listed, err := gitFiles(ctx, dir)
	if err != nil {
		return nil, nil, err
	}
	var files []SourceFile
	var skipped []Skipped
	seen := map[string]bool{}
	for _, name := range listed {
		if seen[name] {
			continue
		}
		seen[name] = true
		if reservedJobPath(name) {
			return nil, nil, fmt.Errorf("%w: the project uses %s, which Factory reserves for sandbox jobs", ErrReservedPath, JobDir)
		}
		reason, ok := ProjectFileReason(dir, name)
		switch {
		case ok:
			files = append(files, SourceFile{Name: name, Path: filepath.Join(dir, filepath.FromSlash(name))})
		case reason != "":
			skipped = append(skipped, Skipped{Path: strings.TrimSuffix(name, "/"), Reason: reason})
		}
	}
	return files, skipped, nil
}

// gitFiles runs git ls-files in dir. The fsmonitor hook is disabled, so
// listing the files runs no program from the project's Git configuration.
func gitFiles(ctx context.Context, dir string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "-c", "core.fsmonitor=false", "-c", "core.quotePath=false", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("list project files: %w", err)
	}
	var names []string
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

// ProjectFileReason reports whether name is a regular project file that is
// safe to read, or why it is skipped. An empty reason with ok false means the
// path no longer exists, which needs no mention.
func ProjectFileReason(dir, name string) (SkipReason, bool) {
	if strings.HasSuffix(name, "/") {
		// git lists a nested repository as its folder.
		return SkipSubmodule, false
	}
	if hasGitComponent(name) {
		return SkipGitMetadata, false
	}
	if !validPath(name) {
		return SkipUnsafeName, false
	}
	parts := strings.Split(name, "/")
	current := dir
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return "", false
		}
		if err != nil {
			return SkipNotRegular, false
		}
		last := i == len(parts)-1
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			return SkipSymlink, false
		case !last && !info.IsDir():
			return SkipNotRegular, false
		case last && info.IsDir():
			// A tracked folder is a gitlink: a submodule.
			return SkipSubmodule, false
		case last && !info.Mode().IsRegular():
			return SkipNotRegular, false
		}
	}
	return "", true
}

// hfsIgnorable are the code points that HFS+ ignores in names, which Git also
// strips before it compares a name with .git.
var hfsIgnorable = strings.NewReplacer(
	"\u200c", "", "\u200d", "", "\u200e", "", "\u200f", "",
	"\u202a", "", "\u202b", "", "\u202c", "", "\u202d", "", "\u202e", "",
	"\u206a", "", "\u206b", "", "\u206c", "", "\u206d", "", "\u206e", "", "\u206f", "",
	"\ufeff", "",
)

// hasGitComponent reports whether any component of the slash path name is
// .git, in any letter case or with HFS+-ignored characters.
func hasGitComponent(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if strings.EqualFold(hfsIgnorable.Replace(part), ".git") {
			return true
		}
	}
	return false
}

// reservedJobPath reports whether name is JobDir or inside it, in any case.
func reservedJobPath(name string) bool {
	first, _, _ := strings.Cut(path.Clean(name), "/")
	return strings.EqualFold(strings.TrimSuffix(first, "/"), JobDir)
}
