package restapi

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestRunFactsKeepOnlyTheStrictForm(t *testing.T) {
	linux := restjobs.RunFacts{WorkerProfile: "Linux", WorkerProfileVersion: "1.0.0"}
	claude := restjobs.RunFacts{Program: "Claude Code", ProgramVersion: "2.1.358"}
	noVersion := restjobs.RunFacts{Program: "Claude Code"}
	var full []string
	for i := range maxHarnessAgents {
		full = append(full, fmt.Sprintf("%s%02d=opencode/123456.123456.123456", strings.Repeat("a", 62), i))
	}
	for name, test := range map[string]struct {
		profile, agents []string
		want            restjobs.RunFacts
	}{
		"older Worker":           {nil, nil, restjobs.RunFacts{}},
		"profile":                {[]string{"Linux/1.0.0"}, nil, linux},
		"name with a space":      {[]string{"My own-Worker 2/1.0.0"}, nil, restjobs.RunFacts{WorkerProfile: "My own-Worker 2", WorkerProfileVersion: "1.0.0"}},
		"profile, bad version":   {[]string{"Linux/1.0.0-rc1"}, nil, restjobs.RunFacts{WorkerProfile: "Linux"}},
		"profile, huge version":  {[]string{"Linux/1.0." + strings.Repeat("9", 5000)}, nil, restjobs.RunFacts{WorkerProfile: "Linux"}},
		"profile, no version":    {[]string{"Linux"}, nil, restjobs.RunFacts{WorkerProfile: "Linux"}},
		"markup":                 {[]string{"<b>Linux</b>/1.0.0"}, nil, restjobs.RunFacts{}},
		"long name":              {[]string{strings.Repeat("a", 41) + "/1.0.0"}, nil, restjobs.RunFacts{}},
		"other letters":          {[]string{"Linuх/1.0.0"}, nil, restjobs.RunFacts{}},
		"two profiles":           {[]string{"Linux/1.0.0", "Mac/1.0.0"}, nil, restjobs.RunFacts{}},
		"agent":                  {nil, []string{"claude=claude/2.1.358"}, claude},
		"agent among others":     {nil, []string{"codex=codex/0.180.0,  claude=claude/2.1.358 , x=pi"}, claude},
		"agent without version":  {nil, []string{"claude=claude"}, noVersion},
		"agent, bad version":     {nil, []string{"claude=claude/2.1.358\"><script>"}, noVersion},
		"bad part beside a good": {nil, []string{"../x=claude/1.0.0,=,,;drop, claude=claude/2.1.358"}, claude},
		"unknown program":        {nil, []string{"claude=my secret tool/1.0.0"}, restjobs.RunFacts{}},
		"another agent only":     {nil, []string{"codex=codex/0.180.0"}, restjobs.RunFacts{}},
		"named twice":            {nil, []string{"claude=claude/2.1.358, claude=claude/2.1.359, claude=claude/2.1.358"}, restjobs.RunFacts{}},
		"two headers":            {nil, []string{"claude=claude/2.1.358", "claude=claude/2.1.358"}, restjobs.RunFacts{}},
		"longest true list":      {nil, []string{strings.Join(full, ", ")}, restjobs.RunFacts{}},
		"too long":               {nil, []string{"claude=claude/2.1.358" + strings.Repeat(", x=pi", 1000)}, restjobs.RunFacts{}},
	} {
		selections := []restjobs.HarnessSelection{{Agent: "claude"}, {Agent: "made", Setup: "claude"}, {}}
		AddRunFacts(selections, http.Header{workerProfileHeader: test.profile, agentVersionsHeader: test.agents})
		if selections[0].RunFacts != test.want || selections[1].RunFacts != test.want {
			t.Errorf("%s: %+v, want %+v", name, selections[:2], test.want)
		}
		// Work without a named agent can run on any of them, so none is named.
		if got := selections[2].RunFacts; got.Program != "" || got.ProgramVersion != "" || got.WorkerProfile != test.want.WorkerProfile {
			t.Errorf("%s: without an agent %+v", name, got)
		}
	}
	if got := readAgentVersions(strings.Join(full, ", ")); len(got) != maxHarnessAgents {
		t.Errorf("the longest list that a Worker can send has %d of %d agents", len(got), maxHarnessAgents)
	}
}

