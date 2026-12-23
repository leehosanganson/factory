package restapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func (w *leakWorld) inbox(caller leakCaller, query string) notificationPageResponse {
	w.t.Helper()
	var page notificationPageResponse
	w.check(json.Unmarshal(w.must(caller, "GET", "/v1/notifications"+query, "").Body.Bytes(), &page))
	return page
}

// An outsider's inbox is what it was before the limited project held anything: rows, IDs, titles, and where a page ends.
func TestInboxOfLimitedProjects(t *testing.T) {
	w := newLeakWorld(t)
	w.addOpenWork()
	paths := func(caller leakCaller) []string {
		paths := []string{"/v1/notifications", "/v1/notifications?limit=1", "/v1/notifications?limit=2"}
		page := w.inbox(leakCaller{caller.id, false}, "?limit=100")
		if len(page.Notifications) < 3 {
			t.Fatalf("%s has %d notices, want a few", caller, len(page.Notifications))
		}
		oldest := page.Notifications[len(page.Notifications)-1]
		return append(paths, "/v1/notifications?before="+jsonNumber(oldest.ID+1))
	}
	before := w.read(outsiders, paths)
	w.addMixedTicket()
	w.addLimitedWork()
	full := w.inbox(leakCaller{"bob", true}, "?limit=100")
	for _, caller := range outsiders {
		if w.must(caller, "GET", "/v1/notifications", "").Body.String() == before[caller.String()+" /v1/notifications"] {
			t.Fatalf("%s: the inbox did not change with the limited project, so this test shows nothing", caller)
		}
	}
	admin := w.must(leakCaller{"admin", false}, "GET", "/v1/notifications", "").Body.String()

	w.limit("alice")
	w.background()
	w.same(w.read(outsiders, paths), before)
	if got := w.must(leakCaller{"admin", false}, "GET", "/v1/notifications", "").Body.String(); got != admin {
		t.Errorf("the admin's inbox changed:\n%s\n%s", got, admin)
	}
	if body := w.must(leakCaller{"alice", true}, "GET", "/v1/notifications", "").Body.String(); !strings.Contains(body, leakMarker) {
		t.Errorf("a member's inbox shows no limited work: %s", body)
	}

	w.limit("alice", "bob")
	if again := w.inbox(leakCaller{"bob", true}, "?limit=100"); !slices.Equal(again.Notifications, full.Notifications) {
		t.Errorf("with access again the inbox has %d notices, want %d", len(again.Notifications), len(full.Notifications))
	}
}

func jsonNumber(n int64) string {
	encoded, _ := json.Marshal(n)
	return string(encoded)
}

// pushWorld has one browser per person, which has seen everything so far.
func (w *leakWorld) pushWorld() *fakePushService {
	w.t.Helper()
	push, err := newBrowserPush(filepath.Join(w.t.TempDir(), "push"), [32]byte{5})
	w.check(err)
	service := &fakePushService{status: map[string]int{}}
	push.send = service.send
	w.handler.push = push
	for _, person := range []string{"admin", "alice", "bob", "dana"} {
		w.must(leakCaller{person, true}, "POST", "/v1/browser-push", `{"action":"subscribe","origin":"https://factory.example","subscription":`+browserSubscription(w.t, person)+`}`)
	}
	return service
}

// pushed is what each person's browser got since the last call.
func (s *fakePushService) pushed() map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	got := map[string][]string{}
	for _, sent := range s.sent {
		person := sent.endpoint[strings.LastIndex(sent.endpoint, "/")+1:]
		got[person] = append(got[person], sent.payload.Title+" "+sent.payload.Body+" "+sent.payload.URL+" "+sent.payload.Tag)
	}
	s.sent = nil
	return got
}

// addNotices tells bob, alice and the admin about limited work, and bob about open work before and after it.
func (w *leakWorld) addNotices() {
	w.t.Helper()
	alice, admin := leakCaller{"alice", true}, leakCaller{"admin", false}
	w.run("bob", "widget", "Open before")
	w.finish(restjobs.StatusSucceeded, "open")
	thread, _ := w.run("alice", limitedProject, leakMarker+" pushed")
	w.must(alice, "PUT", "/v1/threads/"+thread+"/owner", `{"owner":"bob"}`)
	w.finish(restjobs.StatusSucceeded, leakMarker)
	w.must(leakCaller{"dana", true}, "POST", "/v1/threads/"+thread+"/comments", `{"body":"`+leakMarker+` @Admin"}`)
	w.must(admin, "POST", "/v1/threads/"+thread+"/comments", `{"body":"`+leakMarker+` @Dana"}`)
	w.run("bob", "widget", "Open after")
	w.finish(restjobs.StatusSucceeded, "open")
}

