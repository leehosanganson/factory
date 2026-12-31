package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	restserver "github.com/leehosanganson/factory/internal/server"
)

// serveNotebookWorker answers the notebook calls that answer returns data for, as a Worker does. A call
// that answer does not handle is left unanswered, as a silent Worker leaves it. stop ends the answering.
func serveNotebookWorker(handler *Handler, answer func(op notebookOpDeliver) (any, bool)) (stop func()) {
	return serveNamedNotebookWorker(handler, "worker-one", answer)
}

func serveNamedNotebookWorker(handler *Handler, id string, answer func(op notebookOpDeliver) (any, bool)) (stop func()) {
	done := make(chan struct{})
	var once sync.Once
	// The first sync runs before the caller asks, so the Controller already has a Worker when the request starts.
	handler.syncNotebooks(notebookSyncRequest{WorkerID: id, BootID: "boot-one"})
	go func() {
		var results []notebookResultDTO
		for {
			select {
			case <-done:
				return
			default:
			}
			response := handler.syncNotebooks(notebookSyncRequest{WorkerID: id, BootID: "boot-one", Results: results})
			results = nil
			for _, op := range response.Ops {
				data, ok := answer(op)
				if !ok {
					continue
				}
				raw, err := json.Marshal(data)
				if err != nil {
					continue
				}
				results = append(results, notebookResultDTO{ID: op.ID, OK: true, Message: "Done.", Data: raw})
			}
			time.Sleep(time.Millisecond)
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}

// reminderNotebooks is an operator handler whose folder holds the named ready notebooks, each titled "<name> notes".
func reminderNotebooks(t *testing.T, names ...string) *Handler {
	t.Helper()
	clock := time.Now().UTC()
	handler := notebookTestHandler(t, &clock)
	projects := []FolderProject{}
	for _, name := range names {
		projects = append(projects, FolderProject{Name: name, State: "ready", Versioned: true, Kind: "notebook", Title: name + " notes"})
	}
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: projects})
	return handler
}

// reminderLine is one dated line as a Worker answers it.
func reminderLine(page string, line int, text, date string) map[string]any {
	return map[string]any{"page": page, "page_title": strings.TrimSuffix(page, ".md") + " page", "line": line, "text": text, "date": date}
}

// reminderLineAt is a dated line with a time, as "@2026-12-18 14:30" gives.
func reminderLineAt(page string, line int, text, date, clock string) map[string]any {
	answer := reminderLine(page, line, text, date)
	answer["time"] = clock
	return answer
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
			handler := reminderNotebooks(t, "plan")
			stop := serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
				if op.Kind != "reminders" {
					return nil, false
				}
				return map[string]any{"reminders": []map[string]any{
					reminderLine("bath.md", 1, "Old bill", day(-8)),
					reminderLine("bath.md", 2, "Pay deposit", day(-1)),
					reminderLine("bath.md", 3, "Tiler starts", day(0)),
					reminderLine("bath.md", 4, "Sunday check", day(6)),
					reminderLine("bath.md", 5, "Next Monday", day(7)),
				}, "truncated": false}, true
			})
			defer stop()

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
	handler := reminderNotebooks(t, "alpha", "beta")
	stop := serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind != "reminders" {
			return nil, false
		}
		var lines []map[string]any
		for line := 1; line <= 30; line++ {
			lines = append(lines, reminderLine("a.md", line, "Alpha", today))
		}
		if op.Notebook == "beta" {
			return map[string]any{"reminders": []map[string]any{}, "truncated": false}, true
		}
		return map[string]any{"reminders": lines, "truncated": false}, true
	})
	defer stop()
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
	handler := reminderNotebooks(t, names...)
	asked := map[string]bool{}
	stop := serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind != "reminders" {
			return nil, false
		}
		asked[op.Notebook] = true
		var lines []map[string]any
		for line := 1; line <= 4; line++ {
			lines = append(lines, reminderLine("p.md", line, "Item", today))
		}
		return map[string]any{"reminders": lines, "truncated": false}, true
	})
	defer stop()
	response := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	rows, digest := digestReminderRows(t, response.Body.Bytes())
	if len(asked) != 20 {
		t.Fatalf("asked %d notebooks, want 20", len(asked))
	}
	if len(rows) != 50 || !digest.RemindersTruncated {
		t.Fatalf("reminders = %d truncated = %v, want 50 and true", len(rows), digest.RemindersTruncated)
	}
}