func TestPostgresPeopleWhoReadTheRunSeeWhatDidIt(t *testing.T) {
	store, handler := newPostgresRemoteWorkerHTTPFixture(t)
	passed := HarnessSettings{Revision: 1, Validation: 1, Confirmed: true, Status: "passed", Provider: "anthropic", Model: "opus"}
	handler.harness.agents = map[string]*agentHarness{"claude": {present: true, adapter: "claude", settings: passed}}
	passOnTestWorker(handler, "http-worker")
	run := func(key string, headers map[string]string) string {
		t.Helper()
		thread, _, err := store.AdmitThreadAs(key, "alice", restjobs.Request{Repository: "widget", Task: "Public title\nprivate task"})
		if err != nil {
			t.Fatal(err)
		}
		claim := func() (claim postgresHTTPWorkerClaim, body string) {
			r := httptest.NewRequest(http.MethodPost, "/v1/worker/claims", strings.NewReader(`{"claim_id":"`+key+`","worker_id":"http-worker","boot_id":"http-boot","repositories":["widget"],"ready_agents":["claude"]}`))
			r.Header.Set("Authorization", "Bearer "+remoteTestSecret)
			r.Header.Set("Content-Type", "application/json")
			for name, value := range headers {
				r.Header.Set(name, value)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &claim) != nil {
				t.Fatalf("claim = %d %s", w.Code, w.Body)
			}
			return claim, w.Body.String()
		}
		first, answer := claim()
		if strings.Contains(answer, "worker_profile") || strings.Contains(answer, `"program`) {
			t.Fatalf("the answer to a Worker has fields that it refuses: %s", answer)
		}
		// The answer was lost, and the agent updated itself before the Worker asked again.
		if headers != nil {
			headers = maps.Clone(headers)
			headers["Factory-Agent-Versions"] = "claude=claude/9.9.9"
		}
		if again, _ := claim(); again.Attempt != first.Attempt {
			t.Fatal("a repeated claim with another version is another claim")
		}
		body := strings.Replace(postgresHTTPFinishBody(first), `"evidence":{`, `"evidence":{"isolation":"process",`, 1)
		for range 2 {
			if got := remoteRequest(handler, "/v1/worker/attempts/"+first.Job.ID+"/finish", body, remoteTestSecret); got.Code != http.StatusOK {
				t.Fatalf("finish = %d %s", got.Code, got.Body)
			}
		}
		return thread.Thread.ID
	}
	read := func(thread, person, role string) string {
		t.Helper()
		return teammateGet(t, handler, "/v1/threads/"+thread, restserver.Principal{ID: person, Role: role}).Body.String()
	}
	const facts = `"worker_profile":"Linux","worker_profile_version":"1.0.0","program":"Claude Code","program_version":"2.1.358"`
	thread := run("newer", map[string]string{"Factory-Worker-Profile": "Linux/1.0.0", "Factory-Agent-Versions": "claude=claude/2.1.358"})
	if got := read(thread, "alice", "submitter"); !strings.Contains(got, `"run":{"service_label":"Anthropic","isolation":"process","model":"opus",`+facts+`}`) {
		t.Errorf("the owner reads %s", got)
	}
	for person, role := range map[string]string{"bob": "submitter", "admin": "operator"} {
		if got := read(thread, person, role); person == "bob" && !strings.Contains(got, "Public title") || strings.Contains(got, "worker_profile") || strings.Contains(got, "2.1.358") {
			t.Errorf("%s reads %s", person, got)
		}
	}
	thread = run("older", nil)
	if got := read(thread, "alice", "submitter"); !strings.Contains(got, `"run":{"service_label":"Anthropic","isolation":"process","model":"opus"}`) {
		t.Errorf("after an older Worker the owner reads %s", got)
	}
}
