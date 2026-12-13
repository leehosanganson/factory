package projectsfolder

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// reminderPageFor saves one page into a new notebook and returns the notebook's name.
func reminderPageFor(t *testing.T, folder *Folder, file, content string) string {
	t.Helper()
	name := newNotebookForTest(t, folder, "Renovation", "blank")
	if _, err := folder.SavePage(context.Background(), name, "pages/"+file, content, "", ActorYou, ""); err != nil {
		t.Fatalf("SavePage(%s): %v", file, err)
	}
	return name
}

// reminderLinesOf returns each reminder's line and text, in order.
func reminderLinesOf(t *testing.T, folder *Folder, name string) (PageReminderList, []string) {
	t.Helper()
	list, err := folder.PageReminders(context.Background(), name)
	if err != nil {
		t.Fatalf("PageReminders: %v", err)
	}
	var lines []string
	for _, reminder := range list.Reminders {
		lines = append(lines, fmt.Sprintf("%d %s %s", reminder.Line, reminder.Date, reminder.Text))
	}
	return list, lines
}

func TestPageRemindersReadBulletsTasksParagraphsAndTableRows(t *testing.T) {
	folder := openFolder(t, t.TempDir(), plentyLimits())
	name := reminderPageFor(t, folder, "plan.md", strings.Join([]string{
		"# Plan",
		"",
		"Plumber arrives @2026-12-18",
		"",
		"- [ ] Pay deposit @2026-12-18",
		"* Call the council @2027-01-04",
		"1. Order tiles @2026-12-20",
		"> Quote due @2026-12-19",
		"| Task | Due |",
		"| Hang door | @2026-12-21 |",
		"",
	}, "\n"))
	list, lines := reminderLinesOf(t, folder, name)
	want := []string{
		"3 2026-12-18 Plumber arrives",
		"5 2026-12-18 Pay deposit",
		"6 2027-01-04 Call the council",
		"7 2026-12-20 Order tiles",
		"8 2026-12-19 Quote due",
		"10 2026-12-21 Hang door",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("reminders =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if list.Truncated {
		t.Fatal("Truncated = true for a short page")
	}
	first := list.Reminders[0]
	if first.Page != "plan.md" || first.PageTitle != "Plan" {
		t.Fatalf("page = %q title %q, want plan.md and Plan", first.Page, first.PageTitle)
	}
}

func TestPageRemindersSkipCheckedTasksFencesAndInvalidDates(t *testing.T) {
	folder := openFolder(t, t.TempDir(), plentyLimits())
	name := reminderPageFor(t, folder, "plan.md", strings.Join([]string{
		"- [x] Done thing @2026-12-18",
		"- [X] Also done @2026-12-18",
		"- [ ] Open thing @2026-12-18",
		"```",
		"Code @2026-12-18",
		"```",
		"~~~",
		"Tilde @2026-12-18",
		"~~~",
		"Bad day @2026-02-30",
		"Bad month @2026-13-01",
		"Short @2026-1-5",
		"Real @2026-12-18",
	}, "\n"))
	_, lines := reminderLinesOf(t, folder, name)
	want := []string{"3 2026-12-18 Open thing", "13 2026-12-18 Real"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("reminders = %v, want %v", lines, want)
	}
}

func TestPageRemindersSkipCheckedQuotedTasksAndCloseFencesWithTheirOwnMarker(t *testing.T) {
	folder := openFolder(t, t.TempDir(), plentyLimits())
	name := reminderPageFor(t, folder, "plan.md", strings.Join([]string{
		"> - [x] Quoted done @2026-12-18",
		"> - [ ] Quoted open @2026-12-19",
		"~~~",
		"```",
		"Still code @2026-12-20",
		"```",
		"~~~",
		"After tilde fence @2026-12-21",
		"```",
		"Inside backtick @2026-12-22",
		"~~~",
		"Still backtick code @2026-12-23",
		"```",
		"After backtick fence @2026-12-24",
	}, "\n"))
	_, lines := reminderLinesOf(t, folder, name)
	want := []string{"2 2026-12-19 Quoted open", "8 2026-12-21 After tilde fence", "14 2026-12-24 After backtick fence"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("reminders = %v, want %v", lines, want)
	}
}

func TestPageRemindersIgnoreEmailLikeAndGluedText(t *testing.T) {
	folder := openFolder(t, t.TempDir(), plentyLimits())
	name := reminderPageFor(t, folder, "plan.md", strings.Join([]string{
		"Write to ana@2026-12-18.example",
		"mail@2026-12-18",
		"Ticket #12@2026-12-18",
		"Due @2026-12-18x",
		"Due @2026-12-18_later",
	}, "\n"))
	_, lines := reminderLinesOf(t, folder, name)
	if len(lines) != 0 {
		t.Fatalf("reminders = %v, want none", lines)
	}
}

func TestPageRemindersCutLongTextAndCapTheList(t *testing.T) {
	folder := openFolder(t, t.TempDir(), plentyLimits())
	long := strings.Repeat("a", 130) + " @2026-12-18"
	var rows []string
	for i := 0; i < MaxPageReminders+5; i++ {
		rows = append(rows, fmt.Sprintf("Item %03d @2026-12-18", i))
	}
	name := reminderPageFor(t, folder, "long.md", long+"\n")
	list, _ := reminderLinesOf(t, folder, name)
	if len(list.Reminders) != 1 {
		t.Fatalf("reminders = %d, want 1", len(list.Reminders))
	}
	text := list.Reminders[0].Text
	if utf8.RuneCountInString(text) != 120 || !strings.HasSuffix(text, "…") || strings.Contains(text, "@") {
		t.Fatalf("text = %q (%d runes), want 120 runes ending in an ellipsis and no marker", text, utf8.RuneCountInString(text))
	}

	many := reminderPageFor(t, folder, "many.md", strings.Join(rows, "\n")+"\n")
	capped, _ := reminderLinesOf(t, folder, many)
	if len(capped.Reminders) != MaxPageReminders || !capped.Truncated {
		t.Fatalf("reminders = %d truncated = %v, want %d and true", len(capped.Reminders), capped.Truncated, MaxPageReminders)
	}
}

func TestPageRemindersSkipPagesTheListSkips(t *testing.T) {
	root := t.TempDir()
	folder := openFolder(t, root, plentyLimits())
	name := reminderPageFor(t, folder, "plan.md", "Good @2026-12-18\n")
	pages := filepath.Join(root, name, "pages")
	if err := os.WriteFile(filepath.Join(pages, "bad.md"), []byte("Bad @2026-12-18\xff\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pages, "Upper.md"), []byte("Upper @2026-12-18\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(pages, "plan.md"), filepath.Join(pages, "link.md")); err != nil {
		t.Fatal(err)
	}
	_, lines := reminderLinesOf(t, folder, name)
	want := []string{"1 2026-12-18 Good"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("reminders = %v, want %v", lines, want)
	}
}
