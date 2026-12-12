package projectsfolder

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pageText reads a page's text from the notebook folder, or "" when the page is gone.
func pageText(t *testing.T, dir, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "pages", file))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// settledRefusals checks that Keep, Discard and Combine on a settled result all refuse with the
// given error.
func settledRefusals(t *testing.T, folder *Folder, name string, want error) {
	t.Helper()
	ctx := context.Background()
	if err := folder.KeepResult(ctx, name, testShortID, "Write the plan"); err != want {
		t.Fatalf("keep: got %v, want %v", err, want)
	}
	if err := folder.DiscardResult(ctx, name, testShortID); err != want {
		t.Fatalf("discard: got %v, want %v", err, want)
	}
	if err := folder.CheckCombine(ctx, name, testShortID); err != want {
		t.Fatalf("combine: got %v, want %v", err, want)
	}
}

func TestChooseMineKeepsTheNotebookAndSettlesTheResult(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := clashingResultFixture(t)
	before := pageText(t, dir, "welcome.md")
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseMine, "Write the plan", ""); err != nil {
		t.Fatalf("mine: %v", err)
	}
	assertCleanTree(t, dir)
	if got := pageText(t, dir, "welcome.md"); got != before {
		t.Fatalf("welcome changed: %q", got)
	}
	if pageText(t, dir, "new.md") != "" || pageText(t, dir, "extra.md") == "" {
		t.Fatal("mine changed pages that the result touched")
	}
	author, subject, body := headSubjectAndAuthor(t, dir)
	if author != "You" || !strings.Contains(subject, "You kept your own pages") || !strings.Contains(body, "Factory-Handled: "+testShortID) || !strings.Contains(body, "Factory-Kind: choose") {
		t.Fatalf("mine record: subject %q author %q body %q", subject, author, body)
	}
	settledRefusals(t, folder, name, ErrResultHandled)
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != ErrResultHandled {
		t.Fatalf("restore-before after mine: got %v, want ErrResultHandled", err)
	}
}

func TestChooseFactoryAppliesTheResultAsOneKeepAndCanBeRestored(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := clashingResultFixture(t)
	before := pageText(t, dir, "welcome.md")
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseFactory, "Write the plan", ""); err != nil {
		t.Fatalf("factory: %v", err)
	}
	assertCleanTree(t, dir)
	if got := pageText(t, dir, "welcome.md"); got != welcomeEdited() {
		t.Fatalf("welcome = %q, want the result's version", got)
	}
	if got := pageText(t, dir, "new.md"); got != "# New\n" {
		t.Fatalf("new page = %q", got)
	}
	if pageText(t, dir, "extra.md") != "" {
		t.Fatal("the result's deletion was not applied")
	}
	author, subject, body := headSubjectAndAuthor(t, dir)
	if author != "Factory" || subject != "Kept Factory's changes: Write the plan" || !strings.Contains(body, "Factory-Kind: keep") || !strings.Contains(body, "Factory-Choice: factory") {
		t.Fatalf("keep record: subject %q author %q body %q", subject, author, body)
	}
	if parents := testGit(t, dir, "rev-list", "--parents", "-n", "1", "HEAD"); len(strings.Fields(parents)) != 3 {
		t.Fatalf("factory choice is not a merge: %q", parents)
	}
	settledRefusals(t, folder, name, ErrResultKept)
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatalf("restore-before after factory: %v", err)
	}
	assertCleanTree(t, dir)
	if got := pageText(t, dir, "welcome.md"); got != before {
		t.Fatalf("welcome after restore = %q, want %q", got, before)
	}
	if pageText(t, dir, "new.md") != "" || pageText(t, dir, "extra.md") == "" {
		t.Fatal("restore did not undo the pages the choice changed")
	}
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseFactory, "Write the plan", ""); err != ErrResultRestored {
		t.Fatalf("choose after restore: got %v, want ErrResultRestored", err)
	}
}

func TestChooseBothWritesTheTwoVersionsAndCanBeRestored(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := clashingResultFixture(t)
	before := pageText(t, dir, "welcome.md")
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseBoth, "Write the plan", ""); err != nil {
		t.Fatalf("both: %v", err)
	}
	assertCleanTree(t, dir)
	wantWelcome := strings.TrimRight(before, "\n") + "\n\n---\n\nFactory's version:\n\n" + welcomeEdited()
	if got := pageText(t, dir, "welcome.md"); got != wantWelcome {
		t.Fatalf("welcome = %q, want %q", got, wantWelcome)
	}
	if got := pageText(t, dir, "new.md"); got != "# New\n" {
		t.Fatalf("new page = %q", got)
	}
	if pageText(t, dir, "extra.md") != "" {
		t.Fatal("the result's deletion was not applied")
	}
	author, subject, body := headSubjectAndAuthor(t, dir)
	if author != "Factory" || subject != "Kept both versions: Write the plan" || !strings.Contains(body, "Factory-Choice: both") {
		t.Fatalf("keep record: subject %q author %q body %q", subject, author, body)
	}
	settledRefusals(t, folder, name, ErrResultKept)
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatalf("restore-before after both: %v", err)
	}
	if got := pageText(t, dir, "welcome.md"); got != before {
		t.Fatalf("welcome after restore = %q, want %q", got, before)
	}
	if pageText(t, dir, "new.md") != "" || pageText(t, dir, "extra.md") == "" {
		t.Fatal("restore did not undo the pages the choice changed")
	}
}

func TestChooseNeedsAClashAndAKnownResult(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := resultFixture(t)
	publishTestResult(t, dir, testShortID, editWelcomeAndAddNew(t, dir))
	for _, choice := range []string{ChooseFactory, ChooseBoth} {
		if err := folder.ChooseResult(ctx, name, testShortID, choice, "Write the plan", ""); err != ErrNoClash {
			t.Fatalf("%s without a clash: got %v, want ErrNoClash", choice, err)
		}
	}
	assertCleanTree(t, dir)
	if got := pageText(t, dir, "extra.md"); got == "" {
		t.Fatal("a refused choice changed the notebook")
	}
	if err := folder.ChooseResult(ctx, name, testShortID, "merge", "Write the plan", ""); err != ErrBadInput {
		t.Fatalf("unknown choice: got %v, want ErrBadInput", err)
	}
	if err := folder.ChooseResult(ctx, name, "ffffffff", ChooseMine, "Write the plan", ""); err != ErrResultMissing {
		t.Fatalf("missing result: got %v, want ErrResultMissing", err)
	}
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseFactory, "Write the plan", "not-hex!"); err != ErrBadInput {
		t.Fatalf("bad supersedes: got %v, want ErrBadInput", err)
	}
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseMine, "Write the plan", ""); err != nil {
		t.Fatalf("mine without a clash: %v", err)
	}
}

func TestChooseRefusesAKeptResultAsKeepDoes(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := clashingResultFixture(t)
	if err := folder.KeepResult(ctx, name, testShortID, "Write the plan"); !errors.Is(err, ErrChangesClash) {
		t.Fatalf("keep clash: got %v", err)
	}
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseMine, "Write the plan", ""); err != nil {
		t.Fatal(err)
	}
	assertCleanTree(t, dir)
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseBoth, "Write the plan", ""); err != ErrResultHandled {
		t.Fatalf("choose after mine: got %v, want ErrResultHandled", err)
	}
}
