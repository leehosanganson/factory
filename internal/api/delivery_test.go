package restapi

import (
	"context"
	"encoding/json"
	"fmt"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type metadataReads struct {
	restjobs.Manager
	board, ticket int
}

func (m *metadataReads) Deliveries(_ context.Context, ids []string) (map[string]restjobs.Delivery, error) {
	m.board++
	return map[string]restjobs.Delivery{ids[0]: {State: "refused"}}, nil
}
func (m *metadataReads) WorkCopies(_ context.Context, ids []string) (map[string]restjobs.WorkCopy, error) {
	m.ticket++
	return map[string]restjobs.WorkCopy{ids[0]: {LeftOut: 1}}, nil
}
func (m *metadataReads) QueueDelivery(context.Context, string, bool) error { return nil }
func TestBatchDeliveryMetadata(t *testing.T) {
	m := newTestManager(t, managerConfig(4, 8, 8))
	h := newPrincipalTestHandler(t, m, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
	reads := &metadataReads{Manager: m}
	h.manager = reads
	h.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{}
	var threads []restjobs.ThreadSummary
	var snapshot restjobs.ThreadSnapshot
	snapshot.Thread.Submitter = "alice"
	for i := range 100 {
		id := fmt.Sprint(i)
		threads = append(threads, restjobs.ThreadSummary{ID: id, LatestJob: id, LatestStatus: restjobs.StatusFailed, Submitter: "alice"})
		snapshot.Jobs = append(snapshot.Jobs, restjobs.Snapshot{ID: id, Submitter: "alice", Status: restjobs.StatusFailed})
	}
	rows := h.projectDashboardThreadSummaries(threads, "alice")
	if reads.board != 1 || rows[0].Delivery == nil || rows[1].Delivery != nil {
		t.Fatalf("board reads %d", reads.board)
	}
	jobs := h.projectThreadJobs(t.Context(), snapshot, restserver.Principal{ID: "alice"})
	if reads.ticket != 1 || jobs[0].(submitterThreadJobResponse).DownloadLeftOut != 1 {
		t.Fatalf("ticket reads %d", reads.ticket)
	}
}

func TestPostgresDeliveryHTTP(t *testing.T) {
	s, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": {Provider: "github", Repository: "acme/widget", BaseBranch: "main"}}
	ticket, _, err := s.AdmitThreadAs("delivery-ticket", "alice", restjobs.Request{Repository: "widget", Task: "change"})
	if err != nil {
		t.Fatal(err)
	}
	a := claimPostgresHTTPWorkerJob(t, h, "delivery-first")
	id := a.Job.ID
	prefix := "/v1/worker/attempts/" + id + "/"
	attempt := fmt.Sprintf(`"generation":%d,"owner_token":%q,"worker_id":"http-worker","boot_id":"http-boot"`, a.Attempt.Generation, a.Attempt.OwnerToken)
	commit := strings.Repeat("a", 40)
	worker := func(path, body string, code int) string {
		t.Helper()
		w := remoteRequest(h, path, body, remoteTestSecret)
		if w.Code != code {
			t.Fatal(path, w.Code)
		}
		return w.Body.String()
	}
	worker(prefix+"provider-intent", fmt.Sprintf(`{%s,"commit":%q,"description":{"JobID":%q}}`, attempt, commit, id), 200)
	worker(prefix+"finish", fmt.Sprintf(`{%s,"status":"failed","evidence":{"failure":"workflow_permission","checks":[{"name":"check-01","outcome":"passed"}],"limitations":[]},"publication":{}}`, attempt), 200)
	who := "alice"
	person := func(method, path string, code int, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(w, httptest.NewRequest(method, path, nil), restserver.Principal{ID: who, Role: "submitter"})
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
	}
	path := "/v1/jobs/" + id + "/publish"
	person("POST", path, 409, "computer_offline")
	req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(`{"claim_id":"next-id","worker_id":"http-worker","boot_id":"new-boot","repositories":["widget"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Factory-Delivery", "1")
	req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	h.ServeHTTP(httptest.NewRecorder(), req)
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, `"can_retry":true`)
	person("GET", "/v1/threads", 200, `"can_retry":true`)
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, `"reason":"workflows"`)
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, `"outcome":"passed"`)
	if _, err := s.AssignThreadOwnerAs(ticket.Thread.ID, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	who = "bob"
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, `"can_retry":true`)
	who = "alice"
	person("POST", path, 202, "sending")
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, `"queued":true`)
	person("POST", path, 409, "delivery_uncertain")
	const poll = "/v1/worker/delivery"
	worker(poll, `{"worker_id":"http-worker","boot_id":"wrong-boot"}`, 204)
	machine := h.harness.compute["http-worker"]
	machine.paused = true
	if h.harness.compute == nil {
		h.harness.compute = make(map[string]computeRecord)
	}
	h.harness.compute["http-worker"] = machine
	const take = `{"worker_id":"http-worker","boot_id":"new-boot"}`
	worker(poll, take, 204)
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, `"online":false`)
	machine.paused = false
	h.harness.compute["http-worker"] = machine
	var result struct{ Task restjobs.DeliveryTask }
	if json.Unmarshal([]byte(worker(poll, take, 200)), &result) != nil || result.Task.Commit != commit {
		t.Fatal("missing delivery")
	}
	person("POST", "/v1/threads/"+ticket.Thread.ID+"/complete", 409, "delivery_busy")
	ack := func(token string, code int) {
		worker(poll, fmt.Sprintf(`{"worker_id":"http-worker","boot_id":"new-boot","owner_token":%q,"job_id":%q,"version":%d}`, token, id, result.Task.Version), code)
	}
	ack(strings.Repeat("f", 64), 409)
	ack(result.Task.OwnerToken, 204)
	person("POST", "/v1/jobs/"+id+"/publication-check", 202, `"state":"sending"`)
	if json.Unmarshal([]byte(worker(poll, take, 200)), &result) != nil || !result.Task.Check {
		t.Fatal("missing check")
	}
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, `"state":"sending"`)
	worker(poll, fmt.Sprintf(`{"worker_id":"http-worker","boot_id":"new-boot","owner_token":%q,"job_id":%q,"version":%d,"outcome":{"provider":"github","repository":"acme/widget","branch":"factory/job/%s","commit":%q,"state":"open","url":"https://github.com/acme/widget/pull/7","number":7}}`, result.Task.OwnerToken, id, result.Task.Version, id, commit), 204)
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, `"number":7`)
	person("POST", path, 409, "delivery_done")
	if _, _, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, "next", "alice", restjobs.Request{Repository: "widget", Task: "correct"}); err != nil {
		t.Fatal(err)
	}
	worker("/v1/worker/claims", `{"claim_id":"older-worker","worker_id":"http-worker","boot_id":"new-boot","repositories":["widget"]}`, 204)
	person("GET", "/v1/threads/"+ticket.Thread.ID, 200, "This computer needs an update.")
	for _, state := range []string{"refused", "uncertain", "send", "check", "held"} {
		view := h.deliveryView(id, restjobs.Delivery{Worker: "http-worker", Continuation: true, State: state}, false)
		if view.Message != "This computer needs an update." || view.CanRetry || view.CanCheck || view.CanAllow {
			t.Errorf("%s: missing update notice or action enabled", state)
		}
	}
}

func TestPostgresMissingCorrectionHTTP(t *testing.T) {
	s, h := newPostgresRemoteWorkerHTTPFixture(t)
	ticket, _, err := s.AdmitThreadAs("original", "alice", restjobs.Request{Repository: "widget", Task: "change"})
	if err != nil {
		t.Fatal(err)
	}
	claim := func(name, commit string) restjobs.AttemptClaim {
		t.Helper()
		a, err := s.ClaimRemoteAttempt(t.Context(), name, "http-worker", "http-boot", []string{"widget"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.BindRemotePublicationPolicy(a.Attempt, restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}); err != nil {
			t.Fatal(err)
		}
		if err := s.RecordDeliveryIntent(a.Attempt, commit, []byte("{}")); err != nil {
			t.Fatal(err)
		}
		return a
	}
	commit, next := strings.Repeat("a", 40), strings.Repeat("b", 40)
	first := claim("original-claim", commit)
	pr := restjobs.ProviderOutcome{Provider: "github", Repository: "acme/widget", Number: 7, URL: "https://github.com/acme/widget/pull/7", Branch: "factory/job/" + first.Job.ID, Commit: commit, State: "open"}
	if err := s.FinishRemotePublicationAttempt(first.Attempt, restjobs.StatusSucceeded, restjobs.VerificationEvidence{}, restjobs.RemotePublicationResult{Outcome: &pr}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := s.AdmitThreadJobAs(ticket.Thread.ID, "correction", "alice", restjobs.Request{Repository: "widget", Task: "correct"}); err != nil {
		t.Fatal(err)
	}
	correction := claim("correction-claim", next)
	if err := s.FinishRemotePublicationAttempt(correction.Attempt, restjobs.StatusFailed, restjobs.VerificationEvidence{Failure: restjobs.FailurePublish}, restjobs.RemotePublicationResult{Uncertain: true}); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(`{"claim_id":"available","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Factory-Delivery", "1")
	req.Header.Set("Factory-Continue-PR", "1")
	req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	h.ServeHTTP(httptest.NewRecorder(), req)

	job := correction.Job.ID
	person := func(method, path string, code int, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(w, httptest.NewRequest(method, path, nil), restserver.Principal{ID: "alice", Role: "submitter"})
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s %d missing %s", path, w.Code, want)
		}
	}
	detail := "/v1/threads/" + ticket.Thread.ID
	path := "/v1/jobs/" + job
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/repos/acme/widget/pulls/7" {
			t.Errorf("unexpected GitHub request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"number":7,"state":"open","html_url":"https://github.com/acme/widget/pull/7","head":{"ref":"factory/job/%s","sha":%q,"repo":{"full_name":"acme/widget"}},"base":{"ref":"main","repo":{"full_name":"acme/widget"}}}`, first.Job.ID, commit)
	}))
	defer github.Close()
	reader := restprovider.NewGitHubPublisherWithTokenPushAt(github.URL, "test", github.Client(), nil)
	const poll = "/v1/worker/delivery"
	for range 3 {
		person("GET", detail, 200, `"checking":true`)
		person("POST", path+"/publish", 409, "delivery_uncertain")
		person("POST", path+"/publication-check", 202, `"checking":true`)
		w := remoteRequest(h, poll, `{"worker_id":"http-worker","boot_id":"http-boot"}`, remoteTestSecret)
		var check struct{ Task restjobs.DeliveryTask }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &check) != nil {
			t.Fatal("claim check", w.Code)
		}
		task := check.Task
		if !task.Check || task.JobID != job || task.Commit != next || task.Policy.PreviousCommit != commit {
			t.Fatal("missing correction check")
		}
		p := task.Policy
		_, err = reader.Reconcile(t.Context(), restprovider.PublishRequest{JobID: job, Worktree: t.TempDir(), Title: "Correction", Commit: task.Commit, Repository: p.Repository, BaseBranch: p.BaseBranch, Branch: p.Branch, PullNumber: p.PullNumber, PreviousCommit: p.PreviousCommit})
		if err != restprovider.ErrPublicationAbsent {
			t.Fatalf("expected missing correction, got %v", err)
		}
		body := fmt.Sprintf(`{"worker_id":"http-worker","boot_id":"http-boot","owner_token":%q,"job_id":%q,"version":%d,"absent":true}`, task.OwnerToken, job, task.Version)
		if w := remoteRequest(h, poll, body, remoteTestSecret); w.Code != 204 {
			t.Fatal("report missing correction", w.Code)
		}
	}
	person("GET", detail, 200, `"state":"refused"`)
	person("GET", detail, 200, `"reason":"change_missing"`)
	person("GET", detail, 200, `"can_retry":true`)
	person("POST", path+"/publish", 202, `"state":"sending"`)
	w := remoteRequest(h, poll, `{"worker_id":"http-worker","boot_id":"http-boot"}`, remoteTestSecret)
	var check struct{ Task restjobs.DeliveryTask }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &check) != nil || check.Task.Check {
		t.Fatal("missing retry", w.Code)
	}
	body := fmt.Sprintf(`{"worker_id":"http-worker","boot_id":"http-boot","owner_token":%q,"job_id":%q,"version":%d,"absent":true,"failure":"description_permission"}`, check.Task.OwnerToken, job, check.Task.Version)
	if w := remoteRequest(h, poll, body, remoteTestSecret); w.Code != 204 {
		t.Fatal("report refused description", w.Code)
	}
	person("GET", detail, 200, "The commit arrived, but the description was not updated. Access was denied. Check permissions.")
	person("POST", path+"/publication-check", 409, "delivery_uncertain")
}

