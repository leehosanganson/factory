package projectsfolder

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const secondShortID = "5e6f7a8b"

// publishPictures is publishTestResult for a notebook that pictures were just added to. A job works in its own copy,
// so the hidden note of a finished upload never gets into its result.
func publishPictures(t *testing.T, dir, short string, edit func()) {
	t.Helper()
	for _, left := range uploadLeftovers(t, filepath.Join(dir, "pages")) {
		if err := os.Remove(filepath.Join(dir, "pages", left)); err != nil {
			t.Fatal(err)
		}
	}
	publishTestResult(t, dir, short, edit)
}

func pictureBytes(t *testing.T, dir, file string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "pages", file))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestAPictureInAResultIsReviewedKeptAndRestoredLikeAPage(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	mustAddPicture(t, folder, name, uploadOne, "Old.png", pngOf(100, "old"))
	mustAddPicture(t, folder, name, uploadTwo, "Gone.png", pngOf(100, "gone"))
	publishPictures(t, dir, testShortID, func() {
		editWelcomeAndAddNew(t, dir)()
		writeFile(t, filepath.Join(dir, "pages", "Kitchen plan.PNG"), string(pngOf(5000, "new\x00\xff\n")))
		writeFile(t, filepath.Join(dir, "pages", "Old.png"), string(pngOf(100, "OLD")))
		if err := os.Remove(filepath.Join(dir, "pages", "Gone.png")); err != nil {
			t.Fatal(err)
		}
	})
	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil || review.Truncated {
		t.Fatalf("review = %+v err = %v", review, err)
	}
	for path, want := range map[string]ReviewPage{
		"pages/Kitchen plan.PNG": {Title: "Kitchen plan", Status: "added"},
		"pages/Old.png":          {Title: "Old", Status: "changed"},
		"pages/Gone.png":         {Title: "Gone", Status: "removed"},
	} {
		got := reviewPageByPath(t, review, path)
		if got.Title != want.Title || got.Status != want.Status || got.Problem != "" || got.Regions == nil || len(got.Regions) != 0 {
			t.Errorf("%s in the review = %+v", path, got)
		}
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Draw the kitchen"); err != nil {
		t.Fatalf("keep: %v", err)
	}
	if got := listedPictures(t, folder, name); !slices.Equal(got, []string{"Kitchen plan.PNG", "Old.png"}) {
		t.Fatalf("pictures after keep = %q", got)
	}
	if !bytes.Equal(pictureBytes(t, dir, "Kitchen plan.PNG"), pngOf(5000, "new\x00\xff\n")) {
		t.Fatal("the kept picture is not the one of the result")
	}
	if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := listedPictures(t, folder, name); !slices.Equal(got, []string{"Gone.png", "Old.png"}) {
		t.Fatalf("pictures after restore = %q", got)
	}
	if !bytes.Equal(pictureBytes(t, dir, "Old.png"), pngOf(100, "old")) || !bytes.Equal(pictureBytes(t, dir, "Gone.png"), pngOf(100, "gone")) {
		t.Fatal("the restore did not put the pictures back")
	}
	assertCleanTree(t, dir)
}

func TestABadPictureInAResultIsAProblemAndTheGoodOneCanBeKept(t *testing.T) {
	folder, name, dir := resultFixture(t)
	ctx := context.Background()
	mustAddPicture(t, folder, name, uploadOne, "Taken.png", pngOf(100, "a"))
	publishPictures(t, dir, testShortID, func() {
		pages := filepath.Join(dir, "pages")
		writeFile(t, filepath.Join(pages, "Good.png"), string(pngOf(100, "good")))
		writeFile(t, filepath.Join(pages, "Fake.png"), "<svg onload=alert(1)>")
		writeFile(t, filepath.Join(pages, "Huge.png"), string(pngOf(MaxPictureBytes+1, "")))
		writeFile(t, filepath.Join(pages, "TAKEN.png"), string(pngOf(100, "b")))
		writeFile(t, filepath.Join(pages, "drawing.svg"), "<svg/>")
		if err := os.Symlink("Good.png", filepath.Join(pages, "Link.png")); err != nil {
			t.Fatal(err)
		}
	})
	review, err := folder.ReviewResult(ctx, name, testShortID)
	if err != nil {
		t.Fatal(err)
	}
	for file, problem := range map[string]string{
		"Good.png": "", "Fake.png": problemPictureKind, "Huge.png": problemPictureTooLarge, "TAKEN.png": problemPictureTwin,
		"drawing.svg": problemOutsidePages, "Link.png": problemPictureLink,
	} {
		if got := reviewPageByPath(t, review, "pages/"+file).Problem; got != problem {
			t.Errorf("%s: problem = %q, want %q", file, got, problem)
		}
	}
	if err := folder.KeepResult(ctx, name, testShortID, "Draw"); !errors.Is(err, ErrResultUnsupported) {
		t.Fatalf("keep of everything: err = %v", err)
	}
	if err := folder.KeepSupportedPages(ctx, name, testShortID, "Draw", ""); err != nil {
		t.Fatalf("keep of what can be kept: %v", err)
	}
	if got := listedPictures(t, folder, name); !slices.Equal(got, []string{"Good.png", "Taken.png"}) {
		t.Fatalf("pictures = %q", got)
	}
	assertCleanTree(t, dir)
}

