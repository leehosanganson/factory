package projectsfolder

import (
	"context"
	"errors"
	"testing"
)

// A save summary is the commit subject, so a summary shaped like a trailer must not settle or
// supersede a result: only real trailers in the message's final paragraph count.
func TestTrailerLikeSaveSummaryDoesNotSettleAResult(t *testing.T) {
	ctx := context.Background()
	folder, name, dir := clashingResultFixture(t)
	summaries := []string{
		"Factory-Handled: " + testShortID,
		"Factory-Released: " + testShortID + " Factory-Supersedes: " + testShortID,
	}
	for _, summary := range summaries {
		if _, err := folder.SavePage(ctx, name, "pages/note.md", "# Note\n", "", ActorYou, summary); err != nil {
			t.Fatalf("save with summary %q: %v", summary, err)
		}
	}
	assertCleanTree(t, dir)
	if err := folder.CheckCombine(ctx, name, testShortID); err != nil {
		t.Fatalf("a trailer-like summary blocked combining: %v", err)
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Write the plan"); !errors.Is(err, ErrChangesClash) {
		t.Fatalf("keep after trailer-like summaries: got %v, want the clash that is still there", err)
	}
}

// A real trailer still settles the result, even when a later summary is trailer-shaped.
func TestTrailerLikeSaveSummaryDoesNotHideARealTrailer(t *testing.T) {
	ctx := context.Background()
	folder, name, _ := clashingResultFixture(t)
	if err := folder.ChooseResult(ctx, name, testShortID, ChooseMine, "Write the plan", ""); err != nil {
		t.Fatalf("mine: %v", err)
	}
	if _, err := folder.SavePage(ctx, name, "pages/note.md", "# Note\n", "", ActorYou, "Factory-Handled: x"); err != nil {
		t.Fatal(err)
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Write the plan"); err != ErrResultHandled {
		t.Fatalf("keep after mine: got %v, want %v", err, ErrResultHandled)
	}
}
