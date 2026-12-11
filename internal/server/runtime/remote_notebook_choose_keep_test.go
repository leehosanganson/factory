package runtime

import (
	"context"
	"testing"
)

func TestNotebookChooseFactoryAndBothKeepTheResult(t *testing.T) {
	for _, choice := range []string{"factory", "both"} {
		t.Run(choice, func(t *testing.T) {
			root := t.TempDir()
			ctx := context.Background()
			name, dir := createRuntimeNotebook(t, root)
			first, second := "7a8b9c01", "8b9c0d12"
			publishRuntimeResult(t, dir, first, editWelcome("first agent"))
			publishRuntimeResult(t, dir, second, editWelcome("second agent"))
			if keep := deliverNow(ctx, root, notebookCallFor(t, "f1", "keep", name, map[string]string{"short_id": first, "request": "First"})); !keep.OK {
				t.Fatalf("keep first: %+v", keep)
			}
			args := map[string]string{"short_id": second, "request": "Second"}
			if clash := deliverNow(ctx, root, notebookCallFor(t, "f2", "keep", name, args)); clash.OK || clash.Code != "changes_clash" {
				t.Fatalf("clash: %+v", clash)
			}
			choose := map[string]string{"short_id": second, "request": "Second", "choice": choice}
			if answer := deliverNow(ctx, root, notebookCallFor(t, "f3", "choose", name, choose)); !answer.OK {
				t.Fatalf("choose %s: %+v", choice, answer)
			}
			if again := deliverNow(ctx, root, notebookCallFor(t, "f4", "keep", name, args)); again.OK || again.Code != "result_kept" {
				t.Fatalf("keep after choosing %s: %+v", choice, again)
			}
		})
	}
}