// What a browser gets follows the access at the moment of sending, not of queueing.
func TestPushOfLimitedProjects(t *testing.T) {
	about := func(messages []string, marker string) (count int) {
		for _, message := range messages {
			if strings.Contains(message, marker) {
				count++
			}
		}
		return count
	}
	t.Run("nothing limited", func(t *testing.T) {
		w := newLeakWorld(t)
		service := w.pushWorld()
		w.addNotices()
		w.check(w.handler.SendBrowserPush(t.Context()))
		got := service.pushed()
		if len(got["bob"]) != 5 || about(got["bob"], leakMarker) != 2 || len(got["dana"]) != 1 || len(got["alice"]) != 2 || len(got["admin"]) != 1 {
			t.Errorf("sent %q", got)
		}
	})
	t.Run("access lost before sending", func(t *testing.T) {
		w := newLeakWorld(t)
		service := w.pushWorld()
		w.addNotices()
		w.limit("alice")

		w.store.fail.Store(true)
		if err := w.handler.SendBrowserPush(t.Context()); err == nil {
			t.Error("a round without the project access reports no error")
		}
		if got := service.pushed(); len(got["alice"])+len(got["bob"])+len(got["dana"]) != 0 || len(got["admin"]) != 1 {
			t.Errorf("sent %q without the project access, want only the admin's", got)
		}
		w.store.fail.Store(false)
		w.store.reads.Store(0)
		w.check(w.handler.SendBrowserPush(t.Context()))
		if reads := w.store.reads.Load(); reads != 1 {
			t.Errorf("a round read the access %d times, want 1", reads)
		}
		got := service.pushed()
		if len(got["bob"]) != 2 || about(got["bob"], "Open") != 2 || about(got["bob"], leakMarker) != 0 || len(got["dana"]) != 0 || len(got["alice"]) != 2 || len(got["admin"]) != 0 {
			t.Errorf("sent %q, want only open work to bob, nothing to dana, and what waited to alice", got)
		}
		w.check(w.handler.SendBrowserPush(t.Context()))
		if again := service.pushed(); len(again) != 0 {
			t.Errorf("sent again: %q", again)
		}
	})
	// The last notice sent is hidden now, so the newest one bob still sees is older. It is not new.
	t.Run("access lost after sending", func(t *testing.T) {
		w := newLeakWorld(t)
		service := w.pushWorld()
		w.run("bob", "widget", "Open before")
		w.finish(restjobs.StatusSucceeded, "open")
		w.run("bob", limitedProject, leakMarker)
		w.finish(restjobs.StatusSucceeded, leakMarker)
		w.check(w.handler.SendBrowserPush(t.Context()))
		if got := service.pushed(); len(got["bob"]) != 2 {
			t.Fatalf("sent %q, want both", got)
		}
		w.limit("alice")
		w.check(w.handler.SendBrowserPush(t.Context()))
		if got := service.pushed(); len(got) != 0 {
			t.Errorf("sent old notices again: %q", got)
		}
	})
}