func TestPostgresHeldDelivery(t *testing.T) {
	s, h := newPostgresRemoteWorkerHTTPFixture(t)
	h.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": {Provider: "github", Repository: "acme/widget", BaseBranch: "main"}}
	ticket, _, err := s.AdmitThreadAs("held-ticket", "alice", restjobs.Request{Repository: "widget", Task: "change"})
	if err != nil {
		t.Fatal(err)
	}
	a := claimPostgresHTTPWorkerJob(t, h, "held-claim")
	id := a.Job.ID
	commit := strings.Repeat("a", 40)
	finish := fmt.Sprintf(`{"generation":%d,"owner_token":%q,"worker_id":"http-worker","boot_id":"http-boot","status":"failed","evidence":{"failure":"secret","checks":[],"limitations":[]},"publication":{"held":{"commit":%q,"digest":%q,"findings":[{"kind":"Password","path":"app.go","line":4}],"findings_total":1,"checked":true}}}`, a.Attempt.Generation, a.Attempt.OwnerToken, commit, strings.Repeat("c", 64))
	for range 2 {
		w := remoteRequest(h, "/v1/worker/attempts/"+id+"/finish", finish, remoteTestSecret)
		if w.Code != 200 {
			t.Fatal("finish", w.Code)
		}
	}
	req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(`{"claim_id":"next-id","worker_id":"http-worker","boot_id":"new-boot","repositories":["widget"]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Factory-Delivery", "1")
	req.Header.Set("Factory-Secret-Check", "1")
	req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	if response.Header().Get("Factory-Secret-Check") != "1" {
		t.Fatal("missing capability")
	}
	person := func(method, path, body string, code int, want string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h.ServeAsDashboardSubmitter(w, req, restserver.Principal{ID: "alice", Role: "submitter"})
		if w.Code != code || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%s %d missing %s", path, w.Code, want)
		}
	}
	path := "/v1/jobs/" + id + "/publish"
	person("GET", "/v1/threads/"+ticket.Thread.ID, "", 200, `"can_allow":true`)
	person("GET", "/v1/threads/"+ticket.Thread.ID, "", 200, "app.go")
	if _, err := s.AssignThreadOwnerAs(ticket.Thread.ID, "alice", false, "bob"); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/v1/threads", "/v1/threads/" + ticket.Thread.ID} {
		w := httptest.NewRecorder()
		h.ServeAsDashboardSubmitter(w, httptest.NewRequest("GET", route, nil), restserver.Principal{ID: "bob", Role: "submitter"})
		if w.Code != 200 || !strings.Contains(w.Body.String(), "held") || strings.Contains(w.Body.String(), "app.go") {
			t.Fatal("wrong projection for ticket holder without result access")
		}
	}
	person("POST", path, "", 409, "secret_held")
	person("POST", path+"?allow_secrets=true&commit="+commit, "", 409, "secret_held")
	allow := func(hash string) string { return fmt.Sprintf(`{"allow_secrets":true,"commit":%q}`, hash) }
	person("POST", path, allow(strings.Repeat("b", 40)), 409, "secret_held")
	for range 2 {
		person("POST", path, allow(commit), 202, "sending")
	}
	person("GET", "/v1/threads/"+ticket.Thread.ID+"/entries", "", 200, "Chose Send anyway")
	const poll = `{"worker_id":"http-worker","boot_id":"new-boot"}`
	w := remoteRequest(h, "/v1/worker/delivery", poll, remoteTestSecret)
	var result struct{ Task restjobs.DeliveryTask }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || !result.Task.Allowed || result.Task.Commit != commit {
		t.Fatal("wrong task", w.Code)
	}
	if w := remoteRequest(h, "/v1/worker/delivery", poll, remoteTestSecret); w.Code != 204 {
		t.Fatal("duplicate task")
	}
}

// A completed ticket keeps the delivery in its detail as information only.
func TestPostgresCompletedDelivery(t *testing.T) {
	for _, state := range []string{"refused", "uncertain", "held"} {
		t.Run(state, func(t *testing.T) {
			s, h := newPostgresRemoteWorkerHTTPFixture(t)
			h.config.DashboardOperatorID = "admin"
			h.config.RemoteWorkerAPI.PublicationPolicies = map[string]restjobs.RemotePublicationPolicy{"widget": {Provider: "github", Repository: "acme/widget", BaseBranch: "main"}}
			ticket, _, err := s.AdmitThreadAs("completed-ticket", "alice", restjobs.Request{Repository: "widget", Task: "change"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.AssignThreadOwnerAs(ticket.Thread.ID, "alice", false, "bob"); err != nil {
				t.Fatal(err)
			}
			a := claimPostgresHTTPWorkerJob(t, h, "completed-claim")
			id, commit := a.Job.ID, strings.Repeat("a", 40)
			attempt := fmt.Sprintf(`"generation":%d,"owner_token":%q,"worker_id":"http-worker","boot_id":"http-boot"`, a.Attempt.Generation, a.Attempt.OwnerToken)
			worker := func(path, body string) string {
				t.Helper()
				w := remoteRequest(h, path, body, remoteTestSecret)
				if w.Code != 200 && w.Code != 204 {
					t.Fatal(path, w.Code, w.Body.String())
				}
				return w.Body.String()
			}
			prefix := "/v1/worker/attempts/" + id + "/"
			failure, publication := "push_refused", "{}"
			switch state {
			case "held":
				failure = "secret"
				publication = fmt.Sprintf(`{"held":{"commit":%q,"digest":%q,"findings":[{"kind":"Password","path":"app.go","line":4}],"findings_total":1,"checked":true}}`, commit, strings.Repeat("c", 64))
			case "uncertain":
				failure, publication = "publish", `{"uncertain":true}`
			}
			if state != "held" {
				worker(prefix+"provider-intent", fmt.Sprintf(`{%s,"commit":%q,"description":{"JobID":%q}}`, attempt, commit, id))
			}
			worker(prefix+"finish", fmt.Sprintf(`{%s,"status":"failed","evidence":{"failure":%q,"checks":[],"limitations":[]},"publication":%s}`, attempt, failure, publication))
			req := httptest.NewRequest("POST", "/v1/worker/claims", strings.NewReader(`{"claim_id":"next-id","worker_id":"http-worker","boot_id":"new-boot","repositories":["widget"]}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Factory-Delivery", "1")
			req.Header.Set("Factory-Secret-Check", "1")
			req.Header.Set("Authorization", "Bearer "+remoteTestSecret)
			h.ServeHTTP(httptest.NewRecorder(), req)

			call := func(who, method, path, body string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(method, path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				h.ServeAsDashboardSubmitter(w, req, restserver.Principal{ID: who, Role: "submitter"})
				return w
			}
			detail := "/v1/threads/" + ticket.Thread.ID
			allowed := map[string]string{"refused": "can_retry", "held": "can_allow"}[state]
			// read checks who gets the delivery, and which of its actions are on.
			read := func(want, action string) {
				t.Helper()
				for _, who := range []string{"alice", "bob"} {
					w := call(who, "GET", detail, "")
					var got struct {
						Jobs []struct {
							Delivery map[string]any `json:"delivery"`
						} `json:"jobs"`
					}
					if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Jobs) != 1 || got.Jobs[0].Delivery["state"] != want {
						t.Fatalf("%s: %d %s", who, w.Code, w.Body.String())
					}
					for _, flag := range []string{"can_retry", "can_check", "can_allow"} {
						if got.Jobs[0].Delivery[flag] != (flag == action) {
							t.Fatalf("%s %s = %v", who, flag, got.Jobs[0].Delivery[flag])
						}
					}
					if found := strings.Contains(w.Body.String(), "app.go"); found != (who == "alice" && state == "held") {
						t.Fatalf("%s sees findings: %v", who, found)
					}
				}
				w := httptest.NewRecorder()
				h.ServeAsDashboardOperator(w, httptest.NewRequest("GET", detail, nil))
				if w.Code != 200 || strings.Contains(w.Body.String(), `"delivery"`) {
					t.Fatalf("admin who does not hold the ticket: %d %s", w.Code, w.Body.String())
				}
				if w := call("carol", "GET", detail, ""); strings.Contains(w.Body.String(), `"delivery"`) {
					t.Fatalf("another person: %d %s", w.Code, w.Body.String())
				}
			}
			if state == "uncertain" {
				read("sending", "")
			} else {
				read(state, allowed)
			}
			if w := call("alice", "POST", detail+"/complete", ""); w.Code != 200 {
				t.Fatalf("complete: %d %s", w.Code, w.Body.String())
			}
			read(state, "")
			if w := call("alice", "GET", "/v1/threads", ""); w.Code != 200 || strings.Contains(w.Body.String(), `"delivery"`) || !strings.Contains(w.Body.String(), `"state":"done"`) {
				t.Fatalf("list: %d %s", w.Code, w.Body.String())
			}
			for path, body := range map[string]string{"publish": "", "publication-check": "", "publish?": fmt.Sprintf(`{"allow_secrets":true,"commit":%q}`, commit)} {
				if w := call("alice", "POST", "/v1/jobs/"+id+"/"+path, body); w.Code != 409 || !strings.Contains(w.Body.String(), "delivery_done") {
					t.Fatalf("%s on a completed ticket: %d %s", path, w.Code, w.Body.String())
				}
			}
		})
	}
}

