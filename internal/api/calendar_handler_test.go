package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// leakCalendar asks for the days around today, in which everything of a leakWorld takes place.
func leakCalendar() string {
	return "/v1/calendar?from=" + leakDay(-5) + "&to=" + leakDay(45) + "&time_zone=UTC"
}

type calendarView struct {
	Events []struct {
		Event      eventResponse `json:"event"`
		Occurrence string        `json:"occurrence"`
		StartAt    string        `json:"start_at"`
		EndAt      string        `json:"end_at"`
		Start      string        `json:"start"`
		End        string        `json:"end"`
	} `json:"events"`
	Tickets []json.RawMessage `json:"tickets"`
	Runs    []struct {
		ScheduleID string   `json:"schedule_id"`
		Title      string   `json:"title"`
		Repository string   `json:"repository"`
		At         []string `json:"at"`
		More       bool     `json:"more"`
	} `json:"runs"`
	Truncated bool `json:"truncated"`
}

func (w *leakWorld) calendar(caller leakCaller, path string) (view calendarView) {
	w.t.Helper()
	w.check(json.Unmarshal(w.must(caller, "GET", path, "").Body.Bytes(), &view))
	return view
}

func (w *leakWorld) saveEvent(caller leakCaller, method, path, body string) (event eventResponse) {
	w.t.Helper()
	w.check(json.Unmarshal(w.must(caller, method, path, body).Body.Bytes(), &event))
	return event
}

