package restapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The admin reads why Factory paused a schedule. Its owner reads it too, once the project is not hidden from them.
func TestAPausedScheduleSaysWhy(t *testing.T) {
	const ownerLost, assigneeLost = "The owner can no longer open this project.", "The assignee can no longer open this project."
	for name, test := range map[string]struct {
		member, former, want string
		owner                int
	}{
		"owner lost access":      {member: "dana", want: ownerLost, owner: http.StatusNotFound},
		"assignee lost access":   {member: "bob", want: assigneeLost, owner: http.StatusOK},
		"owner has no account":   {member: "bob", former: "bob", want: ownerLost, owner: http.StatusOK},
		"admin's name is needed": {member: "bob"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLeakWorld(t)
			bob, admin := leakCaller{"bob", false}, leakCaller{"admin", true}
			owner, assignee := bob, "dana"
			if test.want == "" {
				owner, assignee = leakCaller{"admin", false}, "bob"
			}
			id, _ := w.scheduleOf(owner, limitedProject, `{"kind":"person","owner":"`+assignee+`"}`)
			w.limit(test.member)
			for i := range w.handler.config.People {
				w.handler.config.People[i].Enabled = w.handler.config.People[i].ID != test.former
			}
			schedule, err := w.store.GetSchedule(id)
			w.check(err)
			if test.want != "" {
				assertError(t, w.ask(admin, "POST", "/v1/schedules/"+id+"/run", ""), http.StatusConflict, "schedule_blocked")
			}
			w.check(w.store.DispatchDueScheduleOccurrences(t.Context(), schedule.NextOccurrence(), 10))

			reason := func(body string) string {
				var answer struct {
					Schedules []struct {
						Reason string `json:"pause_reason"`
					} `json:"schedules"`
					Reason string `json:"pause_reason"`
				}
				w.check(json.Unmarshal([]byte(body), &answer))
				if len(answer.Schedules) == 1 {
					return answer.Schedules[0].Reason
				}
				return answer.Reason
			}
			for _, path := range []string{"/v1/schedules", "/v1/schedules/" + id} {
				if body := w.must(leakCaller{"admin", false}, "GET", path, "").Body.String(); reason(body) != test.want {
					t.Errorf("%s = %s, want %q", path, body, test.want)
				}
			}
			if body := w.must(admin, "GET", "/v1/schedules", "").Body.String(); reason(body) != test.want || strings.Contains(body, `"paused"`) != (test.want != "") {
				t.Errorf("dashboard = %s, want %q", body, test.want)
			}
			if test.want == "" {
				return
			}
			answer := w.ask(bob, "GET", "/v1/schedules/"+id, "")
			if answer.Code != test.owner || answer.Code == http.StatusOK && reason(answer.Body.String()) != test.want {
				t.Errorf("owner reads %d %s", answer.Code, answer.Body)
			}
			w.limit("bob", "dana")
			if body := w.must(bob, "GET", "/v1/schedules/"+id, "").Body.String(); reason(body) != test.want {
				t.Errorf("owner with access reads %s, want %q", body, test.want)
			}
			if page, err := w.store.ListThreads(t.Context(), 0, 0, 10); err != nil || len(page.Threads) != 0 {
				t.Errorf("tickets = %d, %v, want none", len(page.Threads), err)
			}
		})
	}
}
