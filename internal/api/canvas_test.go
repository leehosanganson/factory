package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func projectCanvas(id string) string   { return groupsPath + "/" + id + "/canvas" }
func folderCanvas(alias string) string { return "/v1/project-folders/" + alias + "/canvas" }

func card(folder, item string, x, y int) string {
	encoded, _ := json.Marshal(restjobs.CanvasPlace{Folder: folder, Item: item, X: x, Y: y})
	return string(encoded)
}

func movedBody(cards ...string) string { return `{"moved":[` + strings.Join(cards, ",") + `]}` }
func restBody(cards ...string) string  { return `{"rest":[` + strings.Join(cards, ",") + `]}` }

func (w *leakWorld) wantCanvas(caller leakCaller, path string, cards ...string) {
	w.t.Helper()
	want := `{"editable":true,"places":[` + strings.Join(cards, ",") + `]}`
	if got := strings.TrimSpace(w.must(caller, "GET", path, "").Body.String()); got != want {
		w.t.Fatalf("%s: %s =\n  %s\n  want %s", caller, path, got, want)
	}
}

// storedPlaces is what is stored of a canvas, also what nobody may be shown.
func (w *leakWorld) storedPlaces(home restjobs.CanvasHome) string {
	w.t.Helper()
	_, _, canvas, err := w.store.leakDatabase.StoredCanvas(w.t.Context(), home)
	w.check(err)
	encoded, err := json.Marshal(canvas.Places)
	w.check(err)
	return string(encoded)
}

func TestCardsStayWhereAnyoneMovedThem(t *testing.T) {
	w := newLeakWorld(t)
	plan := projectCanvas(w.group(aliceHere, "Plan", "widget", openNotebook))
	for _, canvas := range []struct{ path, folder string }{{plan, openNotebook}, {folderCanvas(limitedNotebook), limitedNotebook}} {
		page, picture := card(canvas.folder, "page:Größe & <more>.md", 10, -20), card(canvas.folder, "picture:a b.png", 0, 1_000_000)
		w.wantCanvas(danaHere, canvas.path)
		// alice drags the page, and her browser says where it put the picture. dana's browser had put both elsewhere.
		if response := w.must(aliceHere, "PUT", canvas.path, `{"moved":[`+page+`],"rest":[`+picture+`]}`); response.Code != http.StatusNoContent || response.Body.Len() != 0 {
			t.Fatalf("PUT = %d %s", response.Code, response.Body)
		}
		w.must(danaHere, "PUT", canvas.path, restBody(card(canvas.folder, "page:Größe & <more>.md", 7, 7), card(canvas.folder, "picture:a b.png", 7, 7), card(canvas.folder, "", 3, 3)))
		w.wantCanvas(danaHere, canvas.path, card(canvas.folder, "", 3, 3), page, picture)
		// A move always wins. The other card stays.
		page = card(canvas.folder, "page:Größe & <more>.md", 11, 12)
		w.must(danaHere, "PUT", canvas.path, movedBody(page))
		w.wantCanvas(aliceHere, canvas.path, card(canvas.folder, "", 3, 3), page, picture)

		// Tidying answers the places, which put everything back.
		cleared := w.must(danaHere, "DELETE", canvas.path, "")
		var tidied struct{ Places json.RawMessage }
		w.check(json.Unmarshal(cleared.Body.Bytes(), &tidied))
		w.wantCanvas(aliceHere, canvas.path)
		w.must(danaHere, "PUT", canvas.path, `{"moved":`+string(tidied.Places)+`}`)
		w.wantCanvas(aliceHere, canvas.path, card(canvas.folder, "", 3, 3), page, picture)
		w.must(danaHere, "DELETE", canvas.path, "")
		if body := strings.TrimSpace(w.must(danaHere, "DELETE", canvas.path, "").Body.String()); body != `{"editable":true,"places":[]}` {
			t.Errorf("clearing an empty canvas answers %s", body)
		}
	}
}

