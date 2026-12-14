package restapi

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// reminderSetup is an operator handler with one ready notebook, "home", titled "home notes", whose Worker
// answers the reminders call with lines, and a saved phone alert link that posts to service.
type reminderSetup struct {
	handler *Handler
	service *fakeAlertService
	clock   *time.Time
	path    string
	mu      sync.Mutex
	lines   []map[string]any
	// silent leaves the reminders call unanswered; asked counts the calls the Worker received.
	silent bool
	asked  int
}

func (s *reminderSetup) setLines(lines ...map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = lines
}

// newReminderSetup saves link as the operator, from a browser in zone. A link on ntfy.sh reaches the fake
// service through redirectTransport, so no message leaves the test.
func newReminderSetup(t *testing.T, link, zone string, now time.Time) *reminderSetup {
	t.Helper()
	service := &fakeAlertService{}
	server := httptest.NewServer(service)
	t.Cleanup(server.Close)
	setup := &reminderSetup{service: service, clock: &now}
	setup.handler = reminderNotebooks(t, "home")
	setup.handler.now = func() time.Time { return *setup.clock }
	setup.path = filepath.Join(t.TempDir(), "phone-alerts.json")
	alerts, err := newPhoneAlerts(setup.path, [32]byte{9})
	if err != nil {
		t.Fatal(err)
	}
	alerts.client.Transport = redirectTransport{target: strings.TrimPrefix(server.URL, "http://")}
	setup.handler.alerts = alerts
	stop := serveNotebookWorker(setup.handler, func(op notebookOpDeliver) (any, bool) {
		if op.Kind != "reminders" {
			return nil, false
		}
		setup.mu.Lock()
		defer setup.mu.Unlock()
		setup.asked++
		if setup.silent {
			return nil, false
		}
		return map[string]any{"reminders": setup.lines, "truncated": false}, true
	})
	t.Cleanup(stop)
	body := `{"action":"save","url":"` + link + `","origin":"https://factory.example","time_zone":"` + zone + `"}`
	if response := postAlerts(t, setup.handler, namedPrincipalToken("admin"), body); response.Code != 200 {
		t.Fatalf("save: %d %s", response.Code, response.Body.String())
	}
	return setup
}

func (s *reminderSetup) check(t *testing.T) []receivedAlert {
	t.Helper()
	if err := s.handler.SendNotebookReminders(context.Background()); err != nil {
		t.Fatal(err)
	}
	return s.service.messages()
}

const privateLink = "https://hooks.slack.com/services/T0/B0/x"

func TestNotebookReminderIsSentOnceOnItsDayAfterEightInTheMorning(t *testing.T) {
	early := time.Date(2026, 12, 18, 7, 59, 0, 0, time.UTC)
	setup := newReminderSetup(t, privateLink, "UTC", early)
	setup.setLines(
		reminderLine("bills.md", 3, "Pay rent", "2026-12-18"),
		reminderLine("bills.md", 4, "Old bill", "2026-12-17"),
		reminderLine("bills.md", 5, "Next bill", "2026-12-19"),
	)
	if got := setup.check(t); len(got) != 0 {
		t.Fatalf("sent before 08:00: %+v", got)
	}
	*setup.clock = time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	got := setup.check(t)
	if len(got) != 1 || !strings.Contains(got[0].body, "Due today: Pay rent") || !strings.Contains(got[0].body, "home notes") {
		t.Fatalf("want one reminder naming the line and the notebook, got %+v", got)
	}
	for _, other := range []string{"Old bill", "Next bill"} {
		if strings.Contains(got[0].body, other) {
			t.Fatalf("an overdue or future line was sent: %+v", got)
		}
	}
	*setup.clock = time.Date(2026, 12, 18, 21, 0, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("a later check sent again: %+v", got)
	}

	// A restart reads the sent marker back from the sealed file.
	reloaded, err := newPhoneAlerts(setup.path, [32]byte{9})
	if err != nil {
		t.Fatal(err)
	}
	reloaded.client = setup.handler.alerts.client
	setup.handler.alerts = reloaded
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("a restart sent again: %+v", got)
	}

	// The next day the line is overdue and is not sent.
	*setup.clock = time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC)
	setup.setLines(reminderLine("bills.md", 3, "Pay rent", "2026-12-18"))
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("an overdue line was sent: %+v", got)
	}
}

