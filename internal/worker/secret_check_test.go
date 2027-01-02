package restworker

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/secretscan"
)

func TestPublicationObjects(t *testing.T) {
	dir := nestedWorktree(t)
	git := func(args ...string) string { return nestedGit(t, dir, args...) }
	base := git("rev-parse", "HEAD")
	git("commit", "--allow-empty", "-qm", "other")
	other := git("rev-parse", "HEAD")
	git("switch", "--detach", "-q", base)
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	git("commit", "--allow-empty", "-qm", token)
	git("commit", "--allow-empty", "-qm", "tip")
	tip := git("rev-parse", "HEAD")
	object := func(id string) string { return filepath.Join(dir, ".git", "objects", id[:2], id[2:]) }
	read := func(id string) string {
		b, err := os.ReadFile(object(id))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	original := read(tip)
	replace := func(data string) {
		if err := os.Remove(object(tip)); err != nil {
			t.Fatal(err)
		}
		nestedWrite(t, object(tip), data)
	}
	replace(read(other))
	change := restprovider.Change{JobID: executorJobID}
	if _, r := CheckPublication(t.Context(), dir, base, tip, change, false); r.Checked {
		t.Error("trusted a commit under the wrong object name")
	}
	// Cache the wrong parent, then put the real object back.
	git("branch", "draft", tip)
	git("commit-graph", "write", "--reachable")
	replace(original)
	if _, r := CheckPublication(t.Context(), dir, base, tip, change, false); !r.Checked || r.Total != 1 {
		t.Error("missed real parent behind commit graph")
	}
}

func TestForgedObjects(t *testing.T) {
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	// Each case puts the content of one object under the name of another.
	for _, forged := range []string{"new file", "old file", "old folder", "older commit"} {
		t.Run(forged, func(t *testing.T) {
			dir := nestedWorktree(t)
			git := func(args ...string) string { return nestedGit(t, dir, args...) }
			object := func(id string) string { return filepath.Join(dir, ".git", "objects", id[:2], id[2:]) }
			save := func(text string) string {
				nestedWrite(t, filepath.Join(dir, "folder", "file"), text)
				git("add", "-A")
				git("commit", "-qm", "work")
				return git("rev-parse", "HEAD")
			}
			older := save("clean")
			base := save("clean too")
			// The real base is on the remote, so only the forged copy says that it holds the secret.
			tip := save(token)
			name, content := tip+":folder/file", older+":folder/file"
			switch forged {
			case "old file":
				name, content = base+":folder/file", tip+":folder/file"
			case "old folder":
				name, content = base+":folder", tip+":folder"
			case "older commit":
				// It claims that the secret was already sent.
				name = older
				content = tip
				tip = git("commit-tree", base+"^{tree}", "-p", base, "-p", tip, "-m", "merge")
			}
			change := restprovider.Change{JobID: executorJobID}
			if _, r := CheckPublication(t.Context(), dir, base, tip, change, false); !r.Checked || r.Total != 1 {
				t.Fatal("missed the secret in a sound store")
			}
			data, err := os.ReadFile(object(git("rev-parse", content)))
			if err != nil {
				t.Fatal(err)
			}
			path := object(git("rev-parse", name))
			if err = os.Remove(path); err != nil {
				t.Fatal(err)
			}
			nestedWrite(t, path, string(data))
			if _, r := CheckPublication(t.Context(), dir, base, tip, change, false); r.Clean() {
				t.Error("trusted a forged object")
			}
		})
	}
}

func TestMergeOlderPublishedCommit(t *testing.T) {
	dir := nestedWorktree(t)
	git := func(args ...string) string { return nestedGit(t, dir, args...) }
	older := git("rev-parse", "HEAD")
	for range 3 {
		git("commit", "--allow-empty", "-qm", "published")
	}
	base := git("rev-parse", "HEAD")
	git("switch", "-q", "--detach", older)
	git("commit", "--allow-empty", "-qm", "side")
	git("merge", "-q", "--no-ff", "-m", "merge", base)
	if _, r := CheckPublication(t.Context(), dir, base, git("rev-parse", "HEAD"), restprovider.Change{JobID: executorJobID}, false); !r.Clean() {
		t.Error("held work that starts at an older published commit")
	}
}

func TestPublishedProjectMerge(t *testing.T) {
	dir := nestedWorktree(t)
	git := func(args ...string) string { return nestedGit(t, dir, args...) }
	base := git("rev-parse", "HEAD")
	large := strings.Repeat("x", 5<<20)
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	nestedWrite(t, filepath.Join(dir, "large"), large)
	git("add", ".")
	git("commit", "-qm", token)
	git("commit", "--allow-empty", "-qm", "project")
	project := git("rev-parse", "HEAD")
	change := restprovider.Change{JobID: executorJobID, ReviewBase: project}
	text, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	var retry restprovider.Change
	if err := json.Unmarshal(text, &retry); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"clean", "ticket", "resolution", "large"} {
		t.Run(mode, func(t *testing.T) {
			git("switch", "--detach", base)
			if mode == "ticket" {
				nestedWrite(t, filepath.Join(dir, "ticket"), token)
			}
			git("add", ".")
			git("commit", "--allow-empty", "-qm", "ticket")
			git("merge", "--no-commit", "--no-ff", project)
			switch mode {
			case "ticket":
				git("rm", "ticket")
			case "resolution":
				nestedWrite(t, filepath.Join(dir, "resolution"), token)
			case "large":
				nestedWrite(t, filepath.Join(dir, "large"), large+"ticket")
			}
			git("add", ".")
			git("commit", "-qm", "merge")
			tip := git("rev-parse", "HEAD")
			git("update-ref", "refs/remotes/origin/main", tip)
			for _, c := range []restprovider.Change{change, retry} {
				_, r := CheckPublication(t.Context(), dir, base, tip, c, false)
				if r.Clean() != (mode == "clean") || r.Checked != (mode != "large") {
					t.Fatalf("checked=%v findings=%d", r.Checked, r.Total)
				}
			}
		})
	}
}