func TestACanvasRefusesWhatIsNoPlace(t *testing.T) {
	w := newLeakWorld(t)
	good := card("widget", "", 1, 1)
	many := make([]string, restjobs.MaxCanvasChange+1)
	for i := range many {
		many[i] = card("widget", fmt.Sprintf("page:%d%s", i, strings.Repeat("a", 60)), i, i)
	}
	bodies := map[string]string{
		"nothing": `{}`, "empty": `{"moved":[],"rest":[]}`, "null": `{"moved":null}`, "no list": `{"moved":{}}`, "a card that is null": `{"moved":[null]}`,
		"an unknown field": `{"moved":[` + good + `],"by":"me"}`, "an unknown field of a card": `{"moved":[{"folder":"widget","item":"","x":1,"y":1,"z":1}]}`,
		"no folder": movedBody(card("", "", 1, 1)), "no item": `{"moved":[{"folder":"widget","x":1,"y":1}]}`,
		"no x": `{"moved":[{"folder":"widget","item":"","y":1}]}`, "no y": `{"moved":[{"folder":"widget","item":"","x":1}]}`,
		"half a unit": `{"moved":[{"folder":"widget","item":"","x":1.5,"y":1}]}`, "too far": movedBody(card("widget", "", 1, 1_000_001)), "too far left": movedBody(card("widget", "", -1_000_001, 1)),
		"another item": movedBody(card("widget", "note:a", 1, 1)), "only a prefix": movedBody(card("widget", "request:", 1, 1)), "a long item": movedBody(card("widget", "page:"+strings.Repeat("a", 508), 1, 1)),
		"the same twice": movedBody(good, card("widget", "", 2, 2)), "moved and at rest": `{"moved":[` + good + `],"rest":[` + good + `]}`,
		"too many": movedBody(many...),
	}
	for name, body := range bodies {
		// The refusal is the same where there is no canvas, so it tells nothing.
		var answers []string
		for _, path := range []string{folderCanvas("widget"), folderCanvas(unknownProject), projectCanvas(unknownID)} {
			response := w.ask(danaHere, "PUT", path, body)
			answers = append(answers, fmt.Sprint(response.Code, response.Body))
		}
		if !strings.HasPrefix(answers[0], "400 ") || answers[1] != answers[0] || answers[2] != answers[0] {
			t.Errorf("%s: %q, want the same 400 everywhere", name, answers)
		}
	}
	w.wantCanvas(danaHere, folderCanvas("widget"))
	// A full change is larger than the requests this server takes elsewhere.
	if full := movedBody(many[1:]...); len(full) <= w.handler.config.MaxRequestBodyBytes {
		t.Fatal("a full change is no larger than the limit, so this test shows nothing")
	} else {
		w.must(danaHere, "PUT", folderCanvas("widget"), full)
	}
	assertError(t, w.ask(danaHere, "PUT", folderCanvas("widget"), movedBody(many...)+strings.Repeat(" ", maxRequestBodyBytes)), http.StatusBadRequest, "invalid_request")
}