func TestAKeepNeverOverfillsTheNotebookWithPictures(t *testing.T) {
	folder, name, dir := resultFixture(t)
	for i := range MaxNotebookPictures {
		writeFile(t, filepath.Join(dir, "pages", "p"+pad3(i)+".png"), string(pngOf(20, pad3(i))))
	}
	if _, err := folder.SavePage(context.Background(), name, "pages/ideas.md", "# Ideas\n", "", ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	publishPictures(t, dir, testShortID, func() { writeFile(t, filepath.Join(dir, "pages", "One more.png"), string(pngOf(50, "a"))) })
	if err := folder.KeepResult(context.Background(), name, testShortID, "Draw"); !errors.Is(err, ErrPicturesFull) {
		t.Fatalf("keep of picture 501: err = %v", err)
	}

	root := t.TempDir()
	small := openFolder(t, root, Limits{MaxProjects: 10, MaxFiles: 1000, MaxBytes: 1 << 20})
	other := newNotebookForTest(t, small, "Small", "blank")
	otherDir := notebookDirFor(root, other)
	publishPictures(t, otherDir, testShortID, func() {
		writeFile(t, filepath.Join(otherDir, "pages", "Big.png"), string(pngOf(1000<<10, "a")))
	})
	if err := small.KeepResult(context.Background(), other, testShortID, "Draw"); !errors.Is(err, ErrPicturesNoRoom) {
		t.Fatalf("keep of a picture with no room: err = %v", err)
	}
}

// clashingPicture is a notebook where the person and a result each changed Plan.png.
func clashingPicture(t *testing.T) (*Folder, string, string) {
	t.Helper()
	folder, name, dir := resultFixture(t)
	mustAddPicture(t, folder, name, uploadOne, "Plan.png", pngOf(100, "before"))
	publishPictures(t, dir, testShortID, func() {
		writeFile(t, filepath.Join(dir, "pages", "Plan.png"), string(pngOf(100, "factory")))
	})
	writeFile(t, filepath.Join(dir, "pages", "Plan.png"), string(pngOf(100, "mine")))
	return folder, name, dir
}

func TestAClashOverAPictureCanBeSettled(t *testing.T) {
	ctx := context.Background()
	for choice, want := range map[string]map[string]string{
		ChooseMine:    {"Plan.png": "mine"},
		ChooseFactory: {"Plan.png": "factory"},
		ChooseBoth:    {"Plan.png": "mine", "Plan 2.png": "factory"},
	} {
		folder, name, dir := clashingPicture(t)
		var clash *ClashError
		if err := folder.KeepResult(ctx, name, testShortID, "Draw"); !errors.As(err, &clash) || !slices.Equal(clash.Pages, []string{"pages/Plan.png"}) {
			t.Fatalf("keep with a clash: %v", err)
		}
		if err := folder.ChooseResult(ctx, name, testShortID, choice, "Draw", ""); err != nil {
			t.Fatalf("%s: %v", choice, err)
		}
		if got := listedPictures(t, folder, name); len(got) != len(want) {
			t.Errorf("%s leaves %q", choice, got)
		}
		for file, mark := range want {
			if !bytes.Equal(pictureBytes(t, dir, file), pngOf(100, mark)) {
				t.Errorf("%s: %s is not the picture %q", choice, file, mark)
			}
		}
		assertCleanTree(t, dir)
		if choice == ChooseMine {
			continue
		}
		if err := folder.RestoreBeforeResult(ctx, name, testShortID); err != nil {
			t.Fatalf("restore after %s: %v", choice, err)
		}
		if got := listedPictures(t, folder, name); !slices.Equal(got, []string{"Plan.png"}) || !bytes.Equal(pictureBytes(t, dir, "Plan.png"), pngOf(100, "mine")) {
			t.Errorf("restore after %s leaves %q", choice, got)
		}
	}
}

func TestTheHelpersOfCombineAndFollowupHoldThePictures(t *testing.T) {
	folder, name, dir := clashingPicture(t)
	ctx := context.Background()
	work := t.TempDir()
	if err := folder.PrepareCombine(ctx, name, testShortID, work, "Draw the plan"); err != nil {
		t.Fatal(err)
	}
	for file, mark := range map[string]string{"Plan.before.png": "before", "Plan.yours.png": "mine", "Plan.factory.png": "factory"} {
		if data, err := os.ReadFile(filepath.Join(work, CombineDirName, file)); err != nil || !bytes.Equal(data, pngOf(100, mark)) {
			t.Errorf("%s = %d bytes, err = %v", file, len(data), err)
		}
	}
	publishPictures(t, dir, secondShortID, func() {
		writeFile(t, filepath.Join(dir, "pages", "New.png"), string(pngOf(100, "new")))
		writeFile(t, filepath.Join(dir, "pages", "Fake.png"), "<html>")
	})
	work = t.TempDir()
	if err := folder.PrepareFollowup(ctx, name, secondShortID, work); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(work, FollowupDirName, "pages", "New.png")); err != nil || !bytes.Equal(data, pngOf(100, "new")) {
		t.Errorf("the earlier picture = %d bytes, err = %v", len(data), err)
	}
	if entries, _ := os.ReadDir(filepath.Join(work, FollowupDirName, "pages")); len(entries) != 1 {
		t.Errorf("pictures beside the earlier change = %d", len(entries))
	}
	if patch, err := os.ReadFile(filepath.Join(work, FollowupDirName, followupDiffName)); err != nil || !strings.Contains(string(patch), "New.png") {
		t.Errorf("the earlier change = %q, err = %v", patch, err)
	}
}