func TestNotebookReminderOnPublicNtfyNamesNothing(t *testing.T) {
	setup := newReminderSetup(t, "https://ntfy.sh/factory-secret-topic", "UTC", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	setup.setLines(reminderLine("bills.md", 3, "Pay rent", "2026-12-18"))
	got := setup.check(t)
	if len(got) != 1 || got[0].title != "A dated note in your notebook is due today" {
		t.Fatalf("want one unnamed reminder, got %+v", got)
	}
	for _, private := range []string{"rent", "home", "bills"} {
		if strings.Contains(got[0].title+got[0].body+got[0].click, private) {
			t.Fatalf("a public ntfy.sh reminder holds %q: %+v", private, got[0])
		}
	}
	if got[0].click != "https://factory.example/ui/" {
		t.Fatalf("public reminder link = %q, want the Factory front page", got[0].click)
	}
}

func TestNotebookReminderOnOwnNtfyServerNamesTheLineAndNotebook(t *testing.T) {
	setup := newReminderSetup(t, "https://ntfy.example.com/topic", "UTC", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	setup.setLines(reminderLine("bills.md", 3, "  Pay   rent  ", "2026-12-18"))
	got := setup.check(t)
	if len(got) != 1 || got[0].title != "Due today: Pay rent" || got[0].body != "From your notebook home notes." {
		t.Fatalf("own server reminder = %+v", got)
	}
	if got[0].click != "https://factory.example/ui/#notebook/home/bills.md" {
		t.Fatalf("own server reminder link = %q, want the page", got[0].click)
	}
}

// TestNotebookReminderUsesTheSavedTimeZone checks the day boundary in the zone of the browser that saved the link.
// At 07:30 UTC on 18 December it is still 17 December, 23:30, in Los Angeles.
func TestNotebookReminderUsesTheSavedTimeZone(t *testing.T) {
	now := time.Date(2026, 12, 18, 7, 30, 0, 0, time.UTC)
	setup := newReminderSetup(t, privateLink, "America/Los_Angeles", now)
	setup.setLines(
		reminderLine("bills.md", 1, "Bin day", "2026-12-17"),
		reminderLine("bills.md", 2, "Pay rent", "2026-12-18"),
	)
	got := setup.check(t)
	if len(got) != 1 || !strings.Contains(got[0].body, "Bin day") {
		t.Fatalf("want only the line due on the local day, got %+v", got)
	}
	// 08:00 in Los Angeles on 18 December is 16:00 UTC.
	*setup.clock = time.Date(2026, 12, 18, 15, 59, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("sent before 08:00 local: %+v", got)
	}
	*setup.clock = time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 2 || !strings.Contains(got[1].body, "Pay rent") {
		t.Fatalf("want the 18 December line at 08:00 local, got %+v", got)
	}
}

// TestNotebookReminderSkipsATickedLine reads the lines from a real notebook page, as the Worker does.
func TestNotebookReminderSkipsATickedLine(t *testing.T) {
	folder, err := projectsfolder.Open(t.TempDir(), projectsfolder.Limits{MaxProjects: 50, MaxFiles: 5000, MaxBytes: 200 << 20})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	name, err := folder.NewNotebook(ctx, "Home", "blank")
	if err != nil {
		t.Fatal(err)
	}
	page := "- [x] Pay rent @2026-12-18\n- [ ] Call the plumber @2026-12-18\n"
	if _, err := folder.SavePage(ctx, name, "pages/bills.md", page, "", projectsfolder.ActorYou, ""); err != nil {
		t.Fatal(err)
	}
	list, err := folder.PageReminders(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	var lines []map[string]any
	for _, line := range list.Reminders {
		lines = append(lines, reminderLine(line.Page, line.Line, line.Text, line.Date))
	}
	setup.setLines(lines...)
	got := setup.check(t)
	if len(got) != 1 || !strings.Contains(got[0].body, "Call the plumber") || strings.Contains(got[0].body, "Pay rent") {
		t.Fatalf("want only the open line, got %+v", got)
	}
}

func TestNotebookReminderLaterLineOnTheSameDayIsSentAndEarlierOnesAreNot(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	setup.setLines(reminderLine("bills.md", 3, "Pay rent", "2026-12-18"))
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("first check: %+v", got)
	}
	// A line above moves the dated line down; it is still the same line.
	setup.setLines(reminderLine("bills.md", 1, "Water plants", "2026-12-18"), reminderLine("bills.md", 4, "Pay rent", "2026-12-18"))
	*setup.clock = time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	got := setup.check(t)
	if len(got) != 2 || !strings.Contains(got[1].body, "Water plants") {
		t.Fatalf("want only the new line, got %+v", got)
	}
}

func TestNotebookReminderIsRetriedAfterARefusalAndNotSentTwice(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	setup.setLines(reminderLine("bills.md", 3, "Pay rent", "2026-12-18"))
	setup.service.mu.Lock()
	setup.service.status = http.StatusInternalServerError
	setup.service.mu.Unlock()
	if err := setup.handler.SendNotebookReminders(context.Background()); err == nil {
		t.Fatal("a refused reminder reported no error")
	}
	setup.service.mu.Lock()
	setup.service.status = 0
	setup.service.mu.Unlock()
	*setup.clock = setup.clock.Add(2 * time.Minute)
	got := setup.check(t)
	if len(got) != 2 || !strings.Contains(got[1].body, "Pay rent") {
		t.Fatalf("want the refused reminder retried once, got %+v", got)
	}
	*setup.clock = setup.clock.Add(2 * time.Minute)
	if got := setup.check(t); len(got) != 2 {
		t.Fatalf("a reminder was sent again after it went through: %+v", got)
	}
}

func TestNotebookReminderKeepsOnlyAKnownBrowserTimeZone(t *testing.T) {
	for zone, want := range map[string]string{"Europe/London": "Europe/London", "": "", "Local": "", "Mars/Base": "", "../etc/passwd": "", strings.Repeat("Europe/", 10) + "London": ""} {
		if got := reminderZoneName(zone); got != want {
			t.Errorf("reminderZoneName(%q) = %q, want %q", zone, got, want)
		}
	}
}

// TestNotebookReminderCheckOfASilentNotebookDoesNotRewriteTheAlertFile checks that retries are kept in memory.
// The sealed file has a fresh random nonce on every write, so unchanged bytes mean no write.
func TestNotebookReminderCheckOfASilentNotebookDoesNotRewriteTheAlertFile(t *testing.T) {
	saved := notebookWaitTimeout
	notebookWaitTimeout = 20 * time.Millisecond
	t.Cleanup(func() { notebookWaitTimeout = saved })
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	setup.mu.Lock()
	setup.silent = true
	setup.mu.Unlock()
	setup.setLines(reminderLine("bills.md", 3, "Pay rent", "2026-12-18"))
	before, err := os.ReadFile(setup.path)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if got := setup.check(t); len(got) != 0 {
			t.Fatalf("a silent notebook sent a reminder: %+v", got)
		}
		*setup.clock = setup.clock.Add(2 * time.Minute)
	}
	setup.mu.Lock()
	asked := setup.asked
	setup.mu.Unlock()
	if asked < 3 {
		t.Fatalf("the notebook was asked %d times, want one per check", asked)
	}
	after, err := os.ReadFile(setup.path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("checks of a silent notebook rewrote the alert file")
	}

	// Once the notebook answers, the reminder is sent and the file is written.
	setup.mu.Lock()
	setup.silent = false
	setup.mu.Unlock()
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("want the reminder once the notebook answers, got %+v", got)
	}
	if written, _ := os.ReadFile(setup.path); bytes.Equal(before, written) {
		t.Fatal("a sent reminder was not saved")
	}
}