// alice puts a limited folder into a project dana sees and moves its cards there. Every answer to dana is, byte for
// byte, what it is without them.
func TestCanvasOfLimitedFolders(t *testing.T) {
	w := newLeakWorld(t)
	w.addNotebooks("alone-notes")
	plan := w.group(danaHere, "Plan", "widget")
	open := card("widget", "", 1, 1)
	hiddenGroup := w.group(aliceHere, leakMarker, limitedProject)
	w.must(aliceHere, "PUT", "/v1/project-folders/"+limitedNotebook, moveBody(plan, ""))
	w.limitKeeping([]string{"alone-notes", openNotebook, "widget"}, "alice")
	w.must(danaHere, "PUT", projectCanvas(plan), movedBody(open))
	readers := []leakCaller{danaHere, bobHere}
	paths := func(leakCaller) []string { return []string{projectCanvas(plan)} }
	before := w.read(readers, paths)

	hidden := card(limitedNotebook, "page:"+leakMarker+".md", 5, 5)
	w.must(aliceHere, "PUT", projectCanvas(plan), movedBody(hidden))
	w.must(aliceHere, "PUT", projectCanvas(hiddenGroup), movedBody(card(limitedProject, "", 5, 5)))
	w.wantCanvas(aliceHere, projectCanvas(plan), open, hidden)
	w.wantCanvas(adminHere, projectCanvas(plan), open, hidden)
	w.same(w.read(readers, paths), before)

	// A folder that is hidden, in no project, in another project or missing is refused in the same words, and with it the
	// card dana may move.
	var refusals []string
	for _, folder := range []string{limitedNotebook, limitedProject, openNotebook, unknownProject} {
		for _, body := range []string{movedBody(card("widget", "", 9, 9), card(folder, "", 9, 9)), restBody(card("widget", "page:new.md", 9, 9), card(folder, "", 9, 9))} {
			response := w.ask(danaHere, "PUT", projectCanvas(plan), body)
			refusals = append(refusals, fmt.Sprint(response.Code, response.Header(), response.Body))
		}
	}
	if slices.Sort(refusals); !strings.HasPrefix(refusals[0], "404 ") || refusals[0] != refusals[len(refusals)-1] {
		t.Errorf("refusals = %q, want the same 404", refusals)
	}
	w.wantCanvas(aliceHere, projectCanvas(plan), open, hidden)

	// A canvas that is hidden answers like one that is missing.
	for _, call := range []struct{ method, body string }{{"GET", ""}, {"PUT", movedBody(card("widget", "", 1, 1))}, {"DELETE", ""}} {
		answer := func(path string) string {
			response := w.ask(danaHere, call.method, path, call.body)
			return fmt.Sprint(response.Code, response.Header(), response.Body)
		}
		missing := answer(projectCanvas(unknownID))
		if !strings.HasPrefix(missing, "404 ") {
			t.Errorf("%s of a missing canvas = %s, want 404", call.method, missing)
		}
		for _, path := range []string{projectCanvas(hiddenGroup), folderCanvas(limitedNotebook), folderCanvas(limitedProject), folderCanvas(unknownProject)} {
			if got := answer(path); got != missing {
				t.Errorf("%s %s = %s, want %s", call.method, path, got, missing)
			}
		}
	}

	// Tidying neither names nor moves what dana does not see.
	if body := strings.TrimSpace(w.must(danaHere, "DELETE", projectCanvas(plan), "").Body.String()); body != `{"editable":true,"places":[`+open+`]}` {
		t.Errorf("dana cleared %s", body)
	}
	w.wantCanvas(aliceHere, projectCanvas(plan), hidden)
	if got := w.storedPlaces(restjobs.ProjectCanvas(hiddenGroup)); got != "["+card(limitedProject, "", 5, 5)+"]" {
		t.Errorf("the hidden project holds %s", got)
	}
}

// To dana a folder in a project she does not see stands alone, and has the canvas of one that does. To alice the
// project's canvas is the one.
func TestCanvasOfAFolderInAHiddenProject(t *testing.T) {
	const alone = "alone-notes"
	w := newLeakWorld(t)
	w.addNotebooks(alone)
	hidden := w.group(aliceHere, leakMarker, limitedProject, openNotebook)
	w.limitKeeping([]string{alone, openNotebook, "widget"}, "alice")
	w.must(aliceHere, "PUT", projectCanvas(hidden), movedBody(card(openNotebook, "page:a.md", 5, 5)))
	answers := func(alias string) (all []string) {
		path := folderCanvas(alias)
		for _, call := range []struct{ method, body string }{
			{"GET", ""}, {"PUT", movedBody(card(alias, "page:a.md", 1, 1))}, {"PUT", restBody(card(alias, "page:a.md", 2, 2), card(alias, "page:b.md", 2, 2))}, {"GET", ""},
			{"PUT", movedBody(card(alias, "page:a.md", 3, 3), card("widget", "", 3, 3))}, {"PUT", movedBody(card(limitedProject, "", 3, 3))}, {"DELETE", ""}, {"GET", ""},
		} {
			response := w.ask(danaHere, call.method, path, call.body)
			all = append(all, strings.ReplaceAll(fmt.Sprint(call.method, " ", response.Code, response.Header(), response.Body), alias, "{folder}"))
		}
		return all
	}
	want, got := answers(alone), answers(openNotebook)
	if !slices.Equal(got, want) {
		t.Errorf("answers =\n  %q\n  want\n  %q", got, want)
	}
	if !strings.HasPrefix(want[1], "PUT 204") || !strings.HasPrefix(want[4], "PUT 404") || !strings.HasPrefix(want[5], "PUT 404") || strings.Count(want[3], "page:") != 2 {
		t.Errorf("answers of a folder that stands alone = %q", want)
	}
	w.wantCanvas(aliceHere, projectCanvas(hidden), card(openNotebook, "page:a.md", 5, 5))

	w.must(danaHere, "PUT", folderCanvas(openNotebook), movedBody(card(openNotebook, "", 1, 1)))
	for _, call := range []struct{ method, body string }{{"GET", ""}, {"PUT", movedBody(card(openNotebook, "", 2, 2))}, {"DELETE", ""}} {
		assertError(t, w.ask(aliceHere, call.method, folderCanvas(openNotebook), call.body), http.StatusNotFound, "not_found")
	}
	w.wantCanvas(danaHere, folderCanvas(openNotebook), card(openNotebook, "", 1, 1))
}