func TestPublishedBlobs(t *testing.T) {
	dir := nestedWorktree(t)
	git := func(args ...string) string { return nestedGit(t, dir, args...) }
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	nestedWrite(t, filepath.Join(dir, "original"), token)
	nestedWrite(t, filepath.Join(dir, "large"), strings.Repeat("ordinary text\n", 400<<10))
	git("add", "original", "large")
	git("commit", "-qm", "existing")
	base := git("rev-parse", "HEAD")
	git("mv", "original", "renamed")
	git("mv", "large", "larger")
	git("commit", "-qm", "move")
	check := func(base string) {
		t.Helper()
		if _, r := CheckPublication(t.Context(), dir, base, git("rev-parse", "HEAD"), restprovider.Change{JobID: executorJobID}, false); !r.Clean() {
			t.Error("held identical published content")
		}
	}
	check(base)
	git("rm", "renamed")
	git("commit", "-qm", "remove")
	base = git("rev-parse", "HEAD")
	nestedWrite(t, filepath.Join(dir, "copy"), token)
	git("add", "copy")
	git("commit", "-qm", "copy")
	check(base)
}

func TestCommitHeaders(t *testing.T) {
	dir := nestedWorktree(t)
	git := func(args ...string) string { return nestedGit(t, dir, args...) }
	base := git("rev-parse", "HEAD")
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	for _, field := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Run(field, func(t *testing.T) {
			t.Setenv(field, token)
			tip := git("commit-tree", "HEAD^{tree}", "-p", base, "-m", "ordinary")
			_, r := CheckPublication(t.Context(), dir, base, tip, restprovider.Change{JobID: executorJobID}, false)
			if !r.Checked || r.Total != 1 || r.Findings[0].Path != "Commit headers" {
				t.Error("missed secret in commit identity")
			}
		})
	}
	line := " " + "U1NIU0lHAAAAAQAAADMAAAALc3NoLWVkMjU1MTkAAAAgJKxoVq9" + "\n"
	raw := "tree " + git("rev-parse", "HEAD^{tree}") + "\nparent " + base + "\nauthor Zoë O'Neil <12345+zoe-token@users.noreply.example.org> 1767000000 +0100\ncommitter Factory <factory@localhost> 1767000000 +0000\ngpgsig -----BEGIN SSH SIGNATURE-----\n" + strings.Repeat(line, 4) + " -----END SSH SIGNATURE-----\n\nordinary\n"
	path := filepath.Join(t.TempDir(), "commit")
	nestedWrite(t, path, raw)
	signed := git("hash-object", "-t", "commit", "-w", path)
	if _, r := CheckPublication(t.Context(), dir, base, signed, restprovider.Change{JobID: executorJobID}, false); !r.Clean() {
		t.Error("held an ordinary signed commit")
	}
}