// Someone who was the admin keeps their browser and phone link, but gets nothing more about a project they are not in.
func TestFormerAdminIsToldNothingOfLimitedProjects(t *testing.T) {
	for name, change := range map[string]func(admin *Person, config *Config){
		"still the admin": nil,
		"disabled":        func(admin *Person, _ *Config) { admin.Enabled = false },
		"now a teammate":  func(admin *Person, config *Config) { admin.Role, config.DashboardOperatorID = "submitter", "carol" },
	} {
		t.Run(name, func(t *testing.T) {
			w := newLeakWorld(t)
			service := w.pushWorld()
			phone := &fakeAlertService{}
			server := httptest.NewServer(phone)
			defer server.Close()
			var err error
			w.handler.alerts, err = newPhoneAlerts(filepath.Join(t.TempDir(), "phone-alerts.json"), [32]byte{7})
			w.check(err)
			w.must(leakCaller{"admin", true}, "POST", "/v1/phone-alerts", `{"action":"save","url":"`+server.URL+`/topic","origin":"https://factory.example"}`)

			// One notice waits from the time as admin. The other mention is written afterwards.
			first, _ := w.run("alice", limitedProject, leakMarker+" first")
			second, _ := w.run("alice", limitedProject, leakMarker+" second")
			mention := func(thread string) {
				w.must(leakCaller{"alice", true}, "POST", "/v1/threads/"+thread+"/comments", `{"body":"@Admin"}`)
			}
			mention(first)
			w.limit("alice")
			want := 2
			if change != nil {
				want = 0
				change(&w.handler.config.People[0], &w.handler.config)
			}
			mention(second)

			w.check(w.handler.SendBrowserPush(t.Context()))
			w.check(w.handler.SendPhoneAlerts(t.Context()))
			if browser, phone := service.pushed()["admin"], phone.messages(); len(browser) != want || len(phone) != want {
				t.Errorf("sent %q to the browser and %+v to the phone, want %d of each", browser, phone, want)
			}
			page, err := w.store.ListNotificationsForPrincipal(t.Context(), "admin", restjobs.OpenProjects{All: true}, 0, 100)
			w.check(err)
			if written := len(page.Notifications); written != 1+want/2 {
				t.Errorf("%d notices were written, want %d", written, 1+want/2)
			}
		})
	}
}

// Nobody is told about what happens after they lost access, the admin always is, and an outsider's typed name is only text.
func TestMentionsOfPeopleWithoutAccess(t *testing.T) {
	alice, bob, dana, admin := leakCaller{"alice", true}, leakCaller{"bob", true}, leakCaller{"dana", true}, leakCaller{"admin", false}
	type page struct {
		Choices []restjobs.Mention `json:"mention_choices"`
	}
	choices := func(w *leakWorld, thread string) []string {
		t.Helper()
		body := w.must(alice, "GET", "/v1/threads/"+thread+"/entries", "").Body.Bytes()
		var answer page
		w.check(json.Unmarshal(body, &answer))
		names := []string{}
		for _, choice := range answer.Choices {
			if choice.Kind == "person" {
				names = append(names, choice.ID)
			}
		}
		slices.Sort(names)
		return names
	}
	// comment is alice's comment on a ticket with the name replaced, and the people it mentions.
	comment := func(w *leakWorld, thread, name string) (string, []restjobs.Mention) {
		t.Helper()
		body := w.must(alice, "POST", "/v1/threads/"+thread+"/comments", `{"body":"Hello @`+name+`"}`).Body.Bytes()
		var answer struct {
			Entry restjobs.ThreadEntry `json:"entry"`
		}
		w.check(json.Unmarshal(body, &answer))
		return strings.NewReplacer(name, "NAME", answer.Entry.ID, "ID", answer.Entry.CreatedAt.Format(time.RFC3339Nano), "TIME").Replace(string(body)), answer.Entry.Mentions
	}
	inboxes := func(w *leakWorld) map[string]int {
		counts := map[string]int{}
		for _, caller := range []leakCaller{alice, bob, dana, admin} {
			page, err := w.store.ListNotificationsForPrincipal(context.Background(), caller.id, restjobs.OpenProjects{All: true}, 0, 100)
			w.check(err)
			for _, notice := range page.Notifications {
				counts[caller.id] += max(notice.Count, 1)
			}
		}
		return counts
	}
	for _, limited := range []bool{false, true} {
		w := newLeakWorld(t)
		w.addOpenWork()
		w.addLimitedWork()
		w.targets = w.targets[:2]
		mixed, _ := w.run("alice", "widget", "Mixed")
		_, _, _, err := w.store.AdmitThreadJobAs(mixed, w.key(), "alice", restjobs.Request{Repository: limitedProject, Task: leakMarker})
		w.check(err)
		everyone := []string{"admin", "alice", "bob", "dana"}
		want := everyone
		if limited {
			w.limit("alice")
			want = []string{"admin", "alice"}
		}
		for name, thread := range map[string]string{"bob created": w.targets[0].thread, "bob is assigned": w.targets[1].thread, "a run is limited": mixed} {
			if got := choices(w, thread); !slices.Equal(got, want) {
				t.Errorf("limited %v, %s: the choices are %v, want %v", limited, name, got, want)
			}
			before := inboxes(w)
			unknown, none := comment(w, thread, "Nobody")
			if len(none) != 0 {
				t.Fatalf("a name that does not exist is a mention: %v", none)
			}
			for _, person := range []string{"Bob", "Dana"} {
				answer, mentioned := comment(w, thread, person)
				if limited && (answer != unknown || len(mentioned) != 0) {
					t.Errorf("%s: @%s answers\n  %s\n  want %s", name, person, answer, unknown)
				}
				if !limited && len(mentioned) != 1 {
					t.Errorf("%s: @%s mentions %v, want one person", name, person, mentioned)
				}
			}
			after := inboxes(w)
			for _, person := range []string{"bob", "dana"} {
				if (after[person] == before[person]) != limited {
					t.Errorf("limited %v, %s: %s had %d notices and has %d", limited, name, person, before[person], after[person])
				}
			}
			if _, mentioned := comment(w, thread, "Admin"); len(mentioned) != 1 || inboxes(w)["admin"] != after["admin"]+1 {
				t.Errorf("limited %v, %s: the admin was not told", limited, name)
			}
		}
		// The open project is as before.
		if got := choices(w, func() string { id, _ := w.run("alice", "widget", "Open"); return id }()); !slices.Equal(got, everyone) {
			t.Errorf("limited %v: the choices of open work are %v, want %v", limited, got, everyone)
		}
	}
}