// Until something is limited every name is open. One that no folder has is no canvas, also when a hidden project holds it.
func TestACanvasNeedsAFolderThatIsThere(t *testing.T) {
	w := newLeakWorld(t)
	for _, call := range []struct{ method, body string }{{"GET", ""}, {"PUT", movedBody(card(unknownProject, "", 1, 1))}, {"DELETE", ""}} {
		assertError(t, w.ask(danaHere, call.method, folderCanvas(unknownProject), call.body), http.StatusNotFound, "not_found")
	}
	if got := w.storedPlaces(restjobs.FolderCanvas(unknownProject)); got != "null" {
		t.Errorf("stored %s", got)
	}
}

// mixed is a finished request in an open folder with a follow-up in the limited project, so only who may open both reads it.
func (w *leakWorld) mixed(person, alias string) string {
	w.t.Helper()
	var thread string
	if alias == openNotebook || alias == limitedNotebook {
		thread, _ = w.noteRun(person, alias, "Mixed")
		w.end(w.claimNote(alias), restjobs.StatusSucceeded, "open")
	} else {
		thread, _ = w.run(person, alias, "Mixed")
		w.finish(restjobs.StatusSucceeded, "open")
	}
	_, _, _, err := w.store.AdmitThreadJobAs(thread, w.key(), person, restjobs.Request{Repository: limitedProject, Task: leakMarker})
	w.check(err)
	return thread
}

// Someone may open a folder and still not read every request in it: one with a run in a limited project needs that too.
// Its card is left out like that of a request that does not exist.
func TestCanvasOfRequestsSomeoneCannotRead(t *testing.T) {
	w := newLeakWorld(t)
	private := w.mixed("alice", openNotebook)
	shared, _ := w.run("alice", "widget", "Shared")
	w.finish(restjobs.StatusSucceeded, "open")
	mixed := w.mixed("alice", "widget")
	id := w.group(aliceHere, "Plan", "widget", openNotebook)
	plan := projectCanvas(id)
	w.limit("alice")
	seen := card("widget", "request:"+shared, 1, 1)
	hidden := []string{card(openNotebook, "request:"+private, 1, 1), card("widget", "request:"+mixed, 1, 1), card("widget", "request:"+unknownID, 1, 1)}
	w.must(aliceHere, "PUT", plan, movedBody(append(hidden, seen, card(openNotebook, "request:"+shared, 1, 1))...))
	for caller, count := range map[leakCaller]int{aliceHere: 3, adminHere: 3, danaHere: 1} { // Not the one that is nowhere, nor in another folder.
		if body := w.must(caller, "GET", plan, "").Body.String(); strings.Count(body, "request:") != count || !strings.Contains(body, shared) {
			t.Errorf("%s sees %s, want %d requests", caller, body, count)
		}
	}
	w.wantCanvas(danaHere, plan, seen)
	// Moving one she cannot read says nothing and does nothing, and clearing leaves it where it is.
	all := w.storedPlaces(restjobs.ProjectCanvas(id))
	for _, item := range []string{private, unknownID} {
		for _, body := range []string{restBody(card(openNotebook, "request:"+item, 2, 2)), movedBody(card(openNotebook, "request:"+item, 2, 2))} {
			if response := w.ask(danaHere, "PUT", plan, body); response.Code != http.StatusNoContent || response.Body.Len() != 0 {
				t.Errorf("PUT = %d %s", response.Code, response.Body)
			}
		}
	}
	if got := w.storedPlaces(restjobs.ProjectCanvas(id)); got != all || strings.Contains(got, unknownID) {
		t.Errorf("stored =\n  %s\n  want what alice stored\n  %s", got, all)
	}
	if body := strings.TrimSpace(w.must(danaHere, "DELETE", plan, "").Body.String()); body != `{"editable":true,"places":[`+seen+`]}` {
		t.Errorf("dana cleared %s", body)
	}
	left := []string{card(openNotebook, "request:"+private, 1, 1), card("widget", "request:"+mixed, 1, 1)}
	w.wantCanvas(aliceHere, plan, left...)
}