func TestEventsAreMadeChangedAndDeleted(t *testing.T) {
	w := newLeakWorld(t)
	const lunch = `{"title":" Team lunch ","all_day":false,"start":"2026-12-25T12:00","end":"2026-12-25T13:00","time_zone":"Europe/London","repeat":"week","repeat_until":"2027-03-26","repository":"widget","place":"Canteen","notes":"Bring\ncake"}`
	response := w.askWith(aliceHere, "POST", "/v1/events", lunch, "lunch", 1)
	var made eventResponse
	if err := json.Unmarshal(response.Body.Bytes(), &made); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", response.Code, response.Body)
	}
	want := eventResponse{ID: made.ID, Revision: 1, Title: "Team lunch", Start: "2026-12-25T12:00", End: "2026-12-25T13:00", TimeZone: "Europe/London", Repeat: "week",
		RepeatUntil: "2027-03-26", Repository: "widget", Place: "Canteen", Notes: "Bring\ncake", CreatedBy: personRef{"alice", "Alice"}, CanEdit: true}
	if made.ID == "" || made != want {
		t.Fatalf("event = %+v, want %+v", made, want)
	}
	if replay := w.askWith(aliceHere, "POST", "/v1/events", lunch, "lunch", 1); replay.Code != http.StatusOK || replay.Body.String() != response.Body.String() {
		t.Errorf("the same request again = %d %s", replay.Code, replay.Body)
	}
	assertError(t, w.askWith(aliceHere, "POST", "/v1/events", strings.Replace(lunch, "cake", "tea", 1), "lunch", 1), http.StatusConflict, "idempotency_conflict")

	path := "/v1/events/" + made.ID
	change := func(title string, revision int) string {
		return strings.TrimSuffix(strings.Replace(lunch, " Team lunch ", title, 1), "}") + fmt.Sprintf(`,"revision":%d}`, revision)
	}
	want.CanEdit = false
	if got := w.saveEvent(danaHere, "GET", path, ""); got != want {
		t.Errorf("a teammate reads %+v, want %+v", got, want)
	}
	for _, call := range []struct{ method, path, body string }{{"PUT", path, change("Mine", 1)}, {"DELETE", path, ""}, {"PUT", path + "/occurrences/2027-01-01", change("Mine", 1)}, {"DELETE", path + "/occurrences/2027-01-01?revision=1", ""}} {
		assertError(t, w.ask(danaHere, call.method, call.path, call.body), http.StatusForbidden, "event_forbidden")
	}
	assertError(t, w.ask(aliceHere, "PUT", path, change("Old", 7)), http.StatusConflict, "conflict")
	assertError(t, w.ask(aliceHere, "PUT", path, lunch), http.StatusBadRequest, "invalid_request")
	if got := w.saveEvent(adminHere, "PUT", path, change("Lunch", 1)); got.Title != "Lunch" || got.Revision != 2 || got.CreatedBy.ID != "alice" || !got.CanEdit {
		t.Errorf("the admin's change = %+v", got)
	}

	// One day moves, and another is left out.
	oneDay := `{"title":"Late lunch","all_day":false,"start":"2027-01-01T15:00","end":"2027-01-01T16:00","time_zone":"Europe/London","repository":"","revision":2}`
	single := w.saveEvent(aliceHere, "PUT", path+"/occurrences/2027-01-01", oneDay)
	if single.ID == made.ID || single.Revision != 1 || single.Title != "Late lunch" || single.Repeat != "" || single.Repository != "" {
		t.Errorf("the day of its own = %+v", single)
	}
	for _, day := range []string{"2027-01-01", "2027-01-02", "soon"} {
		assertError(t, w.ask(aliceHere, "DELETE", path+"/occurrences/"+day+"?revision=3", ""), http.StatusNotFound, "not_found")
	}
	assertError(t, w.ask(aliceHere, "DELETE", path+"/occurrences/2027-01-08?revision=2", ""), http.StatusConflict, "conflict")
	assertError(t, w.ask(aliceHere, "DELETE", path+"/occurrences/2027-01-08", ""), http.StatusBadRequest, "invalid_request")
	if response := w.must(aliceHere, "DELETE", path+"/occurrences/2027-01-08?revision=3", ""); response.Code != http.StatusNoContent || response.Body.Len() != 0 {
		t.Errorf("leaving out a day = %d %s", response.Code, response.Body)
	}
	var days []string
	for _, one := range w.calendar(danaHere, "/v1/calendar?from=2026-12-20&to=2027-01-20&time_zone=Europe/London").Events {
		days = append(days, one.Event.Title+" "+one.Occurrence+" "+one.StartAt+" "+one.EndAt+one.Start+one.End)
	}
	if want := []string{"Lunch 2026-12-25 2026-12-25T12:00:00Z 2026-12-25T13:00:00Z", "Late lunch 2027-01-01 2027-01-01T15:00:00Z 2027-01-01T16:00:00Z", "Lunch 2027-01-15 2027-01-15T12:00:00Z 2027-01-15T13:00:00Z"}; !slices.Equal(days, want) {
		t.Errorf("calendar = %q\n  want %q", days, want)
	}

	assertError(t, w.ask(aliceHere, "DELETE", path+"?revision=3", ""), http.StatusConflict, "conflict")
	if response := w.must(aliceHere, "DELETE", path, ""); response.Code != http.StatusNoContent {
		t.Errorf("delete = %d", response.Code)
	}
	assertError(t, w.ask(aliceHere, "GET", path, ""), http.StatusNotFound, "not_found")
}

