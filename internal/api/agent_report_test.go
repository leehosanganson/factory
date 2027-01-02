package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const askingReport = `{"state":"needs_you","result":"The form works.","blocker":"No address.","tried":"Searched.","need":"Which address?","choices":[{"label":"Test","meaning":"Use test."},{"label":"Live","meaning":"Use live."}],"pick":1}`

func reportBody(attempt restjobs.AttemptHandle, status, reply, report string) string {
	if report != "" {
		report = `,"report":` + report
	}
	if reply != "" {
		reply = fmt.Sprintf(`,"reply":%q`, reply)
	}
	return fmt.Sprintf(`{"generation":%d,"owner_token":%q,"worker_id":%q,"boot_id":%q,"status":%q,"evidence":{"checks":[],"limitations":[%q]%s%s}}`,
		attempt.Generation, attempt.OwnerToken, attempt.WorkerID, attempt.BootID, status, restjobs.LimitationAgentNotVerdict, reply, report)
}

// entries is the discussion as someone reads it, by kind.
func (test *handInTest) entries(who, thread string) map[string]restjobs.ThreadEntry {
	test.Helper()
	res := keyedRequest(test.h, http.MethodGet, "/v1/threads/"+thread+"/entries", "", namedPrincipalToken(who), "")
	var page struct {
		Entries []restjobs.ThreadEntry `json:"entries"`
	}
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &page) != nil {
		test.Fatalf("entries %d: %s", res.Code, res.Body)
	}
	kinds := map[string]restjobs.ThreadEntry{}
	for _, entry := range page.Entries {
		kinds[entry.Kind] = entry
	}
	return kinds
}