// dana fills a notebook to its limit. A request of alice in it, which dana cannot read, neither takes a place from dana
// nor loses its own, whoever moves first.
func TestTheLimitTellsNothingOfRequestsSomeoneCannotRead(t *testing.T) {
	w := newLeakWorld(t)
	private := w.mixed("alice", openNotebook)
	w.limit("alice")
	path, hers := folderCanvas(openNotebook), card(openNotebook, "request:"+private, 1, 1)
	pages := func(from, to int) (cards []string) {
		for i := from; i < to; i++ {
			cards = append(cards, card(openNotebook, fmt.Sprintf("page:%04d.md", i), i, i))
		}
		return cards
	}
	fill := func() {
		for from := 0; from < 5000; from += restjobs.MaxCanvasChange {
			w.must(danaHere, "PUT", path, movedBody(pages(from, min(from+restjobs.MaxCanvasChange, 5000))...))
		}
	}
	w.must(aliceHere, "PUT", path, movedBody(hers))
	fill()
	w.wantCanvas(aliceHere, path, append(pages(0, 5000), hers)...)
	w.must(danaHere, "PUT", path, movedBody(pages(5000, 5001)...))
	w.wantCanvas(aliceHere, path, append(pages(1, 5001), hers)...)
	w.must(danaHere, "DELETE", path, "")
	fill()
	w.must(aliceHere, "PUT", path, movedBody(hers))
	w.wantCanvas(danaHere, path, pages(0, 5000)...)
	w.must(danaHere, "PUT", path, movedBody(pages(5000, 5001)...))
	w.wantCanvas(danaHere, path, pages(1, 5001)...)
	w.wantCanvas(aliceHere, path, append(pages(1, 5001), hers)...)
}

// bob loses the limited folder after his request passed the check and before it reads or changes the canvas.
func TestACanvasIsDecidedWithTheAccessOfTheMoment(t *testing.T) {
	for _, limited := range []bool{true, false} { // Whether the project's main folder is the one he loses.
		for method, body := range map[string]string{"GET": "", "PUT": movedBody(card(limitedNotebook, "page:mine.md", 9, 9)), "DELETE": ""} {
			t.Run(fmt.Sprint(method, limited), func(t *testing.T) {
				w := newLeakWorld(t)
				main, other := "widget", limitedNotebook
				if limited {
					main, other = other, main
				}
				id := w.group(bobHere, "Plan", main, other)
				open, secret := card("widget", "", 1, 1), card(limitedNotebook, "page:"+leakMarker+".md", 2, 2)
				w.store.late = func() {
					w.limit("alice")
					w.must(aliceHere, "PUT", projectCanvas(id), movedBody(open, secret))
				}
				response := w.ask(bobHere, method, projectCanvas(id), body)
				stored := w.storedPlaces(restjobs.ProjectCanvas(id))
				if limited || method == "PUT" {
					assertError(t, response, http.StatusNotFound, "not_found")
				} else if body := strings.TrimSpace(response.Body.String()); body != `{"editable":true,"places":[`+open+`]}` {
					t.Errorf("answer = %d %s, want only the open card", response.Code, body)
				}
				if want := "[" + open + "," + secret + "]"; stored != want && (limited || method != "DELETE" || stored != "["+secret+"]") {
					t.Errorf("stored = %s, want %s", stored, want)
				}
			})
		}
	}
}

