package restapi

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	assetPageFile  = "plan.md"
	assetPagesPath = "/v1/folder/notebooks/" + openNotebook + "/pages"
)

// newAssetWorld is a server with a ticket and a schedule of bob's, and a notebook with a page and a picture.
func newAssetWorld(t *testing.T) (w *leakWorld, thread string, schedule string) {
	w = newLeakWorld(t)
	t.Cleanup(serveNotebookWorker(w.handler, func(op notebookOpDeliver) (any, bool) {
		page := map[string]any{"file": assetPageFile, "title": "Plan <b>", "hash": strings.Repeat("a", 64)}
		switch op.Kind {
		case "list_pages":
			return map[string]any{"pages": []any{page}, "pictures": []any{map[string]any{"file": "map.png", "size": 3}}, "truncated": false, "skipped": []any{}}, true
		case "read_page", "save_page":
			return map[string]any{"page": page, "content": "# Plan <b>\n"}, true
		case "search_pages":
			return map[string]any{"results": []any{map[string]any{"file": assetPageFile, "title": "Plan <b>", "snippet": "", "updated_at": "2026-02-17T12:35:42Z", "notebook": openNotebook, "notebook_title": "Open notes"}}, "truncated": false, "limited": true}, true
		}
		return nil, false
	}))
	thread, _ = w.run("bob", "widget", "Paint the shed")
	schedule = w.created(leakCaller{"bob", false}, "/v1/schedules", `{"repository":"widget","task":"Water the plants\nEvery week","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"dana"}}`)
	return w, thread, schedule
}

var writtenAssetID = regexp.MustCompile(`"asset_id":"(A-[0-9]+)"`)

// idIn is the one asset ID of an answer.
func idIn(t *testing.T, body string) string {
	t.Helper()
	found := writtenAssetID.FindAllStringSubmatch(body, -1)
	if len(found) != 1 {
		t.Fatalf("%d asset IDs in %s, want one", len(found), body)
	}
	return found[0][1]
}

func (w *leakWorld) asset(caller leakCaller, id string) assetResponse {
	w.t.Helper()
	var asset assetResponse
	decodeStrict(w.t, w.must(caller, "GET", "/v1/assets/"+id, "").Body.Bytes(), &asset)
	return asset
}

func TestFilteredSearchKeepsPageTime(t *testing.T) {
	w, _, _ := newAssetWorld(t)
	w.limit("alice")
	body := w.notebooks(leakCaller{"bob", true}, "/search?q=plan")
	if !strings.Contains(body, `"updated_at":"2026-02-17T12:35:42Z"`) {
		t.Errorf("expected the visible page's time in %s", body)
	}
}

func TestEveryAnswerNamesAnAssetTheSame(t *testing.T) {
	w, thread, schedule := newAssetWorld(t)
	bob, admin := leakCaller{"bob", true}, leakCaller{"admin", true}
	token := leakCaller{"bob", false}
	same := func(want assetResponse, reads ...func() string) {
		t.Helper()
		for i, read := range reads {
			id := idIn(t, read())
			if want.AssetID == "" {
				want.AssetID = id
			}
			if id != want.AssetID {
				t.Errorf("answer %d of a %s names it %s, want %s", i, want.Kind, id, want.AssetID)
			}
		}
		for _, written := range []string{want.AssetID, strings.ToLower(want.AssetID)} {
			if got := w.asset(token, written); got != want {
				t.Errorf("GET /v1/assets/%s = %+v, want %+v", written, got, want)
			}
		}
	}
	get := func(caller leakCaller, path string) func() string {
		return func() string { return w.must(caller, "GET", path, "").Body.String() }
	}
	same(assetResponse{Kind: restjobs.AssetTicket, ID: thread, Title: "Paint the shed", Project: "widget"},
		get(bob, "/v1/threads"), get(bob, "/v1/threads?scope=project"), get(bob, "/v1/threads/"+thread), get(leakCaller{"dana", true}, "/v1/threads/"+thread),
		get(admin, "/v1/threads"), get(admin, "/v1/threads/"+thread), get(token, "/v1/threads"), get(token, "/v1/threads/"+thread))
	same(assetResponse{Kind: restjobs.AssetSchedule, ID: schedule, Title: "Water the plants", Project: "widget"},
		get(admin, "/v1/schedules"), get(token, "/v1/schedules"), get(token, "/v1/schedules/"+schedule),
		func() string {
			return w.must(token, "PATCH", "/v1/schedules/"+schedule, `{"action":"pause"}`).Body.String()
		})
	same(assetResponse{Kind: restjobs.AssetPage, Project: openNotebook, File: assetPageFile},
		get(bob, assetPagesPath+"/"+assetPageFile), get(bob, "/v1/folder/notebooks/search?q=plan"), get(admin, "/v1/folder/notebooks/search?q=plan"),
		get(bob, assetPagesPath+"/"+assetPageFile+"/live"),
		func() string {
			return w.must(bob, "PUT", assetPagesPath+"/"+assetPageFile, `{"content":"# Plan\n","base_hash":""}`).Body.String()
		})

	var list struct {
		Pages, Pictures []struct {
			File    string `json:"file"`
			Title   string `json:"title"`
			AssetID string `json:"asset_id"`
		}
	}
	w.check(json.Unmarshal(w.must(bob, "GET", assetPagesPath, "").Body.Bytes(), &list))
	if page := w.asset(bob, list.Pages[0].AssetID); page.File != assetPageFile || list.Pages[0].Title != "Plan <b>" {
		t.Errorf("listed page = %+v, asset %+v", list.Pages[0], page)
	}
	if got, want := w.asset(bob, list.Pictures[0].AssetID), (assetResponse{AssetID: list.Pictures[0].AssetID, Kind: restjobs.AssetPicture, Project: openNotebook, File: "map.png"}); got != want {
		t.Errorf("picture = %+v, want %+v", got, want)
	}

	var projects projectGroupsResponse
	w.check(json.Unmarshal(w.must(bob, "GET", "/v1/project-groups", "").Body.Bytes(), &projects))
	for _, code := range projects.Code {
		if code.Folder == openNotebook || code.Folder == limitedNotebook {
			t.Errorf("a notebook is listed as code: %+v", projects.Code)
		}
		if got, want := w.asset(bob, code.AssetID), (assetResponse{AssetID: code.AssetID, Kind: restjobs.AssetCode, Project: code.Folder}); got != want {
			t.Errorf("code = %+v, want %+v", got, want)
		}
	}
	if len(projects.Code) == 0 {
		t.Error("no code is listed")
	}
}

