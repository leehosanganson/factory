package restapi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"time"
)

// A notebook reminder is a phone alert on the day of a dated notebook line, such as "- Pay rent @2026-12-18".
// It goes to the saved alert link when the operator saved it, at the line's time ("@2026-12-18 14:30") or
// else 08:00, in the zone of the browser that saved the link. Each line is sent once; the lines sent are kept
// in the sealed alert file. The notebooks are asked again every reminderRecheck through the day, and at the
// next line's time when that is sooner, so a line dated today that is added later is sent too.

const (
	defaultReminderTime = "08:00"
	// maxRemindersPerDay bounds the messages, and the sent markers kept in the alert file, for one day.
	maxRemindersPerDay = 20
	reminderRetry      = time.Minute
	reminderRecheck    = 15 * time.Minute
	publicReminderText = "A dated note in your notebook is due today"
)

// reminderPassBudget bounds the notebook calls of one reminder check. A variable so tests can shorten it.
var reminderPassBudget = 10 * time.Second

// reminderZoneName keeps an IANA zone name the server knows, or returns empty for UTC.
// Local is refused because it is the server's zone, not the browser's.
func reminderZoneName(name string) string {
	if name == "" || name == "Local" || len(name) > 64 {
		return ""
	}
	if _, err := time.LoadLocation(name); err != nil {
		return ""
	}
	return name
}

func reminderLocation(name string) *time.Location {
	if location, err := time.LoadLocation(reminderZoneName(name)); err == nil {
		return location
	}
	return time.UTC
}

// dueReminder is one line due today with the notebook it is in.
type dueReminder struct {
	notebook, title string
	line            notebookReminderLine
}

// key names the line without its line number or time, so a line that moves on its page, or whose time
// changes after it is sent, is the same line.
func (d dueReminder) key() string {
	sum := sha256.Sum256([]byte(d.notebook + "\x00" + d.line.Page + "\x00" + d.line.Text + "\x00" + d.line.Date))
	return hex.EncodeToString(sum[:8])
}

// reminderMessage words a reminder. Without named it says only that a dated note is due, and links to the front page.
func reminderMessage(due dueReminder, link string, named bool) alertMessage {
	if !named {
		return alertMessage{Title: publicReminderText, Body: "Open Factory to see it.", Link: link}
	}
	if link != "" {
		link += "#notebook/" + url.PathEscape(due.notebook) + "/" + url.PathEscape(due.line.Page)
	}
	return alertMessage{Title: "Due today: " + cleanAlertText(due.line.Text, maxAlertTitleRunes), Body: "From your notebook " + cleanAlertText(due.title, maxAlertNotebookRunes) + ".", Link: link}
}

// dueReminders asks each ready notebook, as the digest does, for its lines dated day. complete is false
// when the folder report is stale or a notebook did not answer, so a later check asks again.
func (h *Handler) dueReminders(ctx context.Context, day string) (due []dueReminder, complete bool) {
	ctx = h.notebookOperation(ctx)
	notebooks := h.readyNotebooks(ctx)
	if notebooks == nil {
		return nil, false
	}
	// Those of the database come first, so a Worker that does not answer cannot use up the time for them.
	if kept, err := h.databaseNotebooks(ctx); err == nil && len(kept) > 0 {
		notebooks = append(kept, slices.DeleteFunc(notebooks, func(folder FolderProject) bool { return namesFolder(kept, folder.Name) })...)
	}
	if len(notebooks) > digestMaxReminderNotebooks {
		notebooks = notebooks[:digestMaxReminderNotebooks]
	}
	ctx, cancel := context.WithTimeout(ctx, reminderPassBudget)
	defer cancel()
	complete = h.folders.fresh() // A stale report still leaves database notebooks to check.
	for _, notebook := range notebooks {
		data, err := h.backend.callNotebook(ctx, "reminders", notebook.Name, map[string]string{})
		if err != nil {
			if h.notes == nil || ctx.Err() != nil {
				return due, false
			}
			complete = false
			continue
		}
		var answer struct {
			Reminders []notebookReminderLine `json:"reminders"`
		}
		if json.Unmarshal(data, &answer) != nil {
			complete = false
			continue
		}
		title := notebook.Title
		if cleanAlertText(title, maxAlertNotebookRunes) == "" {
			title = notebook.Name
		}
		for _, line := range answer.Reminders {
			if line.Date == day {
				due = append(due, dueReminder{notebook: notebook.Name, title: title, line: line})
			}
		}
	}
	slices.SortFunc(due, func(a, b dueReminder) int {
		return cmp.Or(cmp.Compare(a.notebook, b.notebook), cmp.Compare(a.line.Page, b.line.Page), cmp.Compare(a.line.Line, b.line.Line))
	})
	return due, complete
}