func TestACanvasNeedsTheDashboardAndAStore(t *testing.T) {
	w := newLeakWorld(t)
	id := w.group(aliceHere, "Plan", "widget")
	calls := []struct{ method, body string }{{"GET", ""}, {"PUT", movedBody(card(openNotebook, "", 1, 1))}, {"DELETE", ""}}
	for _, path := range []string{projectCanvas(id), folderCanvas(openNotebook)} {
		for _, call := range calls {
			for _, person := range []string{"admin", "alice"} {
				assertError(t, w.ask(leakCaller{person, false}, call.method, path, call.body), http.StatusNotFound, "not_found")
			}
		}
	}
	w.store.failGroups.Store(true)
	for _, caller := range []leakCaller{aliceHere, adminHere} {
		for _, call := range calls {
			assertError(t, w.ask(caller, call.method, folderCanvas(openNotebook), call.body), http.StatusServiceUnavailable, "projects_unavailable")
		}
	}

	handler, _ := ticketHandler(t)
	memory := &leakWorld{t: t, handler: handler}
	for _, path := range []string{projectCanvas("one"), folderCanvas("widget")} {
		if body := strings.TrimSpace(memory.must(aliceHere, "GET", path, "").Body.String()); body != `{"editable":false,"places":[]}` {
			t.Errorf("without a store %s answers %s", path, body)
		}
		for _, call := range calls[1:] {
			assertError(t, memory.ask(aliceHere, call.method, path, call.body), http.StatusServiceUnavailable, "durable_store_required")
		}
	}
}

// streamServer serves the world over HTTP, as boardEventServer does.
func (w *leakWorld) streamServer() *httptest.Server {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
		switch user := r.Header.Get("X-Test-User"); user {
		case "":
			w.handler.ServeHTTP(response, r)
		case "admin":
			w.handler.ServeAsDashboardOperator(response, r)
		default:
			w.handler.ServeAsDashboardSubmitter(response, r, restserver.Principal{ID: user, Role: "submitter"})
		}
	}))
	w.t.Cleanup(server.Close)
	return server
}

func (s *boardStream) wantCanvas(kind, name string) {
	s.t.Helper()
	if got, want := s.next(), "event: canvas\ndata: {\""+kind+"\":\""+name+"\"}"; got != want {
		s.t.Fatalf("event = %q, want %q", got, want)
	}
}

