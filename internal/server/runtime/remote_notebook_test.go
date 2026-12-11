package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func notebookCallFor(t *testing.T, id, kind, notebook string, args any) notebookCall {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return notebookCall{ID: id, Kind: kind, Notebook: notebook, Args: raw}
}

func TestNotebookCallsRoundTripThroughTheFolder(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	created := deliverNow(ctx, root, notebookCallFor(t, "c1", "create", "", map[string]string{"title": "Home renovation", "template": "house-renovation"}))
	if !created.OK {
		t.Fatalf("create: %+v", created)
	}
	var made struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(created.Data, &made); err != nil || made.Name == "" {
		t.Fatalf("create data=%s err=%v", created.Data, err)
	}

	listed := deliverNow(ctx, root, notebookCallFor(t, "c2", "list_pages", made.Name, map[string]string{}))
	if !listed.OK || !strings.Contains(string(listed.Data), `"file":`) {
		t.Fatalf("list: %+v", listed)
	}

	var pages struct {
		Pages []notebookPageDTO `json:"pages"`
	}
	if err := json.Unmarshal(listed.Data, &pages); err != nil || len(pages.Pages) == 0 {
		t.Fatalf("list data=%s err=%v", listed.Data, err)
	}
	file := "pages/" + pages.Pages[0].File

	read := deliverNow(ctx, root, notebookCallFor(t, "c3", "read_page", made.Name, map[string]string{"path": file}))
	if !read.OK {
		t.Fatalf("read: %+v", read)
	}
	var page struct {
		Page    notebookPageDTO `json:"page"`
		Content string          `json:"content"`
	}
	if err := json.Unmarshal(read.Data, &page); err != nil || page.Page.Hash == "" {
		t.Fatalf("read data=%s err=%v", read.Data, err)
	}

	saved := deliverNow(ctx, root, notebookCallFor(t, "c4", "save_page", made.Name, map[string]string{"path": file, "content": "# Saved\n", "base_hash": page.Page.Hash}))
	if !saved.OK {
		t.Fatalf("save: %+v", saved)
	}

	stale := deliverNow(ctx, root, notebookCallFor(t, "c5", "save_page", made.Name, map[string]string{"path": file, "content": "# Again\n", "base_hash": page.Page.Hash}))
	if stale.OK || stale.Code != "page_changed" || stale.Message == "" {
		t.Fatalf("stale save: %+v", stale)
	}
}

func TestNotebookCallDropsLateCallsWithoutRunningThem(t *testing.T) {
	root := t.TempDir()
	call := notebookCallFor(t, "late", "create", "", map[string]string{"title": "Trip"})
	call.QueuedMS = notebookCallMaxQueued.Milliseconds() + 1
	result := deliverNow(context.Background(), root, call)
	if result.OK || result.Code != "timeout" || result.Message != notebookTimeoutMessage {
		t.Fatalf("late call: %+v", result)
	}
	scan, _ := scanProjectsFolder(context.Background(), root)
	if len(scan) != 0 {
		t.Fatalf("a late call changed the folder: %+v", scan)
	}
}

func TestNotebookUnknownKindIsRefused(t *testing.T) {
	result := deliverNow(context.Background(), t.TempDir(), notebookCall{ID: "x", Kind: "delete_everything", Args: json.RawMessage("{}")})
	if result.OK || result.Code != "invalid" || result.Message != errNotebookKindUnknown.Error() {
		t.Fatalf("unknown kind: %+v", result)
	}
}

func TestNotebookMessagesMapToPlainWords(t *testing.T) {
	cases := []error{
		projectsfolder.ErrPageChanged, projectsfolder.ErrPageExists, projectsfolder.ErrPageNotFound,
		projectsfolder.ErrNotebookFull, projectsfolder.ErrDirty, projectsfolder.ErrTooLarge,
		projectsfolder.ErrSecretsTracked, projectsfolder.ErrUnsafeGitConfig, projectsfolder.ErrRootInvalid, projectsfolder.ErrVersionNotFound,
		projectsfolder.ErrNotNotebook, projectsfolder.ErrBadName, projectsfolder.ErrBadInput, errors.New("boom"),
		projectsfolder.ErrResultKept, projectsfolder.ErrResultNotKept, projectsfolder.ErrResultMissing, projectsfolder.ErrResultUnsupported,
		projectsfolder.ErrChangesClash, projectsfolder.ErrPagesChangedSince,
	}
	banned := regexp.MustCompile(`(?i)\b(chat(s|ted|ting)?|chatbot(s)?|assistant(s)?|repositor(y|ies)|repos?|branch(es|ed|ing)?|commit(s|ted|ting)?|merg(e|es|ed|ing)|conflict(s|ed|ing)?|revert(s|ed|ing)?|diffs?|git|version[ -]control|pull requests?|ask factory)\b`)
	for _, err := range cases {
		code, message := notebookMessage(err)
		if code == "" || message == "" {
			t.Fatalf("%v: empty code or message", err)
		}
		if banned.MatchString(message) {
			t.Fatalf("%v: message %q uses a banned word", err, message)
		}
	}
}

// deliverNow runs one call as if it had just been received from the Controller.
func deliverNow(ctx context.Context, root string, call notebookCall) notebookResult {
	return runNotebookDelivery(ctx, root, call, time.Now())
}
