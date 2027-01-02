package runtime

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

// TestNotebookUnknownKeepKindIsRefusedWithNothingKept checks the version skew case: a Worker that does
// not know a Keep kind refuses it as an unknown action, and the notebook and the result are left as
// they were, so the person can still keep or discard the result.
func TestNotebookUnknownKeepKindIsRefusedWithNothingKept(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	name, dir := createRuntimeNotebook(t, root)
	short := "9c0d1e23"
	publishRuntimeResult(t, dir, short, editWelcome("agent"))
	before := gitHead(t, dir)
	args := map[string]string{"short_id": short, "request": "Agent"}

	refused := deliverNow(ctx, root, notebookCallFor(t, "u1", "keep_pages_only", name, args))
	if refused.OK || refused.Code != "invalid" || refused.Message != errNotebookKindUnknown.Error() {
		t.Fatalf("unknown kind: %+v", refused)
	}
	if after := gitHead(t, dir); after != before {
		t.Fatalf("refused keep moved the notebook from %s to %s", before, after)
	}
	if keep := deliverNow(ctx, root, notebookCallFor(t, "u2", "keep", name, args)); !keep.OK {
		t.Fatalf("keep after the refusal: %+v", keep)
	}
}

func gitHead(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").CombinedOutput()
	if err != nil {
		t.Fatalf("rev-parse: %v %s", err, out)
	}
	return strings.TrimSpace(string(out))
}