func TestDigestRemindersAreForEveryoneWhoCanOpenNotebooksAndSilentWorkersAreIgnored(t *testing.T) {
	monday := mondayIn(time.UTC)
	today := monday.Format(digestDateLayout)
	handler := reminderNotebooks(t, "plan")
	stop := serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
		return map[string]any{"reminders": []map[string]any{reminderLine("p.md", 1, "Pay", today)}, "truncated": false}, op.Kind == "reminders"
	})
	defer stop()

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

	stop()
	// The Worker has synced but never answers, so the call times out rather than finding no Worker.
	notebookWorkerSync(handler)
	saved := notebookWaitTimeout
	notebookWaitTimeout = 20 * time.Millisecond
	defer func() { notebookWaitTimeout = saved }()
	silent := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	if silent.Code != http.StatusOK || strings.Contains(silent.Body.String(), `"reminders"`) {
		t.Fatalf("silent Worker digest status=%d body=%s, want 200 with no reminders", silent.Code, silent.Body.String())
	}
}

// A silent Worker with several notebooks costs one wait, because all of them are asked together.
func TestDigestWaitsOnceForASilentWorker(t *testing.T) {
	today := mondayIn(time.UTC).Format(digestDateLayout)
	handler := reminderNotebooks(t, "a", "b", "c", "d", "e")
	finishedHandOff(t, handler, "a")
	finishedHandOff(t, handler, "b")
	var mu sync.Mutex
	asked := map[string]bool{}
	stop := serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
		mu.Lock()
		defer mu.Unlock()
		asked[op.Kind+" "+op.Notebook] = true
		return nil, false
	})
	defer stop()
	saved := notebookWaitTimeout
	notebookWaitTimeout = 300 * time.Millisecond
	defer func() { notebookWaitTimeout = saved }()

	started := time.Now()
	response := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	elapsed := time.Since(started)
	if response.Code != http.StatusOK || strings.Contains(response.Body.String(), `"reminders"`) {
		t.Fatalf("silent Worker digest status=%d body=%s, want 200 with no reminders", response.Code, response.Body.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 7 {
		t.Fatalf("asked %v, want the dated lines of five notebooks and the waiting results of two", asked)
	}
	if elapsed >= 3*notebookWaitTimeout {
		t.Fatalf("digest took %v with a silent Worker, want about one %v wait", elapsed, notebookWaitTimeout)
	}
}

// Everything a digest asks its notebooks shares one budget, so a Worker that answers too slowly cannot hold the page for a full wait.
func TestDigestNotebooksShareOneBudget(t *testing.T) {
	today := mondayIn(time.UTC).Format(digestDateLayout)
	handler := reminderNotebooks(t, "a")
	stop := serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) { return nil, false })
	defer stop()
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
// that is not HH:MM is dropped, so the line shows as one without a time.
func TestDigestRemindersCarryTheirTimeAndSortByIt(t *testing.T) {
	today := mondayIn(time.UTC).Format(digestDateLayout)
	handler := reminderNotebooks(t, "house")
	stop := serveNotebookWorker(handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind != "reminders" {
			return nil, false
		}
		return map[string]any{"reminders": []map[string]any{
			reminderLineAt("plan.md", 1, "Call the lender", today, "14:30"),
			reminderLineAt("plan.md", 2, "Surveyor", today, "09:15"),
			reminderLine("plan.md", 3, "Bin day", today),
			reminderLineAt("plan.md", 4, "Odd time", today, "25:00"),
		}, "truncated": false}, true
	})
	defer stop()
	response := operatorRequest(handler, http.MethodGet, "/v1/digest?tz=UTC&week_start="+today, "")
	_, digest := digestReminderRows(t, response.Body.Bytes())
	var got []string
	for _, item := range digest.Reminders {
		got = append(got, fmt.Sprintf("[%s] %s", item.Time, item.Text))
	}
	want := []string{"[] Bin day", "[] Odd time", "[09:15] Surveyor", "[14:30] Call the lender"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("reminders =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(response.Body.String(), `"time":"14:30"`) || strings.Contains(response.Body.String(), `"time":""`) {
		t.Fatalf("digest JSON = %s, want time only on timed lines", response.Body.String())
	}
}
