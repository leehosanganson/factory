package projectsfolder

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// notebookSideEdit changes the notebook's welcome page after the result's base, as You would.
func notebookSideEdit(t *testing.T, folder *Folder, name string) {
	t.Helper()
	ctx := context.Background()
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\nONE\ntwo\nthree\nfour\n", welcome.Hash, ActorYou, "Change the first line"); err != nil {
		t.Fatal(err)
	}
}

// clashingResultFixture makes a clashing result: the result and the notebook both change the welcome page.
func clashingResultFixture(t *testing.T) (*Folder, string, string) {
	t.Helper()
	folder, name, dir := resultFixture(t)
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	notebookSideEdit(t, folder, name)
	return folder, name, dir
}

func TestCombineCheckAcceptsAClashAndRefusesAnyOtherResult(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.CheckCombine(ctx, name, testShortID); err != ErrNoClash {
		t.Fatalf("no clash: got %v, want ErrNoClash", err)
	}

	notebookSideEdit(t, folder, name)
	if err := folder.CheckCombine(ctx, name, testShortID); err != nil {
		t.Fatalf("clash: %v", err)
	}
	assertCleanTree(t, dir)
	if err := folder.CheckCombine(ctx, name, "ffffffff"); err != ErrResultMissing {
		t.Fatalf("missing result: got %v, want ErrResultMissing", err)
	}
	if err := folder.CheckCombine(ctx, name, "not-hex!"); err != ErrBadInput {
		t.Fatalf("bad short ID: got %v, want ErrBadInput", err)
	}
}

func TestCombineCheckRefusesAKeptResult(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	if err := folder.KeepResult(ctx, name, testShortID, "Write the plan"); err != nil {
		t.Fatal(err)
	}
	if err := folder.CheckCombine(ctx, name, testShortID); err != ErrResultKept {
		t.Fatalf("kept result: got %v, want ErrResultKept", err)
	}
}

func TestPrepareCombineWritesTheThreeVersionsOfEachClashingPage(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	publishTestResult(t, dir, testShortID, func() {
		editWelcomeAndAddNew(t, dir)()
	})
	notebookSideEdit(t, folder, name)
	if _, err := folder.SavePage(ctx, name, "pages/new.md", "# Mine\n", "", ActorYou, "Add mine"); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	if err := folder.PrepareCombine(ctx, name, testShortID, dest, "Write the plan"); err != nil {
		t.Fatal(err)
	}
	helpers := filepath.Join(dest, CombineDirName)
	want := map[string]string{
		"welcome.before.md":  "# Welcome\n\none\ntwo\nthree\nfour\n",
		"welcome.yours.md":   "# Welcome\n\nONE\ntwo\nthree\nfour\n",
		"welcome.factory.md": welcomeEdited(),
		"new.before.md":      "",
		"new.yours.md":       "# Mine\n",
		"new.factory.md":     "# New\n",
		"request.md":         "Write the plan",
	}
	entries, err := os.ReadDir(helpers)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(want) {
		t.Fatalf("helper files = %d, want %d", len(entries), len(want))
	}
	for file, content := range want {
		got, err := os.ReadFile(filepath.Join(helpers, file))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != content {
			t.Fatalf("%s = %q, want %q", file, got, content)
		}
	}
	assertCleanTree(t, dir)
}

func TestPrepareCombineReplacesOldHelpers(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := clashingResultFixture(t)
	dest := t.TempDir()
	stale := filepath.Join(dest, CombineDirName, "stale.md")
	if err := os.MkdirAll(filepath.Dir(stale), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, stale, "old")
	if err := folder.PrepareCombine(ctx, name, testShortID, dest, "Write the plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale helper still present: %v", err)
	}
	assertCleanTree(t, dir)
}

func TestCombinedResultKeepsAndSupersedesTheOriginal(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := clashingResultFixture(t)
	combined := "1f2e3d4c"
	publishTestResult(t, dir, combined, func() {
		writeFile(t, filepath.Join(dir, "pages", "welcome.md"), "# Welcome\n\nONE\nTWO\nthree\nFOUR\n")
	})
	if err := folder.CheckCombine(ctx, name, combined); err != ErrNoClash {
		t.Fatalf("combined result on the current version: got %v, want ErrNoClash", err)
	}
	if err := folder.KeepCombinedResult(ctx, name, combined, "Write the plan", testShortID); err != nil {
		t.Fatal(err)
	}
	subject, body := headSubjectAndBody(t, dir)
	if !strings.Contains(subject, "Write the plan") || !strings.Contains(body, "Factory-Supersedes: "+testShortID) {
		t.Fatalf("merge subject=%q body=%q", subject, body)
	}

	if err := folder.DiscardResult(ctx, name, testShortID); err != ErrResultSuperseded {
		t.Fatalf("discard superseded: got %v, want ErrResultSuperseded", err)
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Write the plan"); err != ErrResultSuperseded {
		t.Fatalf("keep superseded: got %v, want ErrResultSuperseded", err)
	}
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != ErrResultSuperseded {
		t.Fatalf("restore superseded: got %v, want ErrResultSuperseded", err)
	}
	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil {
		t.Fatal(err)
	}
	if !review.Kept {
		t.Fatalf("superseded review kept = false")
	}
	assertCleanTree(t, dir)
}

// headSubjectAndBody returns the subject and body of the notebook's latest commit.
func headSubjectAndBody(t *testing.T, dir string) (string, string) {
	t.Helper()
	_, subject, body := headSubjectAndAuthor(t, dir)
	return subject, body
}