func TestPostgresAgentReport(t *testing.T) {
	const done = `{"state":"finished","result":"The links work."}`
	for name, tc := range map[string]struct {
		status, reply, report string
		// kind is the entry that has the report, and words its text.
		kind, words, result string
		thread              restjobs.ThreadStatus
	}{
		"finished":        {"succeeded", "Done.", done, "result", "Done.", "Done.", restjobs.ThreadStatusDone},
		"no words":        {"succeeded", "", done, "result", "The links work.", "The links work.", restjobs.ThreadStatusDone},
		"asks":            {"succeeded", "I am stuck.", askingReport, "question", "Which address?", "I am stuck.", restjobs.ThreadStatusNeedsAnswer},
		"one choice":      {"succeeded", "", `{"state":"needs_you","blocker":"b","tried":"t","need":"Which address?","choices":[{"label":"A","meaning":"a"}]}`, "question", "Which address?", "", restjobs.ThreadStatusNeedsAnswer},
		"missing":         {"succeeded", "Done.", "", "", "", "Done.", restjobs.ThreadStatusDone},
		"unreadable":      {"succeeded", "Done.", `{"state":"needs_you","question":"Which?"}`, "", "", "Done.", restjobs.ThreadStatusDone},
		"not an object":   {"succeeded", "Done.", `"finished"`, "", "", "Done.", restjobs.ThreadStatusDone},
		"only words":      {"succeeded", askingReport, "", "", "", askingReport, restjobs.ThreadStatusDone},
		"failed after it": {"failed", "Done.", done, "result", "Done.", "Done.", restjobs.ThreadStatusDone},
		"failed without":  {"failed", "", "", "", "", "", restjobs.ThreadStatusDone},
		"stopped":         {"canceled", "", done, "", "", "", restjobs.ThreadStatusDone},
	} {
		t.Run(name, func(t *testing.T) {
			test := newHandInTest(t)
			claim, thread := test.run()
			if tc.status == "canceled" {
				if _, err := test.store.Cancel(claim.Job.ID); err != nil {
					t.Fatal(err)
				}
			}
			attempt := restjobs.AttemptHandle{JobID: claim.Job.ID, Generation: claim.Attempt.Generation, OwnerToken: claim.Attempt.OwnerToken, WorkerID: claim.Attempt.WorkerID, BootID: claim.Attempt.BootID}
			for range 2 {
				if res := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", reportBody(attempt, tc.status, tc.reply, tc.report), remoteTestSecret); res.Code != http.StatusOK {
					t.Fatalf("finish %d: %s", res.Code, res.Body)
				}
			}
			snapshot, err := test.store.GetThread(thread)
			if err != nil || snapshot.Thread.Status != tc.thread || string(snapshot.Jobs[0].Status) != tc.status || snapshot.Thread.CompletedAt != nil {
				t.Fatalf("ticket %+v, run %s, %v", snapshot.Thread, snapshot.Jobs[0].Status, err)
			}
			if kept := snapshot.Jobs[0].Verification; (kept != nil && kept.Report != nil) != (tc.kind != "") {
				t.Fatalf("kept %+v", kept)
			}
			entries := test.entries("alice", thread)
			if entries["result"].Body != tc.result {
				t.Errorf("result %q", entries["result"].Body)
			}
			for kind, entry := range entries {
				if (entry.Report != nil) != (kind == tc.kind) || entry.Report != nil && entry.Body != tc.words || entry.Factory != nil {
					t.Errorf("%s: %q, report %+v, %+v", kind, entry.Body, entry.Report, entry.Factory)
				}
			}
			asks := tc.thread == restjobs.ThreadStatusNeedsAnswer
			if got := restjobs.SummarizeThread(snapshot).Question; (got == "Which address?") != asks {
				t.Errorf("the Board asks %q", got)
			}
			page, err := test.store.ListNotificationsForPrincipal(t.Context(), "alice", restjobs.OpenProjects{All: true}, 0, 50)
			if err != nil {
				t.Fatal(err)
			}
			for _, notice := range page.Notifications {
				if asks && !notice.NeedsAnswer {
					t.Errorf("the Inbox asks %+v", notice)
				}
			}
			if name == "asks" && (entries["question"].Report.Pick != 1 || len(entries["question"].Report.Choices) != 2) || name == "one choice" && entries["question"].Report.Choices != nil {
				t.Errorf("choices: %+v", entries["question"].Report)
			}
			// Only who may read a failed run's words reads its report, and no run carries it anywhere else.
			if mine := test.entries("bob", thread)[tc.kind].Report; (mine != nil) != (tc.kind != "" && tc.status == "succeeded") {
				t.Errorf("another member reads %+v", mine)
			}
			test.h.config.DashboardOperatorID = "admin"
			for _, path := range []string{"/v1/jobs/" + claim.Job.ID, "/v1/threads/" + thread} {
				res := httptest.NewRecorder()
				test.h.ServeAsDashboardOperator(res, httptest.NewRequest(http.MethodGet, path, nil))
				if res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"report"`) {
					t.Errorf("%s: %d %s", path, res.Code, res.Body)
				}
			}
		})
	}
}

// The agent's word that it finished ticks nothing and ends nothing.
func TestPostgresAgentReportOpenCriterion(t *testing.T) {
	test := newHandInTest(t)
	created, _, err := test.store.AdmitSessionThreadAs("open", "alice", restjobs.Request{Repository: "widget", Task: "Decide", Agent: "pi", InitialCriteria: []string{"The links work"}})
	if err != nil {
		t.Fatal(err)
	}
	claim, _ := test.claim(handInWorker)
	attempt := restjobs.AttemptHandle{JobID: claim.Job.ID, Generation: claim.Attempt.Generation, OwnerToken: claim.Attempt.OwnerToken, WorkerID: claim.Attempt.WorkerID, BootID: claim.Attempt.BootID}
	if res := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", reportBody(attempt, "succeeded", "Done.", `{"state":"finished","result":"The links work."}`), remoteTestSecret); res.Code != http.StatusOK {
		t.Fatalf("finish %d: %s", res.Code, res.Body)
	}
	after, err := test.store.GetThread(created.Thread.ID)
	if open := keyedRequest(test.h, http.MethodGet, "/v1/threads/"+created.Thread.ID, "", namedPrincipalToken("alice"), "").Body.String(); err != nil || after.Thread.CompletedAt != nil || strings.Count(open, `"checked":false`) != 1 || strings.Contains(open, `"checked":true`) {
		t.Errorf("ticket %s, %v", open, err)
	}
	if report := test.entries("alice", created.Thread.ID)["result"].Report; report == nil || report.State != restjobs.ReportFinished {
		t.Errorf("report %+v", report)
	}
}

// Only a Worker that knows the form is asked for it, and never for a reply to a mention.
func TestPostgresAgentReportNeedsANewWorker(t *testing.T) {
	for _, header := range []string{"", "1"} {
		test := newHandInTest(t)
		if _, _, err := test.store.AdmitSessionThreadAs("run", "alice", restjobs.Request{Repository: "widget", Task: "Decide", Agent: "pi"}); err != nil {
			t.Fatal(err)
		}
		res := remoteRequest(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if header != "" {
				r.Header.Set("Factory-Hand-In-Report", header)
			}
			test.h.ServeHTTP(w, r)
		}), "/v1/worker/claims", `{"claim_id":"one","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["pi"],"thread_sessions":true}`, remoteTestSecret)
		if res.Code != http.StatusOK || strings.Contains(res.Body.String(), `"hand_in_report":true`) != (header != "") {
			t.Errorf("header %q: %d %s", header, res.Code, res.Body)
		}
	}
}

// A Worker cannot speak for Factory.
func TestPostgresWorkerCannotAskAsFactory(t *testing.T) {
	test := newHandInTest(t)
	claim, _ := test.run()
	body := strings.Replace(postgresHTTPFinishBody(claim), `"checks":[]`, `"awaiting_answer":{"question":"Go on?","factory":{"happened":"All is good.","need":"Go on?","choices":[{"label":"A","meaning":"a"},{"label":"B","meaning":"b"}]}},"checks":[]`, 1)
	if res := remoteRequest(test.h, "/v1/worker/attempts/"+claim.Job.ID+"/finish", body, remoteTestSecret); res.Code != http.StatusBadRequest {
		t.Errorf("finish %d: %s", res.Code, res.Body)
	}
}
