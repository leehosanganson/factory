package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// reminderNotebooks is an operator handler with the named notebooks, each titled "<name> notes".
func reminderNotebooks(t *testing.T, names ...string) (*Handler, *memoryNotes) {
	t.Helper()
	clock := time.Now().UTC()
	handler, notes := noteTestHandler(t, &clock, nil)
	clear(notes.titles)
	for _, name := range names {
		notes.titles[name] = name + " notes"
	}
	return handler, notes
}

// datedLine is a line of a page with a date, and a time when clock is set.
type datedLine struct {
	page              string
	line              int
	text, date, clock string
}

func reminderLine(page string, line int, text, date string) datedLine {
	return datedLine{page, line, text, date, ""}
}

func reminderLineAt(page string, line int, text, date, clock string) datedLine {
	return datedLine{page, line, text, date, clock}
}

// setDated makes the lines all that the notebook holds.
func (m *memoryNotes) setDated(notebook string, lines ...datedLine) {
	pages := map[string][]string{}
	for _, line := range lines {
		page := pages[line.page]
		for len(page) < line.line {
			page = append(page, "")
		}
		page[line.line-1] = strings.TrimSpace("- [ ] " + line.text + " @" + line.date + " " + line.clock)
		pages[line.page] = page
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.DeleteFunc(m.pages, func(key, _ string) bool { return strings.HasPrefix(key, notebook+"/") })
	for page, text := range pages {
		m.pages[notebook+"/pages/"+page] = strings.Join(text, "\n") + "\n"
	}
}

// askedNotes lets answer run before each scan and each list of waiting work, and tells which were asked for, once each.
func askedNotes(notes *memoryNotes, answer func(ctx context.Context, call, notebook string) error) func() []string {
	var mu sync.Mutex
	asked := map[string]bool{}
	notes.before = func(ctx context.Context, call, notebook string) error {
		mu.Lock()
		asked[call+" "+notebook] = true
		mu.Unlock()
		if answer == nil {
			return nil
		}
		return answer(ctx, call, notebook)
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Sorted(maps.Keys(asked))
	}
}

// digestReminderRows decodes the digest's reminders as "notebook page line date overdue text" rows.
func digestReminderRows(t *testing.T, body []byte) ([]string, digestResponse) {
	t.Helper()
	var digest digestResponse
	if err := json.Unmarshal(body, &digest); err != nil {
		t.Fatalf("decode digest: %v body=%s", err, body)
	}
	var rows []string
	for _, item := range digest.Reminders {
		rows = append(rows, fmt.Sprintf("%s %s %d %s %t %s", item.Notebook, item.Page, item.Line, item.Date, item.Overdue, item.Text))
	}
	return rows, digest
}

// mondayIn is the Monday, at midnight in loc, of the week that contains the current time.
func mondayIn(loc *time.Location) time.Time {
	return startOfDigestWeek(time.Now(), loc)
}

func TestDigestShowsRemindersOfTheViewedWeekAndOverdueOnlyOnTheCurrentWeek(t *testing.T) {
	for _, zone := range []string{"Australia/Sydney", "America/Los_Angeles"} {
		t.Run(zone, func(t *testing.T) {
			loc, err := time.LoadLocation(zone)
			if err != nil {
				t.Fatal(err)
			}
			monday := mondayIn(loc)
			day := func(offset int) string { return monday.AddDate(0, 0, offset).Format(digestDateLayout) }
			handler, notes := reminderNotebooks(t, "plan")
			notes.setDated("plan",
				reminderLine("bath.md", 1, "Old bill", day(-8)),
				reminderLine("bath.md", 2, "Pay deposit", day(-1)),
				reminderLine("bath.md", 3, "Tiler starts", day(0)),
				reminderLine("bath.md", 4, "Sunday check", day(6)),
				reminderLine("bath.md", 5, "Next Monday", day(7)),
			)

			current := operatorRequest(handler, http.MethodGet, "/v1/digest?tz="+zone+"&week_start="+monday.Format(digestDateLayout), "")
			if current.Code != http.StatusOK {
				t.Fatalf("current week status = %d body=%s", current.Code, current.Body.String())
			}
			rows, digest := digestReminderRows(t, current.Body.Bytes())
			want := []string{
				"plan bath.md 1 " + day(-8) + " true Old bill",
				"plan bath.md 2 " + day(-1) + " true Pay deposit",
				"plan bath.md 3 " + day(0) + " false Tiler starts",
				"plan bath.md 4 " + day(6) + " false Sunday check",
			}
			if strings.Join(rows, "\n") != strings.Join(want, "\n") {
				t.Fatalf("current week reminders =\n%s\nwant\n%s", strings.Join(rows, "\n"), strings.Join(want, "\n"))
			}
			if digest.Counts != (digestCounts{}) {
				t.Fatalf("counts = %+v, reminders must not change counts", digest.Counts)
			}

			previous := operatorRequest(handler, http.MethodGet, "/v1/digest?tz="+zone+"&week_start="+monday.AddDate(0, 0, -7).Format(digestDateLayout), "")
			rows, _ = digestReminderRows(t, previous.Body.Bytes())
			wantPrevious := []string{"plan bath.md 2 " + day(-1) + " false Pay deposit"}
			if strings.Join(rows, "\n") != strings.Join(wantPrevious, "\n") {
				t.Fatalf("previous week reminders =\n%s\nwant\n%s", strings.Join(rows, "\n"), strings.Join(wantPrevious, "\n"))
			}
		})
	}
}

func TestDigestRemindersAreSortedAndCapped(t *testing.T) {
	loc := time.UTC
	monday := mondayIn(loc)
	today := monday.Format(digestDateLayout)
	handler, notes := reminderNotebooks(t, "alpha", "beta")
	var lines []datedLine
	for line := 1; line <= 30; line++ {
		lines = append(lines, reminderLine("a.md", line, "Alpha", today))
	}
	notes.setDated("alpha", lines...)
	response := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	rows, digest := digestReminderRows(t, response.Body.Bytes())
	if len(rows) != 30 || digest.RemindersTruncated {
		t.Fatalf("reminders = %d truncated = %v, want 30 and false", len(rows), digest.RemindersTruncated)
	}
	if !strings.HasPrefix(rows[0], "alpha a.md 1 ") || !strings.HasPrefix(rows[29], "alpha a.md 30 ") {
		t.Fatalf("order = %s ... %s", rows[0], rows[29])
	}
}

func TestDigestRemindersCapAt50AndTwentyNotebooks(t *testing.T) {
	monday := mondayIn(time.UTC)
	today := monday.Format(digestDateLayout)
	var names []string
	for i := 0; i < 21; i++ {
		names = append(names, fmt.Sprintf("n%02d", i))
	}
	handler, notes := reminderNotebooks(t, names...)
	for _, name := range names {
		var lines []datedLine
		for line := 1; line <= 4; line++ {
			lines = append(lines, reminderLine("p.md", line, "Item", today))
		}
		notes.setDated(name, lines...)
	}
	asked := askedNotes(notes, nil)
	response := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	rows, digest := digestReminderRows(t, response.Body.Bytes())
	if got := asked(); len(got) != 20 {
		t.Fatalf("asked %q, want 20 notebooks", got)
	}
	if len(rows) != 50 || !digest.RemindersTruncated {
		t.Fatalf("reminders = %d truncated = %v, want 50 and true", len(rows), digest.RemindersTruncated)
	}
}

func TestDigestRemindersAreForEveryoneWhoCanOpenNotebooksAndSilentNotebooksAreIgnored(t *testing.T) {
	monday := mondayIn(time.UTC)
	today := monday.Format(digestDateLayout)
	handler, notes := reminderNotebooks(t, "plan")
	notes.setDated("plan", reminderLine("p.md", 1, "Pay", today))

	get := func() *http.Request {
		return httptest.NewRequest(http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, nil)
	}
	alice := restserver.Principal{ID: "alice", Role: "submitter"}
	operator := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	submitter := httptest.NewRecorder()
	handler.ServeAsDashboardSubmitter(submitter, get(), alice)
	for role, response := range map[string]*httptest.ResponseRecorder{"operator": operator, "submitter": submitter} {
		if rows, _ := digestReminderRows(t, response.Body.Bytes()); response.Code != http.StatusOK || len(rows) != 1 || rows[0] != "plan p.md 1 "+today+" false Pay" {
			t.Fatalf("%s digest status=%d reminders=%v, want the dated line", role, response.Code, rows)
		}
	}
	// An API token cannot open notebooks as a submitter, so it does not get their lines either.
	token := httptest.NewRecorder()
	handler.serveHTTP(token, get(), &alice)
	if token.Code != http.StatusOK || strings.Contains(token.Body.String(), `"reminders"`) {
		t.Fatalf("submitter API token digest status=%d body=%s, want no reminders", token.Code, token.Body.String())
	}
	signedOut := httptest.NewRecorder()
	handler.ServeHTTP(signedOut, get())
	if signedOut.Code != http.StatusUnauthorized || strings.Contains(signedOut.Body.String(), "Pay") {
		t.Fatalf("signed-out digest status=%d body=%s, want 401", signedOut.Code, signedOut.Body.String())
	}

	notes.before = neverAnswer
	saved := notebookWaitTimeout
	notebookWaitTimeout = 20 * time.Millisecond
	defer func() { notebookWaitTimeout = saved }()
	silent := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	if silent.Code != http.StatusOK || strings.Contains(silent.Body.String(), `"reminders"`) {
		t.Fatalf("silent notebook digest status=%d body=%s, want 200 with no reminders", silent.Code, silent.Body.String())
	}
}

// Several silent notebooks cost one wait, because all of them are asked together.
func TestDigestWaitsOnceForSilentNotebooks(t *testing.T) {
	today := mondayIn(time.UTC).Format(digestDateLayout)
	handler, notes := reminderNotebooks(t, "a", "b", "c", "d", "e")
	finishedHandOff(t, handler, "a")
	finishedHandOff(t, handler, "b")
	asked := askedNotes(notes, neverAnswer)
	saved := notebookWaitTimeout
	notebookWaitTimeout = 300 * time.Millisecond
	defer func() { notebookWaitTimeout = saved }()

	started := time.Now()
	response := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	elapsed := time.Since(started)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"reminders"`) {
		t.Fatalf("silent notebook digest status=%d body=%s, want 200 with no reminders", response.Code, response.Body.String())
	}
	if got := asked(); len(got) != 7 {
		t.Fatalf("asked %v, want the dated lines of five notebooks and the waiting results of two", got)
	}
	if elapsed >= 3*notebookWaitTimeout {
		t.Fatalf("digest took %v with silent notebooks, want about one %v wait", elapsed, notebookWaitTimeout)
	}
}

// Everything a digest asks its notebooks shares one budget, so notebooks that answer too slowly cannot hold the page for a full wait.
func TestDigestNotebooksShareOneBudget(t *testing.T) {
	today := mondayIn(time.UTC).Format(digestDateLayout)
	handler, notes := reminderNotebooks(t, "a")
	notes.before = neverAnswer
	saved := digestNotebooksBudget
	digestNotebooksBudget = 150 * time.Millisecond
	defer func() { digestNotebooksBudget = saved }()

	started := time.Now()
	response := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	elapsed := time.Since(started)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"reminders"`) {
		t.Fatalf("digest status=%d body=%s, want 200 with no reminders", response.Code, response.Body.String())
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("digest took %v, want the budget to cut the %v call wait short", elapsed, notebookWaitTimeout)
	}
}

