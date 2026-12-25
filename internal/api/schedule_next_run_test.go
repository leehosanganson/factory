package restapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Every answer that shows a schedule, on the API and on the dashboard, says when an active one runs next.
func TestScheduleAnswersSayWhenAnActiveScheduleRunsNext(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := restjobs.OpenSQLiteStore(filepath.Join(dir, "next-run.db"), restjobs.Config{QueueCapacity: 8, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	handler := newPrincipalTestHandler(t, store, restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true})
	handler.config.DashboardOperatorID = "admin"

	type answer struct {
		ID        string     `json:"id"`
		Status    string     `json:"status"`
		UpdatedAt time.Time  `json:"updated_at"`
		NextRunAt *time.Time `json:"next_run_at"`
	}
	call := func(method, path, body, ifMatch string, dashboard bool, into any) {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+namedPrincipalToken("admin"))
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		if method == http.MethodPost {
			request.Header.Set("Idempotency-Key", "next-run-"+strconv.FormatBool(dashboard))
		}
		if ifMatch != "" {
			request.Header.Set("If-Match", ifMatch)
		}
		response := httptest.NewRecorder()
		if dashboard {
			handler.ServeAsDashboardOperator(response, request)
		} else {
			handler.ServeHTTP(response, request)
		}
		if response.Code != http.StatusOK && response.Code != http.StatusCreated {
			t.Fatalf("%s %s status=%d body=%s", method, path, response.Code, response.Body.String())
		}
		if err := json.Unmarshal(response.Body.Bytes(), into); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step string, got answer, cron string) {
		t.Helper()
		if cron == "" {
			if got.NextRunAt != nil {
				t.Errorf("%s: %s schedule says it runs next at %s", step, got.Status, got.NextRunAt)
			}
			return
		}
		want, err := restjobs.NextScheduleOccurrence(cron, time.UTC, got.UpdatedAt)
		if err != nil {
			t.Fatal(err)
		}
		if got.NextRunAt == nil || !got.NextRunAt.Equal(want) {
			t.Errorf("%s: next run=%v; want %s", step, got.NextRunAt, want)
		}
	}
	// Yearly times, so that no run falls due during the test.
	const first, second = "0 0 1 1 *", "30 6 1 7 *"
	var created struct {
		Schedule answer `json:"schedule"`
	}
	body := `{"cron":"` + first + `","repository":"widget","task":"task"}`
	call(http.MethodPost, "/v1/schedules", body, "", false, &created)
	check("created", created.Schedule, first)
	path := "/v1/schedules/" + created.Schedule.ID
	readAll := func(step, cron string) {
		t.Helper()
		var one answer
		call(http.MethodGet, path, "", "", false, &one)
		check(step+", read", one, cron)
		for _, dashboard := range []bool{false, true} {
			var list struct {
				Schedules []answer `json:"schedules"`
			}
			call(http.MethodGet, "/v1/schedules", "", "", dashboard, &list)
			if len(list.Schedules) != 1 {
				t.Fatalf("%s: %d schedules listed; want 1", step, len(list.Schedules))
			}
			check(step+", listed", list.Schedules[0], cron)
		}
	}
	readAll("created", first)
	for _, change := range []struct{ step, body, ifMatch, cron string }{
		{"edited", `{"action":"edit","cron":"` + second + `","repository":"widget","task":"task"}`, `"1"`, second},
		{"paused", `{"action":"pause"}`, `"2"`, ""},
		{"resumed", `{"action":"resume"}`, `"3"`, second},
	} {
		var changed answer
		call(http.MethodPatch, path, change.body, change.ifMatch, false, &changed)
		check(change.step, changed, change.cron)
		readAll(change.step, change.cron)
	}
	call(http.MethodPost, "/v1/schedules", body, "", true, &created)
	check("created on the dashboard", created.Schedule, first)
}
