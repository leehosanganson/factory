package projectsfolder

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// chainToSecondCombine builds O (the clashing original), C1 (a combine of O) and C2 (a combine of
// C1), and keeps C2 as replacing C1 and O. It returns the folder, the notebook name and its directory.
func chainToSecondCombine(t *testing.T) (*Folder, string, string) {
	t.Helper()
	ctx := context.Background()
	folder, name, dir := clashingResultFixture(t)
	firstCombined := "1f2e3d4c"
	secondCombined := "2e3d4c5b"
	publishTestResult(t, dir, firstCombined, func() {
		writeFile(t, filepath.Join(dir, "pages", "welcome.md"), "# Welcome\n\nONE\nTWO\nthree\nFOUR\n")
	})
	welcome, _, err := folder.ReadPage(ctx, name, "pages/welcome.md")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/welcome.md", "# Welcome\n\nONE again\nthree\nfour\n", welcome.Hash, ActorYou, "Change the first line again"); err != nil {
		t.Fatal(err)
	}
	if err := folder.CheckCombine(ctx, name, firstCombined); err != nil {
		t.Fatalf("first combine should clash with the newer notebook text: %v", err)
	}
	publishTestResult(t, dir, secondCombined, func() {
		writeFile(t, filepath.Join(dir, "pages", "welcome.md"), "# Welcome\n\nONE again\nTWO\nthree\nFOUR\n")
	})
	if err := folder.KeepCombinedResult(ctx, name, secondCombined, "Write the plan", firstCombined+","+testShortID); err != nil {
		t.Fatal(err)
	}
	return folder, name, dir
}

func TestSecondCombineReplacesTheFirstCombineAndTheOriginal(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := chainToSecondCombine(t)
	_, _, body := headSubjectAndAuthor(t, dir)
	for _, want := range []string{"Factory-Supersedes: 1f2e3d4c", "Factory-Supersedes: " + testShortID} {
		if !strings.Contains(body, want) {
			t.Fatalf("kept combine body lacks %q: %q", want, body)
		}
	}
	for _, id := range []string{"1f2e3d4c", testShortID} {
		review, err := folder.ReviewResult(ctx, name, id)
		if err != nil {
			t.Fatal(err)
		}
		if !review.Kept {
			t.Fatalf("%s: review kept = false, want true", id)
		}
		if err := folder.KeepResult(ctx, name, id, "Write the plan"); err != ErrResultSuperseded {
			t.Fatalf("%s keep: got %v, want ErrResultSuperseded", id, err)
		}
		if err := folder.DiscardResult(ctx, name, id); err != ErrResultSuperseded {
			t.Fatalf("%s discard: got %v, want ErrResultSuperseded", id, err)
		}
		if err := folder.RestoreBeforeResult(ctx, name, id); err != ErrResultSuperseded {
			t.Fatalf("%s restore: got %v, want ErrResultSuperseded", id, err)
		}
	}
	assertCleanTree(t, dir)
}

func TestRestoringAKeptCombineReleasesWhatItReplaced(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := chainToSecondCombine(t)
	if err := folder.RestoreBeforeResult(ctx, name, "2e3d4c5b"); err != nil {
		t.Fatalf("restore of the kept combine: %v", err)
	}
	for _, id := range []string{"1f2e3d4c", testShortID} {
		review, err := folder.ReviewResult(ctx, name, id)
		if err != nil {
			t.Fatal(err)
		}
		if review.Kept {
			t.Fatalf("%s: released review kept = true, want false", id)
		}
		if err := folder.KeepResult(ctx, name, id, "Write the plan"); err != ErrResultReleased {
			t.Fatalf("%s keep: got %v, want ErrResultReleased", id, err)
		}
		if err := folder.RestoreBeforeResult(ctx, name, id); err != ErrResultReleased {
			t.Fatalf("%s restore: got %v, want ErrResultReleased", id, err)
		}
		if err := folder.CheckCombine(ctx, name, id); err != ErrResultReleased {
			t.Fatalf("%s combine: got %v, want ErrResultReleased", id, err)
		}
	}
	for _, id := range []string{"1f2e3d4c", testShortID} {
		if err := folder.DiscardResult(ctx, name, id); err != nil {
			t.Fatalf("%s discard after release: %v", id, err)
		}
		if _, err := folder.ReviewResult(ctx, name, id); err != ErrResultMissing {
			t.Fatalf("%s after discard: got %v, want ErrResultMissing", id, err)
		}
	}
	assertCleanTree(t, dir)
}