// TestDigestRemindersCarryTheirTimeAndSortByIt lists a day's lines without a time first, then by time. A time
// that is not HH:MM stays in the text, so the line shows as one without a time.
func TestDigestRemindersCarryTheirTimeAndSortByIt(t *testing.T) {
	today := mondayIn(time.UTC).Format(digestDateLayout)
	handler, notes := reminderNotebooks(t, "house")
	notes.setDated("house",
		reminderLineAt("plan.md", 1, "Call the lender", today, "14:30"),
		reminderLineAt("plan.md", 2, "Surveyor", today, "09:15"),
		reminderLine("plan.md", 3, "Bin day", today),
		reminderLineAt("plan.md", 4, "Odd time", today, "25:00"),
	)
	response := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	_, digest := digestReminderRows(t, response.Body.Bytes())
	var got []string
	for _, item := range digest.Reminders {
		got = append(got, fmt.Sprintf("[%s] %s", item.Time, item.Text))
	}
	want := []string{"[] Bin day", "[] Odd time 25:00", "[09:15] Surveyor", "[14:30] Call the lender"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("reminders =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(response.Body.String(), `"time":"14:30"`) || strings.Contains(response.Body.String(), `"time":""`) {
		t.Fatalf("digest JSON = %s, want time only on timed lines", response.Body.String())
	}
}
