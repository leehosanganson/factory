package restapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentCannotReachHiddenCriteria(t *testing.T) {
	w := newLeakWorld(t)
	thread, _ := w.run("bob", limitedProject, "Plant")
	path := "/v1/threads/" + thread
	base := path + "/criteria"
	var line criterionLine
	w.check(json.Unmarshal(w.must(bobHere, "POST", base, `{"text":"dry"}`).Body.Bytes(), &line))
	w.limit("alice")
	for _, res := range []*httptest.ResponseRecorder{
		w.asAgent(bobHere, "GET", path, ""),
		w.asAgent(bobHere, "POST", base, `{"text":"green"}`),
		w.asAgent(bobHere, "PUT", base+"/"+line.ID, `{"checked":true}`),
	} {
		if res.Code != 404 {
			t.Fatalf("hidden ticket: %d %s", res.Code, res.Body)
		}
	}
}

func TestThreadCriteria(t *testing.T) {
	w := newListWorld(t)
	const create = `{"repository":"widget","task":"Plant","start":false,"criteria":[" dry ","green"]}`
	key := w.key()
	for _, bad := range []string{`["ok",""]`, `null`, `["a\nb"]`, `[null]`} {
		res := w.askWith(bobToken, "POST", "/v1/threads", strings.Replace(create, `[" dry ","green"]`, bad, 1), key, 1)
		if res.Code != 400 {
			t.Fatalf("%s: %d %s", bad, res.Code, res.Body)
		}
	}
	for _, body := range []string{strings.Replace(create, "false", "true", 1), `{"repository":"widget","task":"Plant","start":true}`} {
		if res := w.askWith(bobToken, "POST", "/v1/threads", body, w.key(), 1); res.Code != 400 {
			t.Fatalf("start true: %d %s", res.Code, res.Body)
		}
	}
	var created struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
		Replayed bool `json:"replayed"`
	}
	for _, retry := range []bool{false, true} {
		res := w.askWith(bobToken, "POST", "/v1/threads", create, key, 1)
		if res.Code != 202 || json.Unmarshal(res.Body.Bytes(), &created) != nil || created.Thread.ID == "" || created.Replayed != retry {
			t.Fatalf("create: %d %s", res.Code, res.Body)
		}
	}
	path := "/v1/threads/" + created.Thread.ID
	read := func(caller leakCaller) criteriaFields {
		t.Helper()
		var got criteriaFields
		res := w.must(caller, "GET", path, "")
		if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, caller := range []leakCaller{bobToken, bobHere, adminHere, danaHere} {
		got := read(caller)
		if len(got.Criteria) != 2 || got.Criteria[0].Text != "dry" || got.Summary == nil || got.Summary.Total != 2 || got.Summary.Open != 2 {
			t.Fatal(caller, got)
		}
	}
	base := path + "/criteria"
	if res := w.ask(danaHere, "POST", base, `{"text":"no"}`); res.Code != 404 {
		t.Fatal(res.Code, res.Body)
	}
	first := read(bobHere).Criteria[0].ID
	item := base + "/" + first
	const check = `{"checked":true}`
	r := httptest.NewRequest("PUT", item, strings.NewReader(check))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+namedPrincipalToken("bob"))
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, r)
	if rec.Code != 428 {
		t.Fatal(rec.Code, rec.Body)
	}
	res := w.asAgentAt(bobHere, "PUT", item, check, 1)
	if res.Code != 200 {
		t.Fatal(res.Code, res.Body)
	}
	got := read(danaHere)
	line := got.Criteria[0]
	if !line.Checked || line.Revision != 2 || line.CheckedAt == nil || line.CheckedBy == nil || line.CheckedBy.Name != testAgent.Name || line.CheckedBy.Kind != "agent" || line.CheckedBy.ID != "connected-"+testAgent.ID || got.Summary.Open != 1 {
		t.Fatal(line)
	}
	if thread, err := w.store.GetThread(created.Thread.ID); err != nil || thread.Thread.CompletedAt != nil {
		t.Fatal(thread, err)
	}
	res = w.ask(adminHere, "PUT", item, `{"text":"changed"}`)
	if res.Code != 409 || !strings.Contains(res.Body.String(), `"revision_conflict"`) || !strings.Contains(res.Body.String(), `"current":{"id":"`+first+`"`) {
		t.Fatal(res.Code, res.Body)
	}
	for _, caller := range []leakCaller{bobHere, bobToken, adminHere} {
		list := w.must(caller, "GET", "/v1/threads", "").Body.String()
		if !strings.Contains(list, `"criteria_summary":{"open":1,"total":2}`) || strings.Contains(list, `"criteria":`) {
			t.Fatal(list)
		}
	}
	res = w.must(bobHere, "POST", path+"/complete", "")
	if !strings.Contains(res.Body.String(), `"open_criteria":1`) {
		t.Fatal(res.Body)
	}
	res = w.must(bobToken, "POST", base, `{"text":"tall","above":"`+first+`"}`)
	if res.Code != 201 || read(bobHere).Criteria[0].Text != "tall" {
		t.Fatal(res.Code, res.Body)
	}
	added := read(bobHere).Criteria[0].ID
	w.must(bobHere, "PUT", base+"/"+added+"/position", `{"below":"`+first+`"}`)
	if read(bobHere).Criteria[1].ID != added {
		t.Fatal("not moved")
	}
	for _, c := range read(bobHere).Criteria {
		w.wantStatus(bobHere, "DELETE", base+"/"+c.ID, 204)
	}
	if body := w.must(bobHere, "GET", path, "").Body.String(); strings.Contains(body, `"criteria`) {
		t.Fatal(body)
	}
}
