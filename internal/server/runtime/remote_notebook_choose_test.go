package runtime

import (
	"context"
	"testing"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func TestNotebookChooseMineSettlesAClashingResult(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	name, dir := createRuntimeNotebook(t, root)
	publishRuntimeResult(t, dir, "5e6f7081", editWelcome("first agent"))
	publishRuntimeResult(t, dir, "6f708192", editWelcome("second agent"))
	if keep := deliverNow(ctx, root, notebookCallFor(t, "c1", "keep", name, map[string]string{"short_id": "5e6f7081", "request": "First"})); !keep.OK {
		t.Fatalf("keep first: %+v", keep)
	}
	args := map[string]string{"short_id": "6f708192", "request": "Second"}
	if clash := deliverNow(ctx, root, notebookCallFor(t, "c2", "keep", name, args)); clash.OK || clash.Code != "changes_clash" {
		t.Fatalf("clash: %+v", clash)
	}
	choose := map[string]string{"short_id": "6f708192", "request": "Second", "choice": "mine"}
	if mine := deliverNow(ctx, root, notebookCallFor(t, "c3", "choose", name, choose)); !mine.OK {
		t.Fatalf("choose mine: %+v", mine)
	}
	if again := deliverNow(ctx, root, notebookCallFor(t, "c4", "keep", name, args)); again.OK || again.Code != "result_handled" || again.Message != projectsfolder.ErrResultHandled.Error() {
		t.Fatalf("keep after choosing mine: %+v", again)
	}
}
