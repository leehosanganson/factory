package restapi

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// Someone else's schedule and one's own bring the same news: an Inbox entry and a push that names the ticket.
func TestDueScheduleTellsThePersonWhoIsUp(t *testing.T) {
	h, _, service := newPushHandler(t, 5, filepath.Join(t.TempDir(), "push"))
	store := openRunNowStore(t)
	store.SetScheduleDirectory(restjobs.ScheduleDirectory{Assignable: func(string) bool { return true }})
	h.manager = store
	if res := dashboardPush(h, "bob", http.MethodPost, `{"action":"subscribe","origin":"https://factory.example","subscription":`+browserSubscription(t, "bob")+`}`); res.Code != http.StatusOK {
		t.Fatal(res.Body)
	}
	for _, owner := range []string{"alice", "bob"} {
		schedule, _, err := store.CreateSchedule(owner, "plants", restjobs.ScheduleInput{Cron: "0 9 1 1 *", Repository: "widget", Task: "Water for " + owner, TimeZone: "Europe/London", Assignee: &restjobs.ScheduleAssignee{Kind: "person", Owner: "bob"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.DispatchDueScheduleOccurrences(t.Context(), schedule.NextOccurrence(), 1); err != nil {
			t.Fatal(err)
		}
		if err := h.SendBrowserPush(t.Context()); err != nil {
			t.Fatal(err)
		}
		inbox := principalRequest(h, http.MethodGet, "/v1/notifications", "", namedPrincipalToken("bob"))
		if inbox.Code != http.StatusOK || !strings.Contains(inbox.Body.String(), "Water for "+owner) {
			t.Errorf("Inbox after a schedule of %s: %d %s", owner, inbox.Code, inbox.Body)
		}
		if got := service.titles(endpointOf("bob")); len(got) == 0 || !strings.Contains(got[len(got)-1], "Water for "+owner) || !strings.Contains(got[len(got)-1], "was assigned to you") {
			t.Errorf("push after a schedule of %s: %q", owner, got)
		}
	}
}