// A person without access is refused like one who does not exist, wherever a member picks a person.
func TestAssigningPeopleWithoutAccess(t *testing.T) {
	alice := leakCaller{"alice", false}
	w := newLeakWorld(t)
	mixed, _ := w.run("alice", "widget", "Mixed")
	_, _, _, err := w.store.AdmitThreadJobAs(mixed, w.key(), "alice", restjobs.Request{Repository: limitedProject, Task: leakMarker})
	w.check(err)
	limited, _ := w.run("alice", limitedProject, leakMarker)
	goal := w.created(alice, "/v1/goals", `{"project":"`+limitedProject+`","name":"Ship"}`)
	schedule := w.created(alice, "/v1/schedules", `{"repository":"`+limitedProject+`","task":"Paint","cron":"0 0 1 1 *"}`)
	calls := map[string]struct{ method, path, body string }{
		"a ticket":                {"PUT", "/v1/threads/" + limited + "/owner", `{"owner":"NAME"}`},
		"a ticket's later run":    {"PUT", "/v1/threads/" + mixed + "/owner", `{"owner":"NAME"}`},
		"a new ticket":            {"POST", "/v1/threads", `{"repository":"` + limitedProject + `","task":"New","start":false,"owner":"NAME"}`},
		"a goal":                  {"PUT", "/v1/goals/" + goal, `{"owner":"NAME"}`},
		"a new goal":              {"POST", "/v1/goals", `{"project":"` + limitedProject + `","name":"New","owner":"NAME"}`},
		"a new schedule":          {"POST", "/v1/schedules", `{"repository":"` + limitedProject + `","task":"New","cron":"0 0 1 1 *","assignee":{"kind":"person","owner":"NAME"}}`},
		"a schedule that changes": {"PATCH", "/v1/schedules/" + schedule, `{"action":"edit","repository":"` + limitedProject + `","task":"Paint","cron":"0 0 1 1 *","assignee":{"kind":"person","owner":"NAME"}}`},
	}
	ask := func(name, person string) (int, string) {
		t.Helper()
		call := calls[name]
		response := w.ask(alice, call.method, call.path, strings.ReplaceAll(call.body, "NAME", person))
		return response.Code, response.Body.String()
	}
	w.limit("alice", "bob")
	for name := range calls {
		if name == "a schedule that changes" {
			continue // It is only set once below, because a change needs the current revision.
		}
		if code, body := ask(name, "bob"); code >= 300 {
			t.Errorf("%s for a member = %d %s", name, code, body)
		}
	}
	w.limit("alice")
	for name := range calls {
		unknown, missing := ask(name, "nobody")
		if unknown != http.StatusBadRequest {
			t.Errorf("%s for a person who does not exist = %d %s, want 400", name, unknown, missing)
		}
		for _, person := range []string{"bob", "dana"} {
			if code, body := ask(name, person); code != unknown || body != missing {
				t.Errorf("%s for %s = %d %s, want %d %s", name, person, code, body, unknown, missing)
			}
		}
	}
	if code, body := ask("a schedule that changes", "admin"); code >= 300 {
		t.Errorf("a schedule for the admin = %d %s", code, body)
	}
}