func TestNotebookRemindersStopAtTwentyADay(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	var lines []map[string]any
	for i := 1; i <= 25; i++ {
		lines = append(lines, reminderLine("bills.md", i, fmt.Sprintf("Bill %d", i), "2026-12-18"))
	}
	setup.setLines(lines...)
	if got := setup.check(t); len(got) != maxRemindersPerDay {
		t.Fatalf("sent %d reminders, want %d", len(got), maxRemindersPerDay)
	}
	*setup.clock = setup.clock.Add(time.Hour)
	if got := setup.check(t); len(got) != maxRemindersPerDay {
		t.Fatalf("a later check went past the cap: sent %d", len(got))
	}
}

func TestNotebookReminderThatFailsThreeTimesIsSkipped(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC))
	setup.setLines(reminderLine("bills.md", 3, "Pay rent", "2026-12-18"))
	setup.service.mu.Lock()
	setup.service.status = http.StatusInternalServerError
	setup.service.mu.Unlock()
	for attempt := 1; attempt <= alertAttemptsPerEntry; attempt++ {
		_ = setup.handler.SendNotebookReminders(context.Background())
		if got := len(setup.service.messages()); got != attempt {
			t.Fatalf("attempt %d: the service got %d requests", attempt, got)
		}
		*setup.clock = setup.clock.Add(2 * time.Minute)
	}
	if status := setup.handler.alerts.status(); status.LastFailure == "" {
		t.Fatal("the failure was not reported on the saved panel")
	}
	setup.service.mu.Lock()
	setup.service.status = 0
	setup.service.mu.Unlock()
	*setup.clock = setup.clock.Add(time.Hour)
	if got := setup.check(t); len(got) != alertAttemptsPerEntry {
		t.Fatalf("a skipped reminder was tried again: %d requests", len(got))
	}
}

