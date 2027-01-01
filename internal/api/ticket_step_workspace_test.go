package restapi

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restworker "github.com/leehosanganson/factory/internal/worker"
	restworkspace "github.com/leehosanganson/factory/internal/workspace"
)

// Published builds and corrections need distinct revisions a Worker can check out.
type orderProject struct {
	root, published, outside string
	corrections              []string
}

func newOrderProject(t *testing.T) orderProject {
	root := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %s", args[0], out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	commit := func(title string) string {
		if err := os.WriteFile(filepath.Join(root, "title"), []byte(title), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", "title")
		git("-c", "user.name=Example", "-c", "user.email=example@example.org", "commit", "-qm", title)
		return git("rev-parse", "HEAD")
	}
	commit("base")
	p := orderProject{root: root, published: commit("built"), outside: commit("edited")}
	for _, title := range []string{"corrected", "new plan"} {
		p.corrections = append(p.corrections, commit(title))
	}
	git("checkout", "-q", "HEAD~4")
	return p
}

// Run the Worker checkout before supplying the fake agent's answer. Check
// workspaces are disposable; only real work can create the retained directory.
func (p orderProject) prepare(t *testing.T, base string, c restjobs.AttemptClaim, action string) {
	t.Helper()
	ctx := t.Context()
	if err := os.Chmod(base, 0700); err != nil {
		t.Fatal(err)
	}
	threads := filepath.Join(base, "threads")
	root, dest := p.root, threads
	if c.Review != nil {
		dest = filepath.Join(base, "replies")
		if c.Review.Commit != "" {
			root = t.TempDir()
			for _, args := range [][]string{{"clone", "-q", p.root, root}, {"-C", root, "checkout", "-q", c.Review.Commit}} {
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("fetch pinned commit: %s", out)
				}
			}
		}
	}
	manager, err := restworkspace.New(restworkspace.Config{RepositoryRoot: root, ResultsRoot: dest})
	if err != nil {
		t.Fatal(err)
	}
	start := restjobs.TicketStart{PriorWork: c.PriorWork, Fresh: c.FreshCopy, Review: c.Review}
	var ws restworkspace.Workspace
	if c.Review == nil {
		ws, err = restworker.OpenTicket(ctx, manager, c.ThreadID, start.Source() == restjobs.KeptFiles, false, threads)
	} else {
		defer os.RemoveAll(filepath.Join(dest, c.Job.ID))
		switch start.Source() {
		case restjobs.PublishedFiles:
			ws, err = restworker.PublishedCheck(ctx, manager, c.Job.ID, c.Review)
		case restjobs.BuilderFiles:
			var ok bool
			ws, ok = restworker.TicketWorkCopy(ctx, manager, root, threads, c.ThreadID, c.Job.ID)
			if ok {
				break
			}
			if c.Review.Files {
				t.Fatal("no builder copy")
			}
			fallthrough
		case restjobs.ProjectFiles:
			ws, err = manager.CreateContext(ctx, c.Job.ID)
		default:
			t.Fatal("unusable Check")
		}
	}
	if err != nil {
		t.Fatalf("prepare %s at %d: %v", action, c.ThreadPosition, err)
	}
	title := filepath.Join(ws.WorktreePath, "title")
	if _, err = os.ReadFile(title); err != nil {
		t.Fatal(err)
	}
	if action == "folder" {
		if err = os.WriteFile(title, []byte("built"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}
