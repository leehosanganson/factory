package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A project's own Git settings must never make Git run a program or work outside the
// root. Each planted setting below is refused before any Git command runs, so the
// marker file it would create must not appear.
func TestProjectsWithUnsafeGitConfigAreRefusedBeforeAnyGitCommand(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for _, tc := range []struct {
		name  string
		key   string
		value string
		attrs string
	}{
		{name: "filter-driver", key: "filter.evil.clean", value: "touch MARKER", attrs: "* filter=evil\n"},
		{name: "merge-driver", key: "merge.evil.driver", value: "touch MARKER", attrs: "* merge=evil\n"},
		{name: "work-tree-redirect", key: "core.worktree", value: outside},
		{name: "hooks-path", key: "core.hooksPath", value: outside},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := newProject(t, root, "site-"+tc.name)
			marker := filepath.Join(outside, tc.name+".marker")
			testGit(t, project, "config", "--local", tc.key, replaceMarker(tc.value, marker))
			if tc.attrs != "" {
				writeFile(t, filepath.Join(project, ".gitattributes"), tc.attrs)
			}
			folder := openFolder(t, root, plentyLimits())
			name := filepath.Base(project)

			if state := stateOf(t, folder, name).State; state != StateUnsafeGitConfig {
				t.Fatalf("state = %s, want %s", state, StateUnsafeGitConfig)
			}
			if _, err := folder.Ready(context.Background(), name); !errors.Is(err, ErrNotReady) {
				t.Fatalf("Ready error = %v, want ErrNotReady", err)
			}
			if err := folder.Apply(context.Background(), name, "abcdef12"); !errors.Is(err, ErrUnsafeGitConfig) {
				t.Fatalf("Apply error = %v, want ErrUnsafeGitConfig", err)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a planted command ran or wrote outside the root: %v", err)
			}
		})
	}
}

// Ordinary repository settings stay allowed; any key that can run a program, redirect
// the work tree, include other files or send traffic elsewhere is refused.
func TestAllowedProjectConfigKeepsOrdinaryRepositoriesAndRefusesRunnableKeys(t *testing.T) {
	for key, want := range map[string]bool{
		"core.repositoryformatversion": true, "core.filemode": true, "core.bare": true,
		"core.logallrefupdates": true, "user.name": true, "user.email": true,
		"remote.origin.url": true, "remote.origin.fetch": true, "branch.main.remote": true,
		"branch.main.merge": true, "init.defaultbranch": true,
		"filter.evil.clean": false, "filter.evil.smudge": false, "merge.evil.driver": false,
		"diff.evil.textconv": false, "diff.external": false, "core.worktree": false,
		"core.hooksPath": false, "core.fsmonitor": false, "core.sshCommand": false,
		"core.pager": false, "core.editor": false, "sequence.editor": false, "core.askPass": false,
		"credential.helper": false, "gpg.program": false, "include.path": false,
		"includeIf.gitdir:/x/.path": false, "core.gitProxy": false, "core.alternateRefsCommand": false,
		"uploadpack.packObjectsHook": false, "receive.denyCurrentBranch": false,
		"remote.origin.uploadpack": false, "remote.origin.receivepack": false,
		"url.ext::sh.insteadOf": false, "submodule.sub.url": false, "extensions.worktreeconfig": false,
	} {
		value := ""
		if key == "core.bare" {
			value = "false"
		}
		if got := allowedProjectConfig(key, value); got != want {
			t.Errorf("allowedProjectConfig(%q) = %v, want %v", key, got, want)
		}
	}
	if allowedProjectConfig("core.bare", "true") {
		t.Error("core.bare=true allowed")
	}
}

func replaceMarker(value, marker string) string {
	if value == "touch MARKER" {
		return "touch " + marker
	}
	return value
}