func TestEventRequestsAreChecked(t *testing.T) {
	w := newLeakWorld(t)
	const lunch = `{"title":"Lunch","all_day":true,"start":"2026-12-25","end":"2026-12-25"}`
	for name, body := range map[string]string{
		"an unknown field": strings.Replace(lunch, "}", `,"color":"red"}`, 1), "a revision for a new event": strings.Replace(lunch, "}", `,"revision":1}`, 1),
		"no title": strings.Replace(lunch, "Lunch", "", 1), "a clock time on a whole day": strings.Replace(lunch, `"end":"2026-12-25"`, `"end":"2026-12-25T12:00"`, 1),
		"an unknown project": strings.Replace(lunch, "}", `,"repository":"`+unknownProject+`"}`, 1),
	} {
		if response := w.ask(aliceHere, "POST", "/v1/events", body); response.Code != http.StatusBadRequest {
			t.Errorf("%s = %d %s", name, response.Code, response.Body)
		}
	}
	for name, query := range map[string]string{
		"nothing": "", "no time zone": "?from=2026-12-01&to=2027-01-01", "no such zone": "?from=2026-12-01&to=2027-01-01&time_zone=Mars/One", "the server's zone": "?from=2026-12-01&to=2027-01-01&time_zone=Local",
		"63 days": "?from=2026-12-01&to=2027-02-02&time_zone=UTC", "no day": "?from=2026-12-01&to=2026-12-01&time_zone=UTC", "twice": "?from=2026-12-01&from=2026-12-01&to=2027-01-01&time_zone=UTC",
		"more": "?from=2026-12-01&to=2027-01-01&time_zone=UTC&all=1",
	} {
		if response := w.ask(aliceHere, "GET", "/v1/calendar"+query, ""); response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), `"invalid_request"`) {
			t.Errorf("%s = %d %s", name, response.Code, response.Body)
		}
	}
	w.must(aliceHere, "GET", "/v1/calendar?from=2026-12-01&to=2027-02-01&time_zone=UTC", "")
	if body := strings.TrimSpace(w.must(aliceHere, "GET", "/v1/calendar?from=2026-12-01&to=2026-12-02&time_zone=UTC", "").Body.String()); body != `{"events":[],"tickets":[],"runs":[],"truncated":false}` {
		t.Errorf("an empty calendar = %s", body)
	}
	memory, _ := goalTestHandler(t) // It keeps no schedules.
	if response := principalRequest(memory, "GET", "/v1/calendar?from=2026-12-01&to=2026-12-02&time_zone=UTC", "", namedPrincipalToken("alice")); response.Code != http.StatusOK {
		t.Errorf("a server in memory = %d %s", response.Code, response.Body)
	}
}