// TestNotebookReminderLinkSavedWithAnUnknownZoneUsesUTC saves through the HTTP route with a zone the server
// does not know. The link is saved, and the day and 08:00 are read in UTC.
func TestNotebookReminderLinkSavedWithAnUnknownZoneUsesUTC(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "Mars/Olympus_Mons", time.Date(2026, 12, 18, 7, 59, 0, 0, time.UTC))
	if zone := setup.handler.alerts.target.TimeZone; zone != "" {
		t.Fatalf("saved zone = %q, want empty for UTC", zone)
	}
	setup.setLines(reminderLine("bills.md", 3, "Pay rent", "2026-12-18"))
	if got := setup.check(t); len(got) != 0 {
		t.Fatalf("sent before 08:00 UTC: %+v", got)
	}
	*setup.clock = time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("want the reminder at 08:00 UTC, got %+v", got)
	}
}

// TestNotebookReminderLegacyAlertFileLoadsAndSends reads an alert file written before reminders, with no
// time zone and no sent markers, and sends the day's reminder in UTC.
func TestNotebookReminderLegacyAlertFileLoadsAndSends(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "Europe/Paris", time.Date(2026, 12, 18, 8, 30, 0, 0, time.UTC))
	legacy := `{"url":"` + privateLink + `","owner":"admin","origin":"https://factory.example","after":0,"saved_at":"2026-12-01T10:00:00Z"}`
	if err := writeSealedFile(setup.path, setup.handler.alerts.aead, alertAdditionalData, []byte(legacy)); err != nil {
		t.Fatal(err)
	}
	reloaded, err := newPhoneAlerts(setup.path, [32]byte{9})
	if err != nil {
		t.Fatalf("legacy file did not load: %v", err)
	}
	if reloaded.target == nil || reloaded.target.TimeZone != "" || reloaded.target.Reminded != nil {
		t.Fatalf("legacy target = %+v", reloaded.target)
	}
	reloaded.client = setup.handler.alerts.client
	setup.handler.alerts = reloaded
	setup.setLines(reminderLine("bills.md", 3, "Pay rent", "2026-12-18"))
	if got := setup.check(t); len(got) != 1 || !strings.Contains(got[0].body, "Pay rent") {
		t.Fatalf("want the reminder from the legacy link, got %+v", got)
	}
}

// TestNotebookReminderWithATimeIsSentAtThatTime checks that a line with a time is sent at that time, even before
// 8:00, and that a line without one still waits for 8:00.
func TestNotebookReminderWithATimeIsSentAtThatTime(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 6, 29, 0, 0, time.UTC))
	setup.setLines(
		reminderLineAt("bills.md", 1, "Early swim", "2026-12-18", "06:30"),
		reminderLine("bills.md", 2, "Pay rent", "2026-12-18"),
	)
	steps := []struct {
		hour, minute int
		want         []string
	}{
		{6, 29, nil},
		{6, 30, []string{"Early swim"}},
		{7, 59, []string{"Early swim"}},
		{8, 0, []string{"Early swim", "Pay rent"}},
	}
	for _, step := range steps {
		*setup.clock = time.Date(2026, 12, 18, step.hour, step.minute, 0, 0, time.UTC)
		got := setup.check(t)
		if len(got) != len(step.want) {
			t.Fatalf("at %02d:%02d sent %+v, want %v", step.hour, step.minute, got, step.want)
		}
		for i, text := range step.want {
			if !strings.Contains(got[i].body, "Due today: "+text) {
				t.Fatalf("at %02d:%02d message %d = %+v, want %q", step.hour, step.minute, i, got[i], text)
			}
		}
	}
}

