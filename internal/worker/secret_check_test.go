package restworker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/secretscan"
)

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
	write("side", token)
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
