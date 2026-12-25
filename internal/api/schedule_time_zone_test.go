package restapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"
)

func TestScheduleTimeZone(t *testing.T) {
	f := newScheduleAssigneeFixture(t)
	zoneOf := func(body string) string {
		t.Helper()
		var answer struct {
			TimeZone string `json:"time_zone"`
			Schedule struct {
				ID       string `json:"id"`
				TimeZone string `json:"time_zone"`
			} `json:"schedule"`
		}
		if err := json.Unmarshal([]byte(body), &answer); err != nil {
			t.Fatal(err)
		}
		return answer.TimeZone + answer.Schedule.TimeZone
	}
	if w := f.create("old", toBob); w.Code != http.StatusCreated || zoneOf(w.Body.String()) != "UTC" {
		t.Fatalf("without a zone: %d %s", w.Code, w.Body)
	}
	for _, zone := range []string{"Mars/One", "Local", "+01:00"} {
		if w := f.create("bad", toBob+`,"time_zone":"`+zone+`"`); w.Code != http.StatusBadRequest || errorCodeOf(t, w) != "invalid_time_zone" {
			t.Errorf("zone %q: %d %s", zone, w.Code, w.Body)
		}
	}
	created := f.create("london", toBob+`,"time_zone":"Europe/London"`)
	if created.Code != http.StatusCreated || zoneOf(created.Body.String()) != "Europe/London" {
		t.Fatalf("London: %d %s", created.Code, created.Body)
	}
	path := "/v1/schedules/" + f.schedule(created, http.StatusCreated).Schedule.ID
	for i, step := range []struct {
		body, want string
		status     int
	}{
		{`{"action":"pause","time_zone":"Asia/Tokyo"}`, "", http.StatusBadRequest},
		{`{"action":"edit",` + scheduleFields + `,"time_zone":"Mars/One"}`, "", http.StatusBadRequest},
		{`{"action":"edit",` + scheduleFields + `}`, "Europe/London", http.StatusOK},
		{`{"action":"edit",` + scheduleFields + `,"time_zone":"Asia/Tokyo"}`, "Asia/Tokyo", http.StatusOK},
	} {
		w := f.send(http.MethodPatch, path, step.body, "", `"`+string(rune('1'+max(0, i-2)))+`"`)
		if w.Code != step.status || step.status == http.StatusOK && zoneOf(w.Body.String()) != step.want {
			t.Fatalf("%s: %d %s", step.body, w.Code, w.Body)
		}
	}
	if w := f.send(http.MethodGet, path, "", "", ""); zoneOf(w.Body.String()) != "Asia/Tokyo" {
		t.Fatalf("read: %s", w.Body)
	}
}

// The calendar shows a run at nine in London, whoever looks, before and after the clocks change.
func TestCalendarRunsKeepLocalTime(t *testing.T) {
	w := newLeakWorld(t)
	w.handler.now = func() time.Time { return time.Date(2027, 3, 25, 12, 0, 0, 0, time.UTC) }
	w.created(leakCaller{"dana", false}, "/v1/schedules", `{"repository":"widget","task":"Water the plants","cron":"0 9 * * *","time_zone":"Europe/London","assignee":{"kind":"person","owner":"dana"}}`)
	runs := w.calendar(aliceHere, "/v1/calendar?from=2027-03-27&to=2027-03-30&time_zone=Asia/Tokyo").Runs
	if want := []string{"2027-03-27T09:00:00Z", "2027-03-28T08:00:00Z", "2027-03-29T08:00:00Z"}; len(runs) != 1 || !slices.Equal(runs[0].At, want) {
		t.Fatalf("runs = %+v, want %q", runs, want)
	}
}