func TestAnAssetNobodyMayOpenLooksLikeNone(t *testing.T) {
	w, _, schedule := newAssetWorld(t)
	want := w.ask(leakCaller{"bob", true}, "GET", "/v1/assets/A-999999", "")
	if want.Code != http.StatusNotFound {
		t.Fatalf("an unknown ID = %d %s", want.Code, want.Body)
	}
	refused := func(caller leakCaller, id string) {
		t.Helper()
		if got := w.ask(caller, "GET", "/v1/assets/"+id, ""); got.Code != want.Code || got.Body.String() != want.Body.String() {
			t.Errorf("%s: %s = %d %s, want %s", caller, id, got.Code, got.Body, want.Body)
		}
	}
	for _, id := range []string{"A-0", "A-01", "A-", "A", "1", "B-1", "A--1", "A-1x", "A-+1", "A-1.0", "A-999999999999999999999"} {
		refused(leakCaller{"admin", true}, id)
	}
	// The dashboard shows schedules to an admin only, and a token those its person made.
	id := w.assetID(restjobs.AssetSchedule, schedule)
	refused(leakCaller{"bob", true}, id)
	refused(leakCaller{"dana", false}, id)
	if got := w.asset(leakCaller{"admin", true}, id); got.ID != schedule {
		t.Errorf("an admin's schedule = %+v", got)
	}
}

// An answer that lost its IDs is still the answer.
func TestAnswersWorkWithoutAssetIDs(t *testing.T) {
	w, thread, schedule := newAssetWorld(t)
	w.store.failAssets.Store(true)
	admin := leakCaller{"admin", true}
	for path, text := range map[string]string{
		"/v1/threads": thread, "/v1/threads/" + thread: thread, "/v1/schedules": schedule, "/v1/schedules/" + schedule: schedule,
		assetPagesPath: assetPageFile, assetPagesPath + "/" + assetPageFile: "Plan", "/v1/folder/notebooks/search?q=plan": assetPageFile, "/v1/project-groups": `"folder":"widget"`,
	} {
		caller := admin
		if path == "/v1/schedules/"+schedule {
			caller = leakCaller{"bob", false}
		}
		if body := w.must(caller, "GET", path, "").Body.String(); !strings.Contains(body, text) || strings.Contains(body, "asset_id") {
			t.Errorf("GET %s = %s", path, body)
		}
	}
}

// The code is listed, and gets its first IDs, in the order of the names.
func TestCodeIsListedAndNumberedByName(t *testing.T) {
	w := newLeakWorld(t)
	w.handler.config.RepositoryAliases = map[string]struct{}{}
	want := []codeFolder{}
	for i := range 12 {
		name := "code-" + string(rune('a'+i))
		w.handler.config.RepositoryAliases[name] = struct{}{}
		want = append(want, codeFolder{Folder: name, AssetID: assetID(int64(i + 1))})
	}
	for range 3 {
		var got projectGroupsResponse
		decodeStrict(t, w.must(leakCaller{"admin", true}, "GET", "/v1/project-groups", "").Body.Bytes(), &got)
		if !slices.Equal(got.Code, want) {
			t.Fatalf("code = %+v, want %+v", got.Code, want)
		}
	}
}

// withoutAssetIDs writes an answer without its asset IDs and with its keys in order, for tests about everything else in it.
func withoutAssetIDs(t *testing.T, body string) string {
	t.Helper()
	var answer any
	if err := json.Unmarshal([]byte(body), &answer); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	var clean func(any)
	clean = func(value any) {
		switch value := value.(type) {
		case map[string]any:
			delete(value, "asset_id")
			for _, inner := range value {
				clean(inner)
			}
		case []any:
			for _, inner := range value {
				clean(inner)
			}
		}
	}
	clean(answer)
	out, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
