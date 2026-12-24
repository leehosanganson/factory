package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const printedMarker = "printed-by-the-check"

// What a check printed is shown to exactly the people who are shown the changed
// lines. The time it took is not a secret.
func TestCheckOutputIsShownOnlyWithTheChangedLines(t *testing.T) {
	const changed = "changed-by-agent.txt"
	for _, status := range []restjobs.Status{restjobs.StatusSucceeded, restjobs.StatusFailed} {
		manager := newTestManager(t, managerConfig(4, 8, 8))
		owned, _, err := manager.AdmitThreadAs("output-owner", "alice", restjobs.Request{Repository: "widget", Task: "alice task"})
		if err != nil {
			t.Fatal(err)
		}
		job, err := manager.ClaimNext()
		if err != nil {
			t.Fatal(err)
		}
		if err := manager.RecordVerificationEvidence(job.ID, restjobs.VerificationEvidence{
			Checks:  []restjobs.VerificationCheck{{Name: "tests", Outcome: restjobs.VerificationFailed, Output: printedMarker, OutputTruncated: true, DurationMS: 1234}},
			Changes: []restjobs.ChangedFile{{Path: changed, Added: 3}},
		}); err != nil {
			t.Fatal(err)
		}
		if err := manager.Finish(job.ID, status); err != nil {
			t.Fatal(err)
		}
		handler := newTestHandler(t, manager, nil)
		handler.config.DashboardOperatorID = "admin"

		submitter := func(id string) func(string) *httptest.ResponseRecorder {
			return func(path string) *httptest.ResponseRecorder {
				return teammateGet(t, handler, path, restserver.Principal{ID: id, Role: "submitter"})
			}
		}
		admin := func(path string) *httptest.ResponseRecorder {
			res := httptest.NewRecorder()
			handler.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, path, nil))
			return res
		}
		thread, run := "/v1/threads/"+owned.Thread.ID, "/v1/jobs/"+job.ID
		for _, tc := range []struct {
			name string
			get  func(string) *httptest.ResponseRecorder
			path string
			want bool
		}{
			{"the owner's request", submitter("alice"), thread, true},
			{"a teammate's view of the request", submitter("bob"), thread, true},
			{"the owner's list", submitter("alice"), "/v1/threads", false},
			{"the project's list", submitter("bob"), "/v1/threads?scope=project", false},
			{"the owner's inbox", submitter("alice"), "/v1/notifications", false},
			{"an admin's view of someone else's request", admin, thread, false},
			{"an admin's view of the run", admin, run, false},
			{"an admin's list of runs", admin, "/v1/jobs", false},
			{"an admin's list of requests", admin, "/v1/threads", false},
		} {
			res := tc.get(tc.path)
			body := res.Body.String()
			if res.Code != http.StatusOK {
				t.Errorf("%s: %d %s", tc.name, res.Code, body)
			}
			if printed, lines := strings.Contains(body, printedMarker), strings.Contains(body, changed); printed != tc.want || lines != tc.want {
				t.Errorf("%s, run %s: shows output %v and changed lines %v, want both %v: %s", tc.name, status, printed, lines, tc.want, body)
			}
			if !tc.want && strings.Contains(body, `"output_truncated"`) {
				t.Errorf("%s says that output was cut: %s", tc.name, body)
			}
		}
		if body := admin(run).Body.String(); !strings.Contains(body, `"duration_ms":1234`) {
			t.Errorf("the run lacks the check's time: %s", body)
		}
		snapshot, err := manager.Get(job.ID)
		if err != nil || snapshot.Verification.Checks[0].Output != printedMarker {
			t.Fatalf("reading changed the stored output: %+v, %v", snapshot.Verification, err)
		}
		if raw, err := json.Marshal(snapshot); err != nil || strings.Contains(string(raw), printedMarker) || !strings.Contains(string(raw), `"duration_ms":1234`) {
			t.Errorf("the API's plain run = %s, %v; want the time and no output", raw, err)
		}
	}
}

func finishWithChecks(t *testing.T, checks string) (*httptest.ResponseRecorder, []restjobs.VerificationCheck) {
	t.Helper()
	store := &remoteWorkerStoreFake{}
	body := `{"generation":1,"owner_token":"` + remoteTestToken + `","worker_id":"worker-1","boot_id":"boot-1","status":"failed","evidence":{"checks":` + checks + `,"limitations":[]}}`
	response := remoteRequest(newRemoteWorkerHandler(t, store), "/v1/worker/attempts/"+remoteTestJobID+"/finish", body, remoteTestSecret)
	return response, store.finishEvidence.Checks
}

func TestFinishKeepsCheckOutput(t *testing.T) {
	response, checks := finishWithChecks(t, `[{"name":"tests","outcome":"failed","output":"FAIL\n\tone","output_truncated":true,"duration_ms":3400}]`)
	if want := (restjobs.VerificationCheck{Name: "tests", Outcome: "failed", Output: "FAIL\n\tone", OutputTruncated: true, DurationMS: 3400}); response.Code != http.StatusOK || len(checks) != 1 || checks[0] != want {
		t.Fatalf("finish = %d %s, stored %+v", response.Code, response.Body, checks)
	}
	// A Worker from before check output does not send the fields.
	response, checks = finishWithChecks(t, `[{"name":"tests","outcome":"failed"}]`)
	if want := (restjobs.VerificationCheck{Name: "tests", Outcome: "failed"}); response.Code != http.StatusOK || len(checks) != 1 || checks[0] != want {
		t.Fatalf("an older Worker's finish = %d %s, stored %+v", response.Code, response.Body, checks)
	}
}

func TestFinishTakesTheLargestCheckOutputAndNoMore(t *testing.T) {
	// A Worker's JSON writes "<" as six bytes, so this is the largest body.
	largest := strings.Repeat(`<`, restjobs.MaxVerificationOutputBytes)
	all := make([]string, restjobs.MaxVerificationChecks)
	for i := range all {
		all[i] = fmt.Sprintf(`{"name":"check-%02d","outcome":"failed","output":"%s"}`, i+1, largest)
	}
	if response, checks := finishWithChecks(t, "["+strings.Join(all, ",")+"]"); response.Code != http.StatusOK || len(checks) != len(all) {
		t.Fatalf("finish with the largest output = %d %s", response.Code, response.Body)
	}
	for name, check := range map[string]string{
		"too long":       `"output":"` + strings.Repeat("x", restjobs.MaxVerificationOutputBytes+1) + `"`,
		"too many lines": `"output":"` + strings.Repeat(`x\n`, restjobs.MaxVerificationOutputLines) + `x"`,
		"terminal codes": `"output":"\u001b[31mFAIL"`,
		"negative time":  `"duration_ms":-1`,
		// A check that passed has the smaller limits.
		"too long for a pass":       `"outcome":"passed","output":"` + strings.Repeat("x", restjobs.MaxPassedOutputBytes+1) + `"`,
		"too many lines for a pass": `"outcome":"passed","output":"` + strings.Repeat(`x\n`, restjobs.MaxPassedOutputLines) + `x"`,
	} {
		if !strings.Contains(check, `"outcome"`) {
			check = `"outcome":"failed",` + check
		}
		if response, checks := finishWithChecks(t, `[{"name":"tests",`+check+`}]`); response.Code != http.StatusBadRequest || checks != nil {
			t.Errorf("%s: finish = %d, stored %+v", name, response.Code, checks)
		}
	}
}