func TestMissingDeliveryAfterCheck(t *testing.T) {
	h := &Handler{now: time.Now}
	h.harness.isolation = map[string]workerIsolation{"worker": {seen: time.Now(), deliveryBoot: "boot", continuePR: true}}
	d := restjobs.Delivery{Worker: "worker", Provider: restjobs.ProviderGitHub, State: "refused", Failure: restjobs.FailureNotFound}
	for _, reason := range []string{"missing", "change_missing"} {
		view := h.deliveryView("job", d, false)
		if view.Reason != reason || !view.CanRetry || view.CanCheck {
			t.Errorf("want %s with retry, got %+v", reason, view)
		}
		d.Continuation = true
	}
}

func TestCompletedDeliveryProjection(t *testing.T) {
	m := newTestManager(t, managerConfig(4, 8, 8))
	h := newPrincipalTestHandler(t, m, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true})
	h.manager = &metadataReads{Manager: m}
	h.config.RemoteWorkerAPI = &RemoteWorkerAPIConfig{}
	now := time.Now()
	thread := restjobs.Thread{Submitter: "alice", CompletedAt: &now}
	delivery := func(jobs ...restjobs.Snapshot) *deliveryView {
		rows := h.projectThreadJobs(t.Context(), restjobs.ThreadSnapshot{Thread: thread, Jobs: jobs}, restserver.Principal{ID: "alice"})
		return rows[0].(submitterThreadJobResponse).Delivery
	}
	run := restjobs.Snapshot{ID: "1", Submitter: "alice", Status: restjobs.StatusFailed}
	if delivery(run) == nil {
		t.Fatal("kept work is not named")
	}
	if delivery(run, restjobs.Snapshot{ID: "2", Submitter: "alice", Status: restjobs.StatusFailed}) != nil {
		t.Fatal("an earlier run names kept work")
	}
	run.Status = restjobs.StatusSucceeded
	if delivery(run) != nil {
		t.Fatal("settled work is named")
	}
}

func TestDeliveryAccess(t *testing.T) {
	m := newTestManager(t, managerConfig(4, 8, 8))
	h := newPrincipalTestHandler(t, m, restserver.PrincipalConfig{ID: "admin", Role: "operator", Enabled: true}, restserver.PrincipalConfig{ID: "alice", Role: "submitter", Enabled: true}, restserver.PrincipalConfig{ID: "bob", Role: "submitter", Enabled: true})
	s, _, err := m.AdmitThreadAs("retry-alice", "alice", restjobs.Request{Repository: "widget", Task: "change"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"publish", "publication-check"} {
		for _, who := range []string{"bob", "alice"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("POST", "/v1/jobs/"+s.Jobs[0].ID+"/"+path, nil)
			h.ServeAsDashboardSubmitter(w, r, restserver.Principal{ID: who, Role: "submitter"})
			if who == "bob" && w.Code != 404 || who == "alice" && (w.Code != 409 || !strings.Contains(w.Body.String(), "delivery_done")) {
				t.Fatalf("%s %s %d %s", path, who, w.Code, w.Body.String())
			}
		}
	}
}
