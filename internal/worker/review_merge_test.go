package restworker

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewMerge(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		t.Run(fmt.Sprintf("conflict=%v", conflict), func(t *testing.T) {
			source, dir := t.TempDir(), t.TempDir()
			git := func(args ...string) string { return nestedGit(t, source, args...) }
			write := func(path, text string) { nestedWrite(t, filepath.Join(source, path), text) }
			save := func() string { git("add", "."); git("commit", "-m", "change"); return git("rev-parse", "HEAD") }
			git("init", "-b", "main")
			write("map.ts", "start\n")
			write("README.md", "Example\n=======\n")
			save()
			git("switch", "-c", "ticket")
			write("map.ts", "ticket\n")
			for i := 1; i < 8; i++ {
				write(fmt.Sprintf("ticket%d", i), "edit")
			}
			head := save()
			git("clone", "--depth=1", "file://"+source, dir)
			git("switch", "main")
			for i := range 61 {
				write(fmt.Sprintf("project%d", i), "project")
			}
			if conflict {
				write("map.ts", "project\n")
			}
			base := save()
			git("switch", "ticket")
			begin := func() (bool, string, error) {
				return BeginReviewMerge(t.Context(), dir, source, base, "Test", "test@example.invalid")
			}
			finish := func() (string, error) {
				return FinishReviewMerge(t.Context(), dir, base, "Test", "test@example.invalid", "Update review")
			}
			active, file, err := begin()
			if !active || err != nil || conflict != (file == "map.ts") {
				t.Fatalf("start %v %q %v", active, file, err)
			}
			if conflict {
				if _, err := finish(); err == nil {
					t.Fatal("published markers")
				}
				if active, _, err := begin(); !active || err != nil {
					t.Fatalf("resume %v %v", active, err)
				}
				nestedWrite(t, filepath.Join(dir, "map.ts"), "project\nticket\n")
			}
			tip, err := finish()
			if err != nil {
				t.Fatal(err)
			}
			if got := nestedGit(t, dir, "rev-list", "--parents", "-1", "HEAD"); got != tip+" "+head+" "+base {
				t.Fatal(got)
			}
			if got := nestedGit(t, dir, "diff", "--name-only", base+"...HEAD"); len(strings.Fields(got)) != 8 || strings.Contains(got, "project") {
				t.Fatal(got)
			}
			if active, _, err := begin(); active || err != nil || nestedGit(t, dir, "rev-parse", "HEAD") != tip {
				t.Fatal("repeat", err)
			}
		})
	}
}