// TestNotebookReminderTimeIsInTheSavedTimeZone reads 14:30 in New York, which is 19:30 UTC in December. The
// check at 19:20 is less than the 15-minute recheck before 19:30, so the next check is moved to the line's time.
func TestNotebookReminderTimeIsInTheSavedTimeZone(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "America/New_York", time.Date(2026, 12, 18, 19, 20, 0, 0, time.UTC))
	setup.setLines(reminderLineAt("house.md", 4, "Call the lender", "2026-12-18", "14:30"))
	if got := setup.check(t); len(got) != 0 {
		t.Fatalf("sent before 14:30 New York time: %+v", got)
	}
	*setup.clock = time.Date(2026, 12, 18, 19, 30, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 1 || !strings.Contains(got[0].body, "Call the lender") {
		t.Fatalf("want the line at 14:30 New York time, got %+v", got)
	}
}

// TestNotebookReminderTimeFollowsADaylightSavingChange uses 14 March 2027, when New York moves from UTC-5 to
// UTC-4 at 02:00. A 09:00 line that day is due at 13:00 UTC, not 14:00.
func TestNotebookReminderTimeFollowsADaylightSavingChange(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "America/New_York", time.Date(2027, 3, 14, 12, 59, 0, 0, time.UTC))
	setup.setLines(reminderLineAt("house.md", 4, "Open house", "2027-03-14", "09:00"))
	if got := setup.check(t); len(got) != 0 {
		t.Fatalf("sent before 09:00 New York time: %+v", got)
	}
	*setup.clock = time.Date(2027, 3, 14, 13, 0, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("want the line at 09:00 daylight time, got %+v", got)
	}
}

// TestNotebookReminderChangingTheTimeDoesNotSendTwice moves a line's time before and after it is sent. The
// fingerprint leaves the time out, so the line is still one line and is sent once.
func TestNotebookReminderChangingTheTimeDoesNotSendTwice(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	setup.setLines(reminderLineAt("house.md", 4, "Call the lender", "2026-12-18", "14:30"))
	if got := setup.check(t); len(got) != 0 {
		t.Fatalf("sent before 14:30: %+v", got)
	}
	// Moved earlier before it was sent: it goes at the new time.
	setup.setLines(reminderLineAt("house.md", 4, "Call the lender", "2026-12-18", "11:00"))
	*setup.clock = time.Date(2026, 12, 18, 11, 0, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("want the line at its new time, got %+v", got)
	}
	// Moved later after it was sent, then the time removed: it is not sent again.
	setup.setLines(reminderLineAt("house.md", 4, "Call the lender", "2026-12-18", "14:30"))
	*setup.clock = time.Date(2026, 12, 18, 14, 30, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("a line whose time changed was sent again: %+v", got)
	}
	setup.setLines(reminderLine("house.md", 4, "Call the lender", "2026-12-18"))
	*setup.clock = time.Date(2026, 12, 18, 15, 0, 0, 0, time.UTC)
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("a line whose time was removed was sent again: %+v", got)
	}
}

// TestNotebookReminderWhoseTimeHasPassedIsSentAtTheNextCheck saves a 14:30 line at 16:00 the same day. As with
// a line without a time saved after 8:00, it is sent at the next check, not skipped.
func TestNotebookReminderWhoseTimeHasPassedIsSentAtTheNextCheck(t *testing.T) {
	setup := newReminderSetup(t, privateLink, "UTC", time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC))
	setup.setLines(reminderLineAt("house.md", 4, "Call the lender", "2026-12-18", "14:30"))
	if got := setup.check(t); len(got) != 1 {
		t.Fatalf("want a line whose time has passed sent now, got %+v", got)
	}
}
