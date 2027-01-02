package runtime

import (
	"context"
	"encoding/json"
	"testing"
)

func TestNotebookExportCallSendsEachListedPageWithItsText(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	created := deliverNow(ctx, root, notebookCallFor(t, "e1", "create", "", map[string]string{"title": "Export round trip", "template": "blank"}))
	if !created.OK {
		t.Fatalf("create: %+v", created)
	}
	var made struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(created.Data, &made); err != nil || made.Name == "" {
		t.Fatalf("create data=%s err=%v", created.Data, err)
	}
	exported := deliverNow(ctx, root, notebookCallFor(t, "e2", "export_pages", made.Name, map[string]string{}))
	if !exported.OK {
		t.Fatalf("export: %+v", exported)
	}
	var export struct {
		Pages []struct {
			File    string `json:"file"`
			Content string `json:"content"`
		} `json:"pages"`
	}
	if err := json.Unmarshal(exported.Data, &export); err != nil {
		t.Fatalf("export data=%s err=%v", exported.Data, err)
	}
	if len(export.Pages) == 0 {
		t.Fatalf("export listed no pages: %s", exported.Data)
	}
	for _, page := range export.Pages {
		if page.File == "" || page.Content == "" {
			t.Fatalf("export page %+v has no file or text", page)
		}
	}
}