func TestPublicationInputs(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) string { return nestedGit(t, dir, args...) }
	git("init", "-q", "-b", "main")
	write := func(path, text string) { nestedWrite(t, filepath.Join(dir, path), text) }
	commit := func(message string) string {
		git("add", "-A")
		git("commit", "-qm", message)
		return git("rev-parse", "HEAD")
	}
	name := "node_modules/-odd\nfile.txt"
	write(name, "existing\nsecond\n")
	base := commit("base")
	token := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	change := restprovider.Change{JobID: executorJobID, Task: "Clean"}
	check := func(base, tip string, c restprovider.Change, want string, line int) {
		t.Helper()
		got, r := CheckPublication(t.Context(), dir, base, tip, c, false)
		if got != tip || !r.Checked {
			t.Fatal("not fully checked")
		}
		if want == "" {
			if !r.Clean() {
				t.Fatal("unexpected hold")
			}
			return
		}
		if !r.Valid() || r.Findings[0].Path != want || r.Findings[0].Line != line || strings.Contains(r.Findings[0].Path, token) {
			t.Fatalf("wrong finding for %q, count %d", want, r.Total)
		}
	}
	write(".gitattributes", "* -diff\n")
	write(name, "existing\nsecond\n"+token)
	held := commit("draft")
	git("update-ref", "refs/factory/published", held)
	check(base, held, change, "node_modules/-odd?file.txt", 3)
	write("image.png", "\x89PNG\x00"+token)
	write("package-lock.json", token)
	write("safe", "ok")
	git("update-index", "--add", "--cacheinfo", "160000,"+base+",module")
	clean := commit("next")
	check(held, clean, change, "", 0)
	write("image.png", "\x89PNG\x00changed\n"+token)
	updated := commit("update image")
	check(clean, updated, change, "", 0)
	title := change
	title.AgentTitle = token
	check(held, clean, title, "Pull request title", 1)
	body := change
	body.AgentTitle = "safe"
	body.AgentBody = token
	check(held, clean, body, "Pull request body", strings.Count(body.Summary(), "\n")+1)
	write("new", token)
	next := commit("more")
	check(held, next, change, "new", 1)
	if err := os.Rename(filepath.Join(dir, "new"), filepath.Join(dir, token)); err != nil {
		t.Fatal(err)
	}
	renamed := commit("move")
	check(next, renamed, change, "File name", 1)
	write("key", "header\n-----BEGIN "+"PRIVATE KEY-----\n"+strings.Repeat("aXyb61", 15)+"\n-----END "+"PRIVATE KEY-----")
	key := commit("key")
	check(renamed, key, change, "key", 2)
	write("safe", "updated")
	message := commit(token)
	check(key, message, change, "Commit message", 1)
	joined, r := CheckPublication(t.Context(), dir, key, message, change, true)
	if !r.Clean() || joined == message || git("rev-parse", "HEAD^") != key || git("rev-parse", "HEAD^{tree}") != git("rev-parse", message+"^{tree}") {
		t.Fatal("did not replace message safely")
	}
	git("switch", "-qc", "other")
	write("side", "side "+token)
	side := commit("draft on side branch")
	write("side", "clean")
	commit("clean on side branch")
	git("switch", "-q", "main")
	write("main", "independent")
	commit("main")
	git("merge", "-q", "--no-ff", "-m", "merge", "other")
	merged := git("rev-parse", "HEAD")
	check(joined, merged, change, "side", 1)
	squashed, r := CheckPublication(t.Context(), dir, joined, merged, change, true)
	if !r.Clean() || git("rev-parse", "HEAD^") != joined || strings.Contains(git("rev-list", squashed), side) {
		t.Fatal("merged draft survived the history rewrite")
	}
	write("huge", strings.Repeat("x", secretscan.MaxFile+1))
	oversize := commit("large")
	if _, r = CheckPublication(t.Context(), dir, joined, oversize, change, true); r.Checked {
		t.Fatal("accepted oversized file")
	}
}

func TestKnownTextInALockFile(t *testing.T) {
	dir := nestedWorktree(t)
	const known = "made-up-text-of-this-computer"
	ctx := secretscan.WithKnown(t.Context(), []string{known})
	rule := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	tip := nestedGit(t, dir, "rev-parse", "HEAD")
	for _, tc := range []struct {
		name, text string
		line       int
	}{
		{"checksums", "one\n" + rule, 0},
		{"added", "one\n" + rule + "\nhttps://" + known + "@example.invalid\n", 3},
		{"already there", "one\n" + rule + "\nhttps://" + known + "@example.invalid\nmore\n", 0},
		{"twice", known + "\n" + rule + "\nhttps://" + known + "@example.invalid\nmore\n", 3},
		{"removed", "one\n", 0},
		{"large", strings.Repeat("x", secretscan.MaxFile) + "\n", 0},
		{"large with it", strings.Repeat("x", secretscan.MaxFile) + "\n" + known, 2},
	} {
		base := tip
		nestedWrite(t, filepath.Join(dir, "web/package-lock.json"), tc.text)
		nestedGit(t, dir, "add", "-A")
		nestedGit(t, dir, "commit", "-qm", "work")
		tip = nestedGit(t, dir, "rev-parse", "HEAD")
		_, r := CheckPublication(ctx, dir, base, tip, restprovider.Change{JobID: executorJobID}, false)
		if !r.Checked || (r.Total > 0) != (tc.line > 0) || tc.line > 0 && (r.Total != 1 || r.Findings[0] != secretscan.Finding{Kind: "Secret", Path: "web/package-lock.json", Line: tc.line}) {
			t.Errorf("%s: %+v", tc.name, r)
		}
		if _, r = CheckPublication(t.Context(), dir, base, tip, restprovider.Change{JobID: executorJobID}, false); !r.Clean() {
			t.Errorf("%s: without known texts %+v", tc.name, r)
		}
	}
}