// Who sees a card that moved hears that its canvas changed, and nobody else hears anything.
func TestCanvasEventsReachWhoSeesTheCard(t *testing.T) {
	w := newLeakWorld(t)
	private := w.mixed("alice", openNotebook)
	plan := w.group(aliceHere, "Plan", "widget", limitedNotebook)
	secret := w.group(aliceHere, leakMarker, limitedProject, openNotebook)
	w.limit("alice")
	server := w.streamServer()
	open := func(caller leakCaller) *boardStream {
		if caller.dashboard {
			return openReadyBoardStream(t, server, "X-Test-User", caller.id)
		}
		return openReadyBoardStream(t, server, "Authorization", "Bearer "+namedPrincipalToken(caller.id))
	}
	alice, otherTab, dana, admin := open(aliceHere), open(aliceHere), open(danaHere), open(adminHere)
	aliceToken, adminToken := open(leakCaller{"alice", false}), open(leakCaller{"admin", false})
	all := map[string]*boardStream{"alice": alice, "alice's other tab": otherTab, "dana": dana, "the admin": admin, "alice's token": aliceToken, "the admin's token": adminToken}
	members := []*boardStream{alice, otherTab, admin}
	everyone := append(slices.Clone(members), dana)
	change := func(what string, caller leakCaller, method, path, body, kind, name string, hears []*boardStream) {
		t.Helper()
		w.must(caller, method, path, body)
		for _, stream := range hears {
			stream.wantCanvas(kind, name)
		}
		time.Sleep(200 * time.Millisecond) // Four times the gap, so a wrong event had its time.
		for who, stream := range all {
			select {
			case block := <-stream.blocks:
				t.Fatalf("after %s, %s hears %q", what, who, block)
			default:
			}
		}
	}

	change("an open card moved", danaHere, "PUT", projectCanvas(plan), movedBody(card("widget", "", 1, 1)), "project", plan, everyone)
	change("a hidden card moved in a project dana sees", aliceHere, "PUT", projectCanvas(plan), movedBody(card(limitedNotebook, "", 1, 1)), "project", plan, members)
	change("both moved", aliceHere, "PUT", projectCanvas(plan), `{"moved":[`+card(limitedNotebook, "", 2, 2)+`],"rest":[`+card("widget", "page:a.md", 2, 2)+`]}`, "project", plan, everyone)
	change("nothing was stored", danaHere, "PUT", projectCanvas(plan), restBody(card("widget", "", 9, 9)), "", "", nil)
	change("a card of an open folder moved in a hidden project", aliceHere, "PUT", projectCanvas(secret), movedBody(card(openNotebook, "", 1, 1)), "project", secret, members)
	// To dana that folder stands alone. The others have its cards in the hidden project.
	change("dana moved a card where she sees it alone", danaHere, "PUT", folderCanvas(openNotebook), movedBody(card(openNotebook, "", 1, 1)), "folder", openNotebook, []*boardStream{dana})
	change("a request moved that dana cannot read", danaHere, "PUT", folderCanvas(openNotebook), movedBody(card(openNotebook, "request:"+private, 1, 1)), "", "", nil)
	change("dana cleared her cards", danaHere, "DELETE", projectCanvas(plan), "", "project", plan, everyone)
	change("dana cleared again", danaHere, "DELETE", projectCanvas(plan), "", "", "", nil)
	change("alice cleared hidden cards", aliceHere, "DELETE", projectCanvas(plan), "", "project", plan, members)
	w.must(aliceHere, "DELETE", groupsPath+"/"+secret, "")
	change("a folder that stands alone", aliceHere, "PUT", folderCanvas(openNotebook), movedBody(card(openNotebook, "", 3, 3)), "folder", openNotebook, everyone)
	change("a limited folder that stands alone", aliceHere, "PUT", folderCanvas(limitedProject), movedBody(card(limitedProject, "", 3, 3)), "folder", limitedProject, members)
}

func TestCanvasEventsMergeAndWaitForTheAccess(t *testing.T) {
	w := newLeakWorld(t)
	w.handler.threadEvents.gap = 400 * time.Millisecond
	plan := w.group(aliceHere, "Plan", limitedProject)
	server := w.streamServer()
	alice, bob := openReadyBoardStream(t, server, "X-Test-User", "alice"), openReadyBoardStream(t, server, "X-Test-User", "bob")
	move := func(x int) {
		w.must(aliceHere, "PUT", projectCanvas(plan), movedBody(card(limitedProject, "", x, x)))
	}
	both := []*boardStream{alice, bob}
	move(0)
	for _, stream := range both {
		stream.wantCanvas("project", plan)
	}
	for x := range 5 {
		move(x)
	}
	for _, stream := range both {
		stream.wantCanvas("project", plan)
		stream.silent(600 * time.Millisecond)
	}

	// While the projects cannot be read nothing is sent. By the time they can, bob may no longer see the change.
	move(6)
	for _, stream := range both {
		stream.wantCanvas("project", plan)
	}
	w.store.failGroupReads.Store(true)
	move(7)
	for _, stream := range both {
		stream.silent(600 * time.Millisecond)
	}
	w.limit("alice")
	w.store.failGroupReads.Store(false)
	alice.wantCanvas("project", plan)
	bob.silent(600 * time.Millisecond)
}
