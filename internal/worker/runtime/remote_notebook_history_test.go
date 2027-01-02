package runtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// A notebook's history is read through the call channel: list the versions, read an old one,
// restore it, and refuse a restore on a stale base with the plain page-changed answer.
func TestNotebookHistoryCallsRoundTripThroughTheFolder(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	created := deliverNow(ctx, root, notebookCallFor(t, "h1", "create", "", map[string]string{"title": "History round trip", "template": "blank"}))
	if !created.OK {
		t.Fatalf("create: %+v", created)
	}
	var made struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(created.Data, &made); err != nil || made.Name == "" {
		t.Fatalf("create data=%s err=%v", created.Data, err)
	}
	page := "pages/welcome.md"
	read := deliverNow(ctx, root, notebookCallFor(t, "h2", "read_page", made.Name, map[string]string{"path": page}))
	var first struct {
		Page notebookPageDTO `json:"page"`
	}
	if !read.OK || json.Unmarshal(read.Data, &first) != nil {
		t.Fatalf("read: %+v", read)
	}
	saved := deliverNow(ctx, root, notebookCallFor(t, "h3", "save_page", made.Name, map[string]string{"path": page, "content": "# Mine\n", "base_hash": first.Page.Hash}))
	if !saved.OK {
		t.Fatalf("save: %+v", saved)
	}

	history := deliverNow(ctx, root, notebookCallFor(t, "h4", "history", made.Name, map[string]string{"path": page}))
	var listed struct {
		Versions []struct {
			ID          string `json:"id"`
			Who         string `json:"who"`
			Description string `json:"description"`
		} `json:"versions"`
		Truncated bool `json:"truncated"`
	}
	if !history.OK || json.Unmarshal(history.Data, &listed) != nil || len(listed.Versions) != 2 {
		t.Fatalf("history: %+v", history)
	}
	latest := deliverNow(ctx, root, notebookCallFor(t, "latest", "history", made.Name, map[string]string{"path": page, "latest": "yes"}))
	var one struct {
		Versions []struct {
			ID             string
			Added, Removed int
		}
	}
	if !latest.OK || json.Unmarshal(latest.Data, &one) != nil || len(one.Versions) != 1 || one.Versions[0].ID != listed.Versions[0].ID || one.Versions[0].Added != 0 || one.Versions[0].Removed != 0 {
		t.Fatal("expected only the latest version without line counts")
	}
	if listed.Versions[0].Who != "Before names were recorded" || listed.Versions[1].Who != "Factory" || listed.Truncated {
		t.Fatalf("history versions = %+v", listed.Versions)
	}
	original := listed.Versions[1].ID

	old := deliverNow(ctx, root, notebookCallFor(t, "h5", "read_version", made.Name, map[string]string{"path": page, "version": original}))
	var oldPage struct {
		Content string `json:"content"`
	}
	if !old.OK || json.Unmarshal(old.Data, &oldPage) != nil || !strings.Contains(oldPage.Content, "Welcome") {
		t.Fatalf("read version: %+v", old)
	}

	current := deliverNow(ctx, root, notebookCallFor(t, "h6", "restore_page", made.Name, map[string]string{"path": page, "version": original, "base_hash": first.Page.Hash}))
	if current.OK || current.Code != "page_changed" || current.Message != "This page changed while you were editing. Reload it to see the new version." {
		t.Fatalf("stale restore = %+v, want page_changed", current)
	}

	fresh := deliverNow(ctx, root, notebookCallFor(t, "h7", "read_page", made.Name, map[string]string{"path": page}))
	if err := json.Unmarshal(fresh.Data, &first); err != nil {
		t.Fatal(err)
	}
	credits := projectsfolder.EncodeContributors([]projectsfolder.Contribution{{Person: "p1", Name: "Mira"}})
	restored := deliverNow(ctx, root, notebookCallFor(t, "h8", "restore_page", made.Name, map[string]string{"path": page, "credits": credits, "version": original, "base_hash": first.Page.Hash}))
	if !restored.OK {
		t.Fatalf("restore: %+v", restored)
	}
	for _, include := range []string{"yes", ""} {
		args := map[string]string{"path": page}
		if include != "" {
			args["include_credits"] = include
		}
		result := deliverNow(ctx, root, notebookCallFor(t, "hist", "history", made.Name, args))
		if !result.OK || strings.Contains(string(result.Data), credits) != (include == "yes") {
			t.Fatalf("history for %q: %s", include, result.Data)
		}
	}
	again := deliverNow(ctx, root, notebookCallFor(t, "h9", "read_page", made.Name, map[string]string{"path": page}))
	if !again.OK || !strings.Contains(string(again.Data), "Welcome") {
		t.Fatalf("page after restore = %s", again.Data)
	}

	missing := deliverNow(ctx, root, notebookCallFor(t, "h10", "read_version", made.Name, map[string]string{"path": page, "version": strings.Repeat("0", 40)}))
	if missing.OK || missing.Code != "not_found" || strings.Contains(missing.Message, "git") {
		t.Fatalf("unknown version = %+v", missing)
	}
}
