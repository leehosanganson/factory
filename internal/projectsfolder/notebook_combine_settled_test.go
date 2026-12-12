package projectsfolder

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// A combined result replaces its original. Once the person has settled the original by hand, the
// combined result must not be kept on top of it.
func TestCombinedKeepRefusedWhenItsOriginalWasSettled(t *testing.T) {
	const combined = "1f2e3d4c"
	cases := []struct {
		name   string
		settle func(t *testing.T, folder *Folder, name string)
	}{
		{"mine", func(t *testing.T, folder *Folder, name string) {
			if err := folder.ChooseResult(context.Background(), name, testShortID, ChooseMine, "Write the plan", ""); err != nil {
				t.Fatalf("mine: %v", err)
			}
		}},
		{"factory", func(t *testing.T, folder *Folder, name string) {
			if err := folder.ChooseResult(context.Background(), name, testShortID, ChooseFactory, "Write the plan", ""); err != nil {
				t.Fatalf("factory: %v", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			folder, name, dir := clashingResultFixture(t)
			publishTestResult(t, dir, combined, func() {
				writeFile(t, filepath.Join(dir, "pages", "welcome.md"), "# Welcome\n\nONE\nTWO\nthree\nFOUR\n")
			})
			tc.settle(t, folder, name)
			if err := folder.KeepCombinedResult(ctx, name, combined, "Write the plan", testShortID); err != ErrSettledElsewhere {
				t.Fatalf("keep combined after %s: got %v, want ErrSettledElsewhere", tc.name, err)
			}
			if err := folder.ChooseResult(ctx, name, combined, ChooseMine, "Write the plan", testShortID); err != ErrSettledElsewhere {
				t.Fatalf("choose mine on combined after %s: got %v, want ErrSettledElsewhere", tc.name, err)
			}
			assertCleanTree(t, dir)
		})
	}
}

// Keep both refuses before writing when the two versions of a clashing page would be too long
// for a page Factory saves, and names the page.
func TestChooseBothRefusesAPageThatWouldBeTooLong(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	const line = "the result text line\n"
	half := strings.Repeat(line, MaxPageBytes/2/len(line))
	publishTestResult(t, dir, testShortID, func() {
		writeFile(t, filepath.Join(dir, "pages", "welcome.md"), "# Welcome\n\n"+half)
	})
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	const mineLine = "the person text line\n"
	mine := strings.Repeat(mineLine, MaxPageBytes/2/len(mineLine))
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\n"+mine, welcome.Hash, ActorYou, "Write my text"); err != nil {
		t.Fatal(err)
	}
	before := pageText(t, dir, "welcome.md")
	head := testGit(t, dir, "rev-parse", "HEAD")
	err = folder.ChooseResult(ctx, name, testShortID, ChooseBoth, "Write the plan", "")
	if !errors.Is(err, ErrKeepBothTooLong) {
		t.Fatalf("both: got %v, want ErrKeepBothTooLong", err)
	}
	if err.Error() != "Keeping both versions would make welcome.md too long. Choose one version instead." {
		t.Fatalf("message = %q", err.Error())
	}
	if got := testGit(t, dir, "rev-parse", "HEAD"); got != head {
		t.Fatal("a refused Keep both changed the notebook")
	}
	if pageText(t, dir, "welcome.md") != before {
		t.Fatal("a refused Keep both changed the page")
	}
	assertCleanTree(t, dir)
}