// sendAt is the line's local send time as HH:MM.
func (d dueReminder) sendAt() string {
	return cmp.Or(reminderClock(d.line.Time), defaultReminderTime)
}

// reminderClock keeps a Worker's HH:MM time, or returns empty for a value that is not one.
func reminderClock(value string) string {
	if parsed, err := time.Parse("15:04", value); err != nil || parsed.Format("15:04") != value {
		return ""
	}
	return value
}

// SendNotebookReminders sends the operator's notebook lines due today to the saved alert link, once each.
// A line is due from its time, or 08:00 without one, local time. A line whose time has passed is sent at the
// next check, as a line added later in the day is.
func (h *Handler) SendNotebookReminders(ctx context.Context) error {
	alerts := h.alerts
	operator := h.config.DashboardOperatorID
	if alerts == nil || operator == "" {
		return nil
	}
	now := h.now()
	alerts.mu.Lock()
	if alerts.target == nil || alerts.target.Owner != operator || now.Before(alerts.reminderRetryAt) {
		alerts.mu.Unlock()
		return nil
	}
	target := *alerts.target
	alerts.mu.Unlock()
	local := now.In(reminderLocation(target.TimeZone))
	day, clock := local.Format(digestDateLayout), local.Format("15:04")
	next := now.Add(reminderRecheck)
	sent := map[string]bool{}
	if target.ReminderDay == day {
		for _, key := range target.Reminded {
			sent[key] = true
		}
	} else {
		target.Reminded = nil
	}
	due, complete := h.dueReminders(ctx, day)
	link, named := phoneLink(target.Origin), !publicAlertRelay(target.URL)
	for _, reminder := range due {
		if len(target.Reminded) >= maxRemindersPerDay {
			break
		}
		key := reminder.key()
		if sent[key] {
			continue
		}
		if at := reminder.sendAt(); clock < at {
			if when, err := time.ParseInLocation(digestDateLayout+" 15:04", day+" "+at, local.Location()); err == nil && when.After(now) && when.Before(next) {
				next = when
			}
			continue
		}
		sendErr := alerts.send(ctx, target.URL, reminderMessage(reminder, link, named))
		alerts.mu.Lock()
		if alerts.target == nil || alerts.target.URL != target.URL || alerts.target.SavedAt != target.SavedAt {
			alerts.mu.Unlock()
			return nil
		}
		if sendErr != nil {
			alerts.reminderAttempts++
			alerts.lastFailure, alerts.lastFailureAt = sendErr.Error(), h.now().UTC()
			if alerts.reminderAttempts < alertAttemptsPerEntry {
				alerts.reminderRetryAt = h.now().Add(reminderRetry)
				alerts.mu.Unlock()
				return sendErr
			}
		} else {
			alerts.lastFailure = ""
		}
		// A reminder that keeps failing is marked as sent, so it cannot block the others.
		alerts.reminderAttempts = 0
		sent[key] = true
		target.Reminded = append(slices.Clone(target.Reminded), key)
		saveErr := alerts.recordRemindersLocked(day, target.Reminded)
		alerts.mu.Unlock()
		if saveErr != nil {
			return saveErr
		}
	}
	// When to check again is kept in memory only: the file is written only when a line is sent, so a
	// notebook that does not answer costs no writes. Markers saved for an earlier day are ignored.
	alerts.mu.Lock()
	defer alerts.mu.Unlock()
	alerts.reminderRetryAt = next
	if retry := h.now().Add(reminderRetry); !complete && retry.Before(next) {
		alerts.reminderRetryAt = retry
	}
	return nil
}

// recordRemindersLocked saves the day's sent lines with the link, so a restart does not send them again.
func (a *phoneAlerts) recordRemindersLocked(day string, reminded []string) error {
	next := *a.target
	next.ReminderDay, next.Reminded = day, reminded
	return a.saveLocked(&next)
}
