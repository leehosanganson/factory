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
)

// threadLine is any line under "assets".
type threadLine struct {
	AssetID   string      `json:"asset_id"`
	Group     string      `json:"group"`
	Kind      string      `json:"kind"`
	Title     *string     `json:"title"`
	Project   string      `json:"project"`
	ID        string      `json:"id"`
	File      string      `json:"file"`
	Type      string      `json:"type"`
	Done      *bool       `json:"done"`
	By        *assetAdder `json:"by"`
	At        string      `json:"at"`
	Removable *bool       `json:"removable"`
	Number    int         `json:"number"`
	URL       string      `json:"url"`
	State     string      `json:"state"`
	JobID     string      `json:"job_id"`
	Files     int         `json:"files"`
}

func (line threadLine) shown() string {
	text := line.Kind
	if line.Title != nil && *line.Title != "" {
		text += ": " + *line.Title
	}
	if line.By != nil {
		text += " by " + line.By.Name
	}
	return text
}

func threadLines(t *testing.T, body []byte) []threadLine {
	t.Helper()
	var answer struct {
		Assets []json.RawMessage `json:"assets"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	if len(answer.Assets) == 0 && strings.Contains(string(body), `"assets"`) {
		t.Fatalf("an empty list is in the answer: %s", body)
	}
	lines := make([]threadLine, len(answer.Assets))
	for i, raw := range answer.Assets {
		decodeStrict(t, raw, &lines[i])
		if lines[i].At == "" || lines[i].Removable == nil || lines[i].Group != "changed" && lines[i].Group != "mentioned" {
			t.Errorf("line = %s", raw)
		}
	}
	return lines
}

func (w *leakWorld) wantLines(caller leakCaller, thread string, want ...string) []threadLine {
	w.t.Helper()
	lines := threadLines(w.t, w.must(caller, "GET", "/v1/threads/"+thread, "").Body.Bytes())
	got := make([]string, len(lines))
	for i, line := range lines {
		got[i] = line.shown()
	}
	if !slices.Equal(got, want) {
		w.t.Errorf("%s: assets = %q, want %q", caller, got, want)
	}
	return lines
}

func (w *leakWorld) wantStatus(caller leakCaller, method, path string, status int) *httptest.ResponseRecorder {
	w.t.Helper()
	response := w.ask(caller, method, path, "")
	if response.Code != status {
		w.t.Errorf("%s: %s %s = %d %s, want %d", caller, method, path, response.Code, response.Body, status)
	}
	return response
}

func (w *leakWorld) todo(person, project, task string) string {
	w.t.Helper()
	ticket, _, err := w.store.CreateTicketAs(w.key(), person, restjobs.Ticket{Repository: project, Task: task})
	w.check(err)
	return ticket.Thread.ID
}

var bobToken = leakCaller{"bob", false}

func TestTheAssetsOfATicket(t *testing.T) {
	w := newListWorld(t)
	id := w.todo("bob", "widget", "Plant the beds")
	readers := []leakCaller{bobHere, bobToken, danaHere, adminHere, {"admin", false}}
	for _, reader := range readers {
		w.wantLines(reader, id)
	}
	path := "/v1/threads/" + id + "/assets/"
	page, other := w.assetID(restjobs.AssetPage, openNotebook+"/plan.md"), w.todo("bob", "widget", "Order the soil")

	var added threadLine
	decodeStrict(t, w.must(bobHere, "PUT", path+strings.ToLower(page), "").Body.Bytes(), &added)
	if added.AssetID != page || added.shown() != "page: Plan the beds by "+w.handler.PersonName("bob") || added.Type != "decision" || added.Project != openNotebook || added.File != "plan.md" || *added.By != (assetAdder{"bob", w.handler.PersonName("bob"), "person"}) || !*added.Removable {
		t.Errorf("added = %+v", added)
	}
	w.must(adminHere, "PUT", path+w.assetID(restjobs.AssetTicket, other), "")
	// Adding it again, also by another person, changes nothing.
	var again threadLine
	decodeStrict(t, w.must(adminHere, "PUT", path+page, "").Body.Bytes(), &again)
	if again.At != added.At || *again.By != *added.By {
		t.Errorf("added again = %+v, want %+v", again, added)
	}
	admin := w.handler.PersonName("admin")
	want := []string{"ticket: Order the soil by " + admin, "page: Plan the beds by " + w.handler.PersonName("bob")}
	for _, reader := range readers {
		if lines := w.wantLines(reader, id, want...); reader != danaHere && (lines[0].ID != other || lines[0].Done == nil || *lines[0].Done) {
			t.Errorf("%s: ticket line = %+v", reader, lines[0])
		}
	}

	for range 2 {
		if response := w.wantStatus(bobHere, "DELETE", path+page, http.StatusNoContent); response.Body.Len() != 0 {
			t.Errorf("take-off answered %s", response.Body)
		}
	}
	w.wantLines(bobHere, id, want[0])
	if row := w.asset(bobHere, page); row.File != "plan.md" {
		t.Errorf("the page itself = %+v", row)
	}
	number, _ := assetNumber(page)
	w.check(w.store.LinkThreadAsset(t.Context(), id, restjobs.ThreadAsset{Number: number, Origin: restjobs.ThreadAssetRun, AddedBy: "pi", AddedByKind: "agent", AddedByName: "Pi"}))
	w.wantLines(bobHere, id, want[0])
	w.must(bobHere, "PUT", path+page, "")
	w.wantLines(bobHere, id, want[1], want[0])

	// As the other fields, also on a done ticket.
	w.must(bobHere, "POST", "/v1/threads/"+id+"/complete", "")
	w.must(bobHere, "DELETE", path+page, "")
	w.wantLines(danaHere, id, want[0])
}

func TestWhatARunPutsOnATicket(t *testing.T) {
	w := newListWorld(t)
	id := w.todo("bob", "widget", "Plant the beds")
	link := func(asset string, by restjobs.ThreadAsset) {
		t.Helper()
		by.Number, _ = assetNumber(asset)
		by.Origin, by.AddedByKind = restjobs.ThreadAssetRun, "agent"
		w.check(w.store.LinkThreadAsset(t.Context(), id, by))
	}
	link(w.assetID(restjobs.AssetTicket, id), restjobs.ThreadAsset{AddedBy: "pi"}) // The ticket itself is no asset of it.
	link(w.assetID(restjobs.AssetPage, openNotebook+"/gone.md"), restjobs.ThreadAsset{AddedBy: "pi"})
	w.wantLines(bobHere, id)
	page := w.assetID(restjobs.AssetPage, openNotebook+"/before.md")
	link(page, restjobs.ThreadAsset{AddedBy: "pi", AddedByName: "Pi"})
	link(w.assetID(restjobs.AssetCode, "widget"), restjobs.ThreadAsset{})
	w.wantLines(bobHere, id, "code: widget")
	// The page got the name that the notebook lists now.
	ref := func(file string) restjobs.AssetRef {
		return restjobs.AssetRef{Kind: restjobs.AssetPage, Ref: openNotebook + "/" + file}
	}
	w.check(w.store.MoveAssets(t.Context(), []restjobs.AssetMove{{From: ref("before.md"), To: ref("plan.md")}}))
	lines := w.wantLines(bobHere, id, "code: widget", "page: Plan the beds by Pi")
	if lines[1].AssetID != page || *lines[1].By != (assetAdder{"pi", "Pi", "agent"}) || !*lines[1].Removable {
		t.Errorf("line = %+v", lines[1])
	}
	// A page that is gone can still be taken off, but not added.
	gone := "/v1/threads/" + id + "/assets/" + w.assetID(restjobs.AssetPage, openNotebook+"/gone.md")
	w.wantStatus(bobHere, "PUT", gone, http.StatusNotFound)
	w.wantStatus(bobHere, "DELETE", gone, http.StatusNoContent)
}

func TestATicketShowsAtMostAHundredAssets(t *testing.T) {
	w := newListWorld(t)
	id := w.todo("bob", "widget", "Plant the beds")
	link := func(asset string) {
		t.Helper()
		number, _ := assetNumber(asset)
		w.check(w.store.LinkThreadAsset(t.Context(), id, restjobs.ThreadAsset{Number: number, Origin: restjobs.ThreadAssetRun, AddedByKind: "agent"}))
	}
	hidden := w.todo("alice", limitedProject, leakMarker)
	w.limit("alice")
	for i := range maxThreadAssets + 5 {
		link(w.assetID(restjobs.AssetTicket, w.todo("bob", "widget", fmt.Sprintf("Bed %d", i))))
	}
	// Assets that the reader may not open do not take a place, which would show that they are there.
	for i := range maxThreadAssets + 1 {
		link(w.assetID(restjobs.AssetPage, fmt.Sprintf("%s/%d.md", limitedNotebook, i)))
	}
	link(w.assetID(restjobs.AssetTicket, hidden))
	lines := threadLines(t, w.must(bobHere, "GET", "/v1/threads/"+id, "").Body.Bytes())
	if len(lines) != maxThreadAssets || *lines[0].Title != "Bed 104" || *lines[99].Title != "Bed 5" {
		t.Fatalf("%d lines, from %q to %q", len(lines), lines[0].shown(), lines[len(lines)-1].shown())
	}
}

func TestAReaderSeesOnlyTheAssetsTheyMayOpen(t *testing.T) {
	w := newListWorld(t)
	id := w.todo("alice", "widget", "Plant the beds")
	path := "/v1/threads/" + id + "/assets/"
	hidden := w.assetID(restjobs.AssetTicket, w.todo("alice", limitedProject, leakMarker))
	w.limit("alice")
	schedules := w.created(bobToken, "/v1/schedules", `{"repository":"widget","task":"Water","cron":"0 9 * * 1","assignee":{"kind":"person","owner":"dana"}}`)
	schedule := w.assetID(restjobs.AssetSchedule, schedules)
	unknown := w.wantStatus(bobHere, "PUT", path+"A-999999", http.StatusNotFound).Body.String()
	w.must(aliceHere, "PUT", path+hidden, "")
	w.must(adminHere, "PUT", path+schedule, "") // The dashboard shows schedules only to an administrator.
	w.must(aliceHere, "PUT", "/v1/threads/"+id+"/owner", `{"owner":"bob"}`)

	w.wantLines(aliceHere, id, "ticket: "+leakMarker+" by "+w.handler.PersonName("alice"))
	for _, caller := range []leakCaller{bobHere, danaHere} {
		w.wantLines(caller, id)
	}
	for _, caller := range []leakCaller{bobHere, danaHere} {
		for _, asset := range []string{hidden, schedule, "A-999999"} {
			for _, method := range []string{"PUT", "DELETE"} {
				if got := w.wantStatus(caller, method, path+asset, http.StatusNotFound).Body.String(); got != unknown {
					t.Errorf("%s: %s %s = %s, want %s", caller, method, asset, got, unknown)
				}
			}
		}
	}
	// A teammate reads the ticket and changes nothing.
	page := w.assetID(restjobs.AssetPage, openNotebook+"/plan.md")
	w.wantStatus(danaHere, "PUT", path+page, http.StatusNotFound)
	w.wantStatus(bobHere, "PUT", path+page, http.StatusOK)
	w.wantStatus(danaHere, "DELETE", path+page, http.StatusNotFound)
	w.wantLines(danaHere, id, "page: Plan the beds by "+w.handler.PersonName("bob"))
}

func TestRefusedAssetChanges(t *testing.T) {
	w := newListWorld(t)
	id := w.todo("bob", "widget", "Plant the beds")
	self := w.assetID(restjobs.AssetTicket, id)
	path := "/v1/threads/" + id + "/assets/"
	for _, method := range []string{"PUT", "DELETE"} {
		for _, asset := range []string{"A-0", "142", "A-1x", "pull_request", "download", self} {
			assertError(t, w.ask(bobHere, method, path+asset, ""), http.StatusBadRequest, "invalid_request")
		}
		assertError(t, w.ask(bobHere, method, path+w.assetID(restjobs.AssetCode, "widget"), "{}"), http.StatusBadRequest, "invalid_request")
		assertError(t, w.ask(danaHere, method, path+self, ""), http.StatusNotFound, "not_found")
		assertError(t, w.ask(bobHere, method, "/v1/threads/"+unknownID+"/assets/"+self, ""), http.StatusNotFound, "not_found")
	}
	w.wantLines(bobHere, id)
}

func TestAConnectedAgentAddsAnAsset(t *testing.T) {
	w := newListWorld(t)
	id := w.todo("alice", "widget", "Plant the beds")
	path := "/v1/threads/" + id + "/assets/" + w.assetID(restjobs.AssetPage, openNotebook+"/plan.md")
	response := w.asAgent(aliceHere, "PUT", path, "")
	var line threadLine
	decodeStrict(t, response.Body.Bytes(), &line)
	if response.Code != http.StatusOK || line.By == nil || line.By.ID != "" || line.By.Name == "" || line.By.Kind != "agent" {
		t.Fatalf("agent's line = %d %s", response.Code, response.Body)
	}
	w.wantLines(aliceHere, id, "page: Plan the beds by "+line.By.Name)
	if response := w.asAgent(aliceHere, "DELETE", path, ""); response.Code != http.StatusNoContent {
		t.Fatalf("agent's take-off = %d %s", response.Code, response.Body)
	}
	w.wantLines(aliceHere, id)
}

func TestThePullRequestIsAnAssetWhereItIsShown(t *testing.T) {
	f := newGitHubMergeFixture(t)
	lines := func(serve func(http.ResponseWriter, *http.Request)) []threadLine {
		t.Helper()
		response := httptest.NewRecorder()
		serve(response, httptest.NewRequest(http.MethodGet, "/v1/threads/"+f.threadID, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("ticket = %d %s", response.Code, response.Body)
		}
		return threadLines(t, response.Body.Bytes())
	}
	submitter := func(w http.ResponseWriter, r *http.Request) { f.handler.ServeAsDashboardSubmitter(w, r, alice) }
	holder := func(w http.ResponseWriter, r *http.Request) { f.handler.ServeAsDashboardSubmitter(w, r, bob) }
	teammate := func(w http.ResponseWriter, r *http.Request) { f.handler.ServeAsDashboardSubmitter(w, r, mallory) }
	token := func(w http.ResponseWriter, r *http.Request) { f.handler.serveHTTP(w, r, &alice) }
	ownerToken := func(w http.ResponseWriter, r *http.Request) { f.handler.serveHTTP(w, r, &bob) }
	want := func(name string, got []threadLine, state string) {
		t.Helper()
		if len(got) != 1 || got[0].Kind != "pull_request" || got[0].Number != 21 || got[0].URL != teammateLink || got[0].State != state || got[0].Title == nil || *got[0].Removable {
			t.Errorf("%s sees %+v, want the pull request with state %q", name, got, state)
		}
	}
	want("the submitter", lines(submitter), "open")
	want("the owner", lines(holder), "open")
	want("an admin who may approve", lines(f.handler.ServeAsDashboardOperator), "open")
	// A teammate sees the link without its review, and a token has no review either.
	want("a teammate", lines(teammate), "")
	want("a token", lines(token), "")
	want("a token of the owner", lines(ownerToken), "")

	if response := f.merge(t, alice, true); response.Code != http.StatusOK {
		t.Fatalf("merge = %d %s", response.Code, response.Body)
	}
	want("the submitter after the merge", lines(submitter), "merged")
	// The redacted run of an admin who has nothing to approve names no pull request.
	if got := lines(f.handler.ServeAsDashboardOperator); len(got) != 0 {
		t.Errorf("an admin sees %+v after the merge", got)
	}
}

func TestTheDownloadIsAnAssetWithoutAPullRequest(t *testing.T) {
	w := newLeakWorld(t)
	w.limit("alice")
	id, job := w.run("bob", "widget", "Plant the beds")
	finish := func(files ...string) {
		t.Helper()
		claim, err := w.store.ClaimNextAttempt()
		w.check(err)
		var evidence restjobs.VerificationEvidence
		content := map[string][]byte{}
		for _, file := range files {
			evidence.Changes, content[file] = append(evidence.Changes, restjobs.ChangedFile{Path: file, Added: 1}), []byte("bed")
		}
		w.check(w.store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence))
		w.check(w.store.FinishAttempt(claim.Attempt, restjobs.StatusSucceeded))
		if len(files) > 0 {
			w.check(w.handler.downloads.save(t.Context(), claim.Job.ID, testChangeFilesZip(t, content)))
		}
	}
	w.wantLines(bobHere, id)
	finish("a.txt", "b.txt")
	want := func(job string, files int) {
		t.Helper()
		for _, caller := range []leakCaller{bobHere, bobToken} {
			if lines := w.wantLines(caller, id, "download"); len(lines) == 1 && (lines[0].JobID != job || lines[0].Files != files || lines[0].Title != nil) {
				t.Errorf("%s: download = %+v, want %d files of %s", caller, lines[0], files, job)
			}
		}
	}
	want(job, 2)
	for _, caller := range []leakCaller{danaHere, adminHere, {"admin", false}} { // They have no download.
		w.wantLines(caller, id)
	}
	// A later run that changed nothing keeps it, and one with a pull request replaces it.
	again := func() string {
		t.Helper()
		_, added, _, err := w.store.AdmitThreadJobAs(id, w.key(), "bob", restjobs.Request{Repository: "widget", Task: "More"})
		w.check(err)
		return added.ID
	}
	again()
	want(job, 2)
	finish()
	want(job, 2)
	latest := again()
	finish("c.txt")
	want(latest, 1)
	again()
	w.finish(restjobs.StatusSucceeded, "open")
	w.wantLines(bobHere, id, "pull_request")
}

func TestMentionedAssets(t *testing.T)         { testMentionedAssets(t) }
func TestPostgresMentionedAssets(t *testing.T) { testMentionedAssets(t) }

func testMentionedAssets(t *testing.T) {
	w := newListWorld(t)
	hidden := w.assetID(restjobs.AssetTicket, w.todo("alice", limitedProject, leakMarker))
	w.limit("alice")
	page := w.assetID(restjobs.AssetPage, openNotebook+"/plan.md")
	code := w.assetID(restjobs.AssetCode, "widget")
	link := func(id string) string { return "[plan](#asset/" + id + ")" }
	id := w.todo("alice", "widget", "Garden\n"+link(page))
	path := "/v1/threads/" + id + "/assets/"
	var added threadLine
	decodeStrict(t, w.must(aliceHere, "PUT", path+page, "").Body.Bytes(), &added)
	if added.Group != "mentioned" || added.Removable == nil || *added.Removable {
		t.Fatalf("PUT: %+v", added)
	}
	lines := w.wantLines(aliceHere, id, "page: Plan the beds by Alice")
	if len(lines) != 1 || lines[0].Group != "mentioned" || *lines[0].Removable {
		t.Fatalf("manual plus description: %+v", lines)
	}
	w.wantStatus(aliceHere, "DELETE", path+page, http.StatusNoContent)
	w.wantLines(aliceHere, id, "page: Plan the beds by Alice")
	comment, err := w.store.AddComment(t.Context(), restjobs.Comment{ThreadID: id, Author: "bob", Body: link(hidden) + " " + link(page) + " " + link(code) + " " + link("A-999999") + " " + link(w.assetID(restjobs.AssetTicket, id)), Key: w.key()})
	w.check(err)
	lines = w.wantLines(danaHere, id, "code: widget by Bob", "page: Plan the beds by Bob")
	if len(lines) != 2 || lines[1].At != comment.CreatedAt.Format(time.RFC3339Nano) || *lines[1].Removable {
		t.Fatalf("latest text: %+v", lines)
	}
	number, _ := assetNumber(page)
	w.check(w.store.LinkThreadAsset(t.Context(), id, restjobs.ThreadAsset{Number: number, Origin: restjobs.ThreadAssetRun, AddedBy: "pi", AddedByKind: "agent", AddedByName: "Pi", JobID: "a"}))
	// A removed stored link stays off. A person may restore it before another run changes it.
	w.wantLines(danaHere, id, "code: widget by Bob", "page: Plan the beds by Bob")
	w.must(aliceHere, "PUT", path+page, "")
	w.check(w.store.LinkThreadAsset(t.Context(), id, restjobs.ThreadAsset{Number: number, Origin: restjobs.ThreadAssetRun, AddedBy: "pi", AddedByKind: "agent", AddedByName: "Pi", JobID: "b"}))
	lines = w.wantLines(aliceHere, id, "page: Plan the beds by Pi", "code: widget by Bob", "ticket: "+leakMarker+" by Bob")
	if len(lines) != 3 || lines[0].Group != "changed" || lines[1].Group != "mentioned" {
		t.Fatalf("groups: %+v", lines)
	}
}

func TestTextLinksFollowVisibleEntries(t *testing.T) {
	const link = "[A](#asset/A-12)"
	for _, body := range []string{"", "edited", "`" + link + "`", "```go\n" + link + "\n```", "~~~\n" + link + "\n~~~", "```\n````\n" + link + "\n```"} {
		if got := ticketMentions([]restjobs.ThreadEntry{{Body: body}}, 0); len(got) != 0 {
			t.Errorf("%q: %+v", body, got)
		}
	}
	// The dashboard shows these as links, too.
	for _, body := range []string{"- one\n    - " + link, "\t" + link, "- one\n    ```\n" + link} {
		if got := ticketMentions([]restjobs.ThreadEntry{{Body: body}}, 0); len(got) != 1 {
			t.Errorf("%q: %+v", body, got)
		}
	}
	before := []restjobs.ThreadEntry{{Body: link}}
	if got := ticketMentions(before, 0); len(got) != 1 {
		t.Fatal(got)
	}
	if got := ticketMentions(before[:0], 0); len(got) != 0 {
		t.Fatal(got)
	}
	snapshot := restjobs.ThreadSnapshot{Thread: restjobs.Thread{Submitter: "alice"}, Jobs: []restjobs.Snapshot{{ID: "one", Submitter: "alice", Status: restjobs.StatusFailed, Verification: &restjobs.VerificationEvidence{Reply: link}}, {ID: "two", Request: restjobs.Request{Task: "[follow](#asset/A-9)"}}}}
	replies := []restjobs.ThreadReply{{State: restjobs.ReplyDone, Text: "[reply](#asset/A-8)"}}
	for _, who := range []string{"alice", "bob"} {
		links := ticketMentions(timeline(snapshot, nil, replies, who), 0)
		if (links["A-12"].Number == 12) != (who == "alice") || links["A-9"].Number != 9 || links["A-8"].Number != 8 {
			t.Errorf("%s sees %v", who, links)
		}
	}
	var body strings.Builder
	for n := 1; n <= 500; n++ {
		fmt.Fprintf(&body, "[x](#asset/A-%d)", n)
	}
	if got := ticketMentions([]restjobs.ThreadEntry{{Body: body.String()}}, 0); len(got) != 200 {
		t.Fatalf("%d links", len(got))
	}
}
