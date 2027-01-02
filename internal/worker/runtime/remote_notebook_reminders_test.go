package runtime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotebookRemindersCallAnswersTheDatedLines(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	created := deliverNow(ctx, root, notebookCallFor(t, "c1", "create", "", map[string]string{"title": "Home renovation", "template": "blank"}))
	var made struct {
		Name string `json:"name"`
	}
	if !created.OK || json.Unmarshal(created.Data, &made) != nil || made.Name == "" {
		t.Fatalf("create: %+v", created)
	}
	page := filepath.Join(root, made.Name, "pages", "plan.md")
	if err := os.WriteFile(page, []byte("# Plan\n\n- [ ] Pay deposit @2026-12-18\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	answer := deliverNow(ctx, root, notebookCallFor(t, "r1", "reminders", made.Name, map[string]string{}))
	if !answer.OK {
		t.Fatalf("reminders: %+v", answer)
	}
	var got struct {
		Reminders []struct {
			Page      string `json:"page"`
			PageTitle string `json:"page_title"`
			Line      int    `json:"line"`
			Text      string `json:"text"`
			Date      string `json:"date"`
		} `json:"reminders"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(answer.Data, &got); err != nil {
		t.Fatalf("data=%s err=%v", answer.Data, err)
	}
	if len(got.Reminders) != 1 || got.Reminders[0].Text != "Pay deposit" || got.Reminders[0].Date != "2026-12-18" || got.Reminders[0].Page != "plan.md" || got.Reminders[0].Line != 3 || got.Truncated {
		t.Fatalf("answer = %s", answer.Data)
	}
	if strings.Contains(string(answer.Data), "@2026") {
		t.Fatalf("marker leaked into the answer: %s", answer.Data)
	}
}