func TestCalendarHasTicketsAndComingRuns(t *testing.T) {
	w := newLeakWorld(t)
	w.handler.now = func() time.Time { return time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC) }
	ticket := func(person, dates string) string {
		t.Helper()
		id, _ := w.run(person, "widget", "Paint")
		w.must(leakCaller{person, true}, "PUT", "/v1/threads/"+id+"/due-date", dates)
		return id
	}
	mine := ticket("alice", `{"start_date":"2026-12-10","due_date":"2027-01-20"}`)
	theirs := ticket("dana", `{"due_date":"2026-12-31"}`)
	ticket("dana", `{"due_date":"2027-01-01"}`)
	ticket("dana", `{"start_date":"2026-11-01","due_date":"2026-12-23"}`)
	w.run("alice", "widget", "No dates")

	schedule := func(cron, task string) string {
		t.Helper()
		body, err := json.Marshal(map[string]any{"repository": "widget", "task": task, "cron": cron, "assignee": map[string]string{"kind": "person", "owner": "dana"}})
		w.check(err)
		return w.created(leakCaller{"dana", false}, "/v1/schedules", string(body))
	}
	daily := schedule("0 9 * * *", "Water the plants\nThe key is under the mat.")
	often := schedule("*/5 * * * *", "Look at the oven")
	schedule("0 9 1 6 *", "Not in the range")
	paused := schedule("0 9 * * *", "Paused")
	w.must(leakCaller{"dana", false}, "PATCH", "/v1/schedules/"+paused, `{"action":"pause"}`)

	const path = "/v1/calendar?from=2026-12-24&to=2027-01-01&time_zone=UTC"
	rows := map[string]string{}
	for _, list := range []string{"/v1/threads?limit=50", "/v1/threads?scope=project&limit=50"} {
		var page struct {
			Threads []json.RawMessage `json:"threads"`
		}
		w.check(json.Unmarshal(w.must(aliceHere, "GET", list, "").Body.Bytes(), &page))
		for _, row := range page.Threads {
			var thread struct {
				ID string `json:"id"`
			}
			w.check(json.Unmarshal(row, &thread))
			if rows[thread.ID] == "" {
				rows[thread.ID] = string(row)
			}
		}
	}
	calendar := w.calendar(aliceHere, path)
	got := []string{}
	for _, row := range calendar.Tickets {
		got = append(got, string(row))
	}
	if want := []string{rows[theirs], rows[mine]}; !slices.Equal(got, want) {
		t.Errorf("tickets = %q\n  want the rows of the board %q", got, want)
	}
	// An API token of a teammate reads their own tickets only, as everywhere.
	for caller, want := range map[leakCaller]int{adminHere: 2, danaHere: 2, {"dana", false}: 1, {"admin", false}: 2} {
		if got := len(w.calendar(caller, path).Tickets); got != want {
			t.Errorf("%s reads %d tickets, want %d", caller, got, want)
		}
	}

	// It is nine o'clock on the 25th, so the run of now has started.
	runs := calendar.Runs
	if len(runs) != 2 || runs[0].ScheduleID != often || runs[1].ScheduleID != daily {
		t.Fatalf("runs = %+v, want the two active schedules, soonest first", runs)
	}
	if want := []string{"2026-12-26T09:00:00Z", "2026-12-27T09:00:00Z", "2026-12-28T09:00:00Z", "2026-12-29T09:00:00Z", "2026-12-30T09:00:00Z", "2026-12-31T09:00:00Z"}; !slices.Equal(runs[1].At, want) || runs[1].More || runs[1].Title != "Water the plants" {
		t.Errorf("daily runs = %+v, want %q", runs[1], want)
	}
	if len(runs[0].At) != maxCalendarRuns || runs[0].At[0] != "2026-12-25T09:05:00Z" || !runs[0].More {
		t.Errorf("many runs = %d from %s, more %v", len(runs[0].At), runs[0].At[0], runs[0].More)
	}
	if body := w.must(aliceHere, "GET", path, "").Body.String(); strings.Contains(body, "under the mat") || !strings.Contains(body, `"assignee":{"kind":"person","owner":"dana"}`) {
		t.Errorf("a schedule shows its whole task, or not for whom it is: %s", body)
	}
	if runs := w.calendar(aliceHere, "/v1/calendar?from=2026-12-01&to=2026-12-25&time_zone=UTC").Runs; len(runs) != 0 {
		t.Errorf("runs of days that are over = %+v", runs)
	}
}

func TestDatedThreadsAreReadPageByPage(t *testing.T) {
	w := newLeakWorld(t)
	count := restjobs.MaxThreadListLimit + 5
	for range count {
		created, _, err := w.store.CreateTicketAs(w.key(), "alice", restjobs.Ticket{Repository: "widget", Task: "Paint"})
		w.check(err)
		w.must(aliceHere, "PUT", "/v1/threads/"+created.Thread.ID+"/due-date", `{"due_date":"2026-12-25"}`)
	}
	person := w.handler.viewer(httptest.NewRequest("GET", "/", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	for limit, more := range map[int]bool{count - 1: true, count: false, count + 200: false} {
		threads, got, err := person.DatedThreads(t.Context(), restjobs.ThreadDates{From: "2026-12-25", To: "2026-12-26"}, limit)
		ids := map[string]bool{}
		for _, thread := range threads {
			ids[thread.ID] = true
		}
		if err != nil || got != more || len(ids) != min(limit, count) || len(ids) != len(threads) {
			t.Errorf("limit %d = %d tickets, more %v, %v", limit, len(threads), got, err)
		}
	}
}

// An outsider's calendar is what it was before the limited project held anything.
func TestCalendarOfLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	date := func(thread string) {
		t.Helper()
		w.must(adminHere, "PUT", "/v1/threads/"+thread+"/due-date", `{"start_date":null,"due_date":"`+leakDay(2)+`"}`)
	}
	for _, person := range []string{"dana", "bob"} {
		date(w.open[person].thread)
	}
	w.created(leakCaller{"bob", false}, "/v1/schedules", `{"repository":"widget","task":"Open run","cron":"`+leakCron(3)+`","assignee":{"kind":"person","owner":"dana"}}`)
	paths := func(leakCaller) []string { return []string{leakCalendar()} }
	before := w.read(outsiders, paths)
	for name, answer := range before {
		if !strings.Contains(answer, "Open event") || !strings.Contains(answer, "Open work") || !strings.Contains(answer, "Open run") {
			t.Fatalf("%s shows no open work, so this test shows nothing: %s", name, answer)
		}
	}
	w.addLimitedNotebook()
	w.addLimitedWork()
	for _, target := range slices.Concat(w.targets, w.notes) {
		if target.thread != unknownID {
			date(target.thread)
		}
	}
	inNotebook := w.event(leakCaller{"bob", true}, limitedNotebook, leakMarker)
	w.limit("alice")
	w.same(w.read(outsiders, paths), before)
	// alice's API token reads only the ticket she holds.
	for caller, tickets := range map[leakCaller]int{aliceHere: 4, {"alice", false}: 1, adminHere: 4, {"admin", false}: 4} {
		calendar := w.calendar(caller, leakCalendar())
		events, runs := map[string]bool{}, 0
		for _, one := range calendar.Events {
			events[one.Event.ID] = true
		}
		for _, run := range calendar.Runs {
			if run.Repository == limitedProject && run.Title == leakMarker {
				runs++
			}
		}
		shown := 0
		for _, row := range calendar.Tickets {
			if strings.Contains(string(row), leakMarker) {
				shown++
			}
			var project struct{ Project string }
			w.check(json.Unmarshal(row, &project))
			if project.Project == "" {
				t.Errorf("%s: a ticket has no project, so a filter by project would hide it: %s", caller, row)
			}
		}
		if !events[w.holdings[0].event] || !events[w.holdings[1].event] || !events[inNotebook] || runs != 2 || shown < tickets {
			t.Errorf("%s: the calendar has %d events, %d runs and %d tickets, not all of the limited projects", caller, len(events), runs, shown)
		}
	}
	w.background()
	w.same(w.read(outsiders, paths), before)

	// An event that moves into the project leaves the calendar of an outsider, and comes back when it moves out.
	moving := w.saveEvent(aliceHere, "POST", "/v1/events", leakEvent("", "Picnic", 0))
	seen := w.read(outsiders, paths)
	if reflect.DeepEqual(seen, before) {
		t.Fatal("an event for everyone is in no calendar")
	}
	path := "/v1/events/" + moving.ID
	w.must(aliceHere, "PUT", path, leakEvent(limitedProject, leakMarker, 1))
	w.same(w.read(outsiders, paths), before)
	for _, caller := range outsiders {
		assertError(t, w.ask(caller, "GET", path, ""), http.StatusNotFound, "not_found")
	}
	w.must(aliceHere, "PUT", path, leakEvent("", "Picnic", 2))
	for name, answer := range w.read(outsiders, paths) {
		if strings.Replace(answer, `"revision":3`, `"revision":1`, -1) != seen[name] {
			t.Errorf("%s =\n  %s\n  want %s", name, answer, seen[name])
		}
	}
	// The key of an earlier request does not open its event again.
	lunch := leakEvent("", "Lunch", 0)
	first := w.askWith(danaHere, "POST", "/v1/events", lunch, "lunch", 1)
	var mine eventResponse
	if err := json.Unmarshal(first.Body.Bytes(), &mine); err != nil {
		t.Fatal(err)
	}
	w.must(adminHere, "PUT", "/v1/events/"+mine.ID, leakEvent(limitedProject, leakMarker, 1))
	assertError(t, w.askWith(danaHere, "POST", "/v1/events", lunch, "lunch", 1), http.StatusNotFound, "not_found")
	// A project that opens again shows what its maker left there.
	w.must(aliceHere, "PUT", path, leakEvent(limitedProject, "Picnic", 3))
	w.limit("alice", "bob")
	w.must(leakCaller{"bob", true}, "GET", path, "")
	assertError(t, w.ask(danaHere, "GET", path, ""), http.StatusNotFound, "not_found")
}

// Who may see an event before or after a change, or the schedule that changed, hears that the calendar changed.
func TestCalendarEventsReachWhoSeesThem(t *testing.T) {
	w := newLeakWorld(t)
	w.limit("alice")
	server := w.streamServer()
	open := func(caller leakCaller) *boardStream {
		if caller.dashboard {
			return openReadyBoardStream(t, server, "X-Test-User", caller.id)
		}
		return openReadyBoardStream(t, server, "Authorization", "Bearer "+namedPrincipalToken(caller.id))
	}
	aliceToken := leakCaller{"alice", false}
	all := map[leakCaller]*boardStream{}
	for _, caller := range []leakCaller{aliceHere, aliceToken, danaHere, {"dana", false}, adminHere} {
		all[caller] = open(caller)
	}
	change := func(what string, caller leakCaller, method, path, body string, danaHears bool) string {
		t.Helper()
		response := w.must(caller, method, path, body)
		for who, stream := range all {
			if who.id != "dana" || danaHears {
				if got := stream.next(); got != "event: calendar\ndata: {}" {
					t.Fatalf("after %s, %s hears %q", what, who, got)
				}
			}
		}
		time.Sleep(200 * time.Millisecond) // Four times the gap, so a wrong event had its time.
		for who, stream := range all {
			select {
			case block := <-stream.blocks:
				t.Fatalf("after %s, %s hears %q", what, who, block)
			default:
			}
		}
		var made struct {
			ID       string `json:"id"`
			Schedule struct {
				ID string `json:"id"`
			} `json:"schedule"`
		}
		_ = json.Unmarshal(response.Body.Bytes(), &made)
		return made.ID + made.Schedule.ID
	}
	id := change("an event for everyone", aliceHere, "POST", "/v1/events", leakEvent("", "Picnic", 0), true)
	path := "/v1/events/" + id
	change("a move into the limited project", aliceHere, "PUT", path, leakEvent(limitedProject, leakMarker, 1), true)
	change("a change there", aliceHere, "PUT", path, leakEvent(limitedProject, leakMarker, 2), false)
	change("a day left out there", aliceHere, "DELETE", path+"/occurrences/"+leakDay(7)+"?revision=3", "", false)
	single := change("a day there made its own", aliceHere, "PUT", path+"/occurrences/"+leakDay(0), strings.Replace(leakOneDay(limitedProject), `"revision":1`, `"revision":4`, 1), false)
	change("that day deleted", aliceHere, "DELETE", "/v1/events/"+single, "", false)
	change("a move out of it", aliceHere, "PUT", path, leakEvent("widget", "Picnic", 5), true)
	change("a delete", aliceHere, "DELETE", path, "", true)

	schedule := func(project string) string {
		return `{"repository":"` + project + `","task":"Paint","cron":"0 0 1 1 *","assignee":{"kind":"person","owner":"alice"}}`
	}
	hidden := change("a schedule of the limited project", aliceToken, "POST", "/v1/schedules", schedule(limitedProject), false)
	change("its pause", aliceToken, "PATCH", "/v1/schedules/"+hidden, `{"action":"pause"}`, false)
	change("a schedule of the open project", aliceToken, "POST", "/v1/schedules", schedule("widget"), true)

	// A refused change is told to nobody.
	assertError(t, w.ask(danaHere, "POST", "/v1/events", leakEvent(limitedProject, "Mine", 0)), http.StatusBadRequest, "invalid_request")
	for _, stream := range all {
		stream.silent(100 * time.Millisecond)
	}
}
