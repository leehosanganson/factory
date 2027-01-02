package restapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// watchedNotes counts what reaches the notes, and changes them at a chosen moment.
type watchedNotes struct {
	restjobs.NoteStore
	lists, saves atomic.Int32
	// slow runs while the pages of a notebook are listed, and late just before a page is made, once each.
	slow func()
	late func(notebook, path, text string)
	// lose makes a page and then reports a failure, once. unread is a page that cannot be read now, and down a database
	// that cannot be reached.
	lose, down bool
	unread     string
}

func (w *leakWorld) watchNotes() *watchedNotes {
	notes := &watchedNotes{NoteStore: w.handler.notes}
	w.handler.keepNotebooksIn(notes)
	return notes
}

func (n *watchedNotes) ListNotes(ctx context.Context, notebook string) ([]restjobs.Note, error) {
	n.lists.Add(1)
	if slow := n.slow; slow != nil {
		n.slow = nil
		slow()
	}
	if n.down {
		return nil, errors.New("the database is away")
	}
	return n.NoteStore.ListNotes(ctx, notebook)
}

func (n *watchedNotes) ReadNote(ctx context.Context, notebook, path string) (restjobs.Note, string, error) {
	if n.unread != "" && notebook+"/"+path == n.unread {
		return restjobs.Note{}, "", errors.New("busy")
	}
	return n.NoteStore.ReadNote(ctx, notebook, path)
}

func (n *watchedNotes) CreateNote(ctx context.Context, notebook, path, text string, change restjobs.NoteChange) (restjobs.Note, error) {
	if late := n.late; late != nil {
		n.late = nil
		late(notebook, path, text)
	}
	note, err := n.NoteStore.CreateNote(ctx, notebook, path, text, change)
	if err == nil {
		n.saves.Add(1)
		if n.lose {
			n.lose, err = false, errors.New("the answer is lost")
		}
	}
	return note, err
}

func (w *leakWorld) notebookNames() (names []string) {
	w.t.Helper()
	homes, err := w.handler.notes.NotebookHomes(w.t.Context())
	w.check(err)
	for _, home := range homes {
		names = append(names, home.Notebook)
	}
	return names
}

// texts are the pages of the two notebooks, by notebook and path.
func (n *watchedNotes) texts(t *testing.T) map[string]string {
	t.Helper()
	notes, _, err := n.ScanNotes(t.Context(), []string{limitedNotebook, openNotebook}, math.MaxInt64)
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{}
	for _, note := range notes {
		texts[note.Notebook+"/"+note.Path] = *note.Text
	}
	return texts
}

// earlier is a decision as a call on another day kept it.
func earlier(text string) string {
	return regexp.MustCompile(`Kept on [0-9-]+ by`).ReplaceAllString(text, "Kept on 2026-12-01 by")
}

// add makes a page that the counts leave out.
func (n *watchedNotes) add(t *testing.T, notebook, path, text string) {
	t.Helper()
	if _, err := n.NoteStore.CreateNote(t.Context(), notebook, path, text, restjobs.NoteChange{Actor: projectsfolder.ActorYou}); err != nil {
		t.Error(err)
	}
}

// rememberer is one person's connected agent in one project.
type rememberer struct {
	t       *testing.T
	h       *Handler
	project string
	person  restserver.Principal
	agent   ActingAgent
}

func (r rememberer) caller() (restserver.Principal, ActingAgent, error) {
	return r.person, r.agent, nil
}

func (r rememberer) send(d Decision) (string, bool) {
	r.t.Helper()
	text, kept, err := r.h.Remember(r.t.Context(), r.caller, d)
	if err != nil {
		r.t.Fatal(err)
	}
	return text, kept
}

func (r rememberer) keep(title, text, replaces string) string {
	r.t.Helper()
	answer, kept := r.send(Decision{Title: title, Text: text, Replaces: replaces})
	want := `^Kept as (A-\d+) in Garden Club\.$`
	if replaces != "" {
		want = `^Kept as (A-\d+) in Garden Club\. It replaces ` + replaces + `\.$`
	}
	id := regexp.MustCompile(want).FindStringSubmatch(answer)
	if !kept || id == nil {
		r.t.Fatalf("%q: %s", title, answer)
	}
	return id[1]
}

func (r rememberer) refused(d Decision, want ...string) string {
	r.t.Helper()
	answer, kept := r.send(d)
	for _, part := range want {
		if kept || !strings.Contains(answer, part) {
			r.t.Errorf("%.80q replaces %q: %s, want %s", d.Title, d.Replaces, answer, part)
		}
	}
	return answer
}

func (r rememberer) memory(request MemoryRequest) string {
	r.t.Helper()
	text, err := r.h.AgentMemory(r.t.Context(), r.person, r.agent, request)
	if err != nil {
		r.t.Fatal(err)
	}
	return text
}

func memoryAgent(t *testing.T, h *Handler, project, person string) rememberer {
	role := "submitter"
	if person == "admin" {
		role = "operator"
	}
	return rememberer{t, h, project, restserver.Principal{ID: person, Role: role}, ActingAgent{ID: "bot-" + person, Name: "Release bot", ReadOnly: true, MemoryOnly: true, Project: project}}
}

// checkRemember is what remember does in every kind of notebook. incoming lists the decisions that the API shows as replacing one.
func checkRemember(t *testing.T, r rememberer, search bool, incoming func(id string) string) {
	first := r.keep("Releases go out on Monday", "Everyone is at work then.", "")
	page := r.memory(MemoryRequest{ID: first})
	today := time.Now().UTC().Format(time.DateOnly)
	for _, want := range []string{"type: decision", "# Releases go out on Monday\n", "Everyone is at work then.", "Kept on " + today + " by Release bot, for "} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q: %s", want, page)
		}
	}
	if again := r.keep("  Releases go out on Monday ", "Everyone is at work then.\r\n", ""); again != first {
		t.Errorf("the same call made %s beside %s", again, first)
	}
	r.refused(Decision{Title: "releases go out, on MONDAY!", Text: "Another reason."}, "Not kept. "+first+" already says this.", `"replaces": "`+first+`"`)

	second := r.keep("Releases go out on Friday", "The office moved.", first)
	if again := r.keep("Releases go out on Friday", "The office moved.", first); again != second {
		t.Errorf("the same call made %s beside %s", again, second)
	}
	if old := r.memory(MemoryRequest{ID: first}); !strings.HasSuffix(old, strings.SplitN(page, "\n", 2)[1]) || !strings.Contains(old, "Replaced by "+second+".") {
		t.Errorf("the old page: %s", old)
	}
	if text := r.memory(MemoryRequest{ID: second}); !strings.Contains(text, "Replaces ["+first+"](#asset/"+first+")") || strings.Contains(text, "Replaced by") {
		t.Errorf("the new page: %s", text)
	}
	if text := r.memory(MemoryRequest{}); strings.Contains(text, "on Monday") || !strings.Contains(text, "Releases go out on Friday") {
		t.Errorf("overview: %s", text)
	}
	if search {
		if text := r.memory(MemoryRequest{Query: "monday"}); !strings.Contains(text, "decision, replaced by "+second+" Releases go out on Monday") {
			t.Errorf("search: %s", text)
		}
	}
	if text := incoming(first); !strings.Contains(text, `"`+second+`"`) {
		t.Errorf("the API names as its replacement: %s", text)
	}

	r.refused(Decision{Title: "Releases go out daily", Text: "Faster.", Replaces: first}, "Not kept. "+second+" has already replaced "+first, `"replaces": "`+second+`"`)
	r.refused(Decision{Title: "Releases go out on Monday", Text: "Everyone is at work then."}, "Not kept. "+first+" said this, and "+second+" has replaced it.")
	third := r.keep("Releases go out on Monday", "The office moved back.", second)
	if third == first || third == second {
		t.Error("going back to an old decision made no page")
	}
	// The same title stays possible for a better reason.
	r.keep("Releases go out on Monday", "The office moved back, for good.", third)
}

func TestSQLiteRememberInNotes(t *testing.T) {
	w := newLeakWorld(t)
	notes := w.watchNotes()
	checkRemember(t, memoryAgent(t, w.handler, w.group(bobHere, "Garden Club", openNotebook), "bob"), true, func(id string) string {
		var found []string
		for name, content := range notes.texts(t) {
			restjobs.VisitAssetLinks(projectsfolder.PageBody(content), func(n int64) bool {
				if assetID(n) == id {
					found = append(found, `"`+w.assetID(restjobs.AssetPage, strings.Replace(name, "/pages/", "/", 1))+`"`)
				}
				return true
			})
		}
		return strings.Join(found, " ")
	})
}

func TestPostgresRememberInDatabase(t *testing.T) {
	s := newNoteServer(t)
	s.ask("GET", planPages, "") // Names the admin.
	var group projectGroupView
	s.check(json.Unmarshal(s.ask("POST", groupsPath, `{"name":"Garden Club","folder":"plan"}`).Body.Bytes(), &group))
	checkRemember(t, memoryAgent(t, s.handler, group.ID, "admin"), true, func(id string) string {
		// A notebook of the database does not list incoming links yet, but the title names the old decision.
		var list assetList
		s.check(json.Unmarshal([]byte(s.want(200, "", "GET", "/v1/assets?project=plan", "")), &list))
		var found []string
		for _, row := range list.Assets {
			if strings.HasSuffix(row.Title, "(replaces "+id+")") {
				found = append(found, `"`+row.AssetID+`"`)
			}
		}
		return strings.Join(found, " ")
	})
}

func TestSQLiteRememberRefusals(t *testing.T)   { testRememberRefusals(t) }
func TestPostgresRememberRefusals(t *testing.T) { testRememberRefusals(t) }
func testRememberRefusals(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(bobHere, "Garden Club", openNotebook, limitedNotebook)
	w.group(bobHere, "Elsewhere", "widget")
	decision := func(title string) string { return projectsfolder.PageHead("decision") + "# " + title + "\n\nWhy.\n" }
	notes := w.watchNotes()
	for name, text := range map[string]string{
		openNotebook + "/open.md":     decision("Open choice"),
		openNotebook + "/plain.md":    "# Shopping\n\nApples.\n",
		limitedNotebook + "/hide.md":  decision(leakMarker),
		limitedNotebook + "/hide2.md": decision("Newer " + leakMarker + " (replaces " + w.assetID(restjobs.AssetPage, openNotebook+"/open.md") + ")"),
	} {
		notebook, file, _ := strings.Cut(name, "/")
		notes.add(t, notebook, "pages/"+file, text)
	}
	w.limit("alice")
	open := w.assetID(restjobs.AssetPage, openNotebook+"/open.md")
	hidden := w.assetID(restjobs.AssetPage, limitedNotebook+"/hide.md")
	deleted := w.assetID(restjobs.AssetPage, openNotebook+"/deleted.md")
	bob := memoryAgent(t, w.handler, project, "bob")
	before := notes.texts(t)

	missing := bob.refused(Decision{Title: "New", Text: "Why.", Replaces: "A-999999"}, "Not found. Nothing was kept.")
	for name, id := range map[string]string{"hidden": hidden, "deleted": deleted, "no decision": w.assetID(restjobs.AssetPage, openNotebook+"/plain.md"), "malformed": "the old one"} {
		if got := bob.refused(Decision{Title: "New", Text: "Why.", Replaces: id}); got != missing {
			t.Errorf("%s: %s", name, got)
		}
	}
	secret := strings.Join([]string{"ghp_", "h1KsYv9BcM6GHu3jPe5TzRk2nQ7VxAb4Ww89"}, "")
	var logged bytes.Buffer
	was := log.Writer()
	log.SetOutput(&logged)
	for _, d := range []Decision{{Title: "Deploy key", Text: "Use " + secret}, {Title: "Use " + secret, Text: "Why."}} {
		if text := bob.refused(d, "Not kept.", "password or key", "token"); strings.Contains(text, secret) {
			t.Error("the answer repeats the secret")
		}
	}
	log.SetOutput(was)
	if strings.Contains(logged.String(), secret) {
		t.Error("the log has the secret")
	}

	bob.refused(Decision{Title: "Long", Text: strings.Repeat("木", 2001)}, "2,000 characters", "ordinary page")
	bob.refused(Decision{Title: "Empty", Text: " \n"}, "Not kept.")
	for _, title := range []string{"", "Two\nlines", strings.Repeat("a", 201)} {
		bob.refused(Decision{Title: title, Text: "Why."}, "Not kept. The title")
	}
	bob.refused(Decision{Title: "New (replaces " + open + ")", Text: "Why."}, `"replaces"`)
	bob.refused(Decision{Title: "New", Text: "Why.", Project: "another"}, "Not kept.")
	reader := bob
	reader.agent.MemoryOnly = false
	reader.refused(Decision{Title: "New", Text: "Why."}, "This agent may only read.")
	if after := notes.texts(t); !maps.Equal(after, before) || notes.saves.Load() > 0 {
		t.Errorf("a refused call changed the notes: %q", after)
	}

	// A hidden decision with the same title, or one that replaces the open one, does not show.
	bob.keep(leakMarker, strings.Repeat("木", 2000), "")
	bob.keep("Newer choice", "Why.", open)
	writer := bob
	writer.agent = ActingAgent{ID: "writer", Name: "Writer"}
	if text, kept := writer.send(Decision{Project: project, Title: "From a write key", Text: "Why."}); !kept {
		t.Error(text)
	}

	notes.down = true
	bob.refused(Decision{Title: "Blind", Text: "Why."}, "Not kept.", "cannot be read now")
}

func TestSQLiteRememberAtOnce(t *testing.T)   { testRememberAtOnce(t) }
func TestPostgresRememberAtOnce(t *testing.T) { testRememberAtOnce(t) }
func testRememberAtOnce(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(bobHere, "Garden Club", openNotebook)
	notes := w.watchNotes()
	bob, alice := memoryAgent(t, w.handler, project, "bob"), memoryAgent(t, w.handler, project, "alice")
	old := bob.keep("Blue", "Calm.", "")
	both := func(a, b Decision) (kept, refused []string) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for agent, d := range map[*rememberer]Decision{&bob: a, &alice: b} {
			wg.Go(func() {
				text, ok, err := w.handler.Remember(t.Context(), agent.caller, d)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					t.Error(err)
				} else if ok {
					kept = append(kept, text)
				} else {
					refused = append(refused, text)
				}
			})
		}
		wg.Wait()
		return kept, refused
	}
	kept, refused := both(Decision{Title: "Green", Text: "Fresh.", Replaces: old}, Decision{Title: "Red", Text: "Warm.", Replaces: old})
	if len(kept) != 1 || len(refused) != 1 || !strings.Contains(refused[0], "has already replaced "+old) || !strings.Contains(kept[0], strings.Fields(refused[0])[2]+" in") {
		t.Errorf("kept %q, refused %q", kept, refused)
	}
	same := Decision{Title: "Paint twice", Text: "It lasts."}
	kept, refused = both(same, same)
	if len(refused) > 0 || len(kept) != 2 || kept[0] != kept[1] {
		t.Errorf("kept %q, refused %q", kept, refused)
	}
	if saves := notes.saves.Load(); saves != 3 {
		t.Errorf("%d pages", saves)
	}
}

func TestSQLiteRememberLostAnswer(t *testing.T)   { testRememberLostAnswer(t) }
func TestPostgresRememberLostAnswer(t *testing.T) { testRememberLostAnswer(t) }
func testRememberLostAnswer(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(bobHere, "Garden Club", openNotebook)
	notes := w.watchNotes()
	notes.lose = true
	bob := memoryAgent(t, w.handler, project, "bob")
	if text, kept, err := w.handler.Remember(t.Context(), bob.caller, Decision{Title: "Blue", Text: "Calm."}); err == nil || kept {
		t.Fatalf("%s %v", text, kept)
	}
	bob.keep("Blue", "Calm.", "")
	if saves := notes.saves.Load(); saves != 1 {
		t.Errorf("%d pages", saves)
	}
	// The same page appears between the list and the save.
	notes.late = func(notebook, path, text string) { notes.add(t, notebook, path, earlier(text)) }
	bob.keep("Green", "Fresh.", "")
	// So does another page under the same file name.
	notes.late = func(notebook, path, _ string) { notes.add(t, notebook, path, "# Shopping\n\nApples.\n") }
	bob.keep("Red", "Warm.", "")
	if saves, pages := notes.saves.Load(), notes.texts(t); saves != 2 || len(pages) != 4 {
		t.Errorf("%d saves, pages %q", saves, pages)
	}
}

func TestSQLiteRememberWithoutNotebook(t *testing.T)   { testRememberWithoutNotebook(t) }
func TestPostgresRememberWithoutNotebook(t *testing.T) { testRememberWithoutNotebook(t) }
func testRememberWithoutNotebook(t *testing.T) {
	w := newLeakWorld(t)
	notes := w.watchNotes()
	before := w.notebookNames()
	code, empty := w.group(bobHere, "Garden Club", "widget"), w.group(bobHere, "Empty Club")
	for _, project := range []string{code, empty} {
		bob := memoryAgent(t, w.handler, project, "bob")
		if text := bob.refused(Decision{Title: "Blue", Text: "Calm."}); text != "Not kept. This project has no notebook to keep it in." {
			t.Error(text)
		}
	}
	if saves, homes := notes.saves.Load(), w.notebookNames(); saves > 0 || !slices.Equal(homes, before) {
		t.Errorf("%d pages made, notebooks %q", saves, homes)
	}
}

// decisionTraps have text that would act on a page, and the same text as it is kept.
var decisionTraps = []struct{ name, text, kept string }{
	{"a reminder", "Review the contract @2027-04-01 09:00", "Review the contract 2027-04-01 09:00"},
	{"marks that remind nobody", "- Use release@2027-04-01, v2@2027-04-01 and @@2027-04-01", "- Use release@2027-04-01, v2@2027-04-01 and @@2027-04-01"},
	{"marks after signs", "@2027-04-01 @2027-04-02\n(@2027-04-03) **@2027-04-04**", "2027-04-01 2027-04-02\n(2027-04-03) **2027-04-04**"},
	{"a task", "- [ ] Call Dana\n  1. [x] [ ] Ask\n> * [X]\u00a0Pay", "- Not done: Call Dana\n  1. Done: Ask\n> * Done: Pay"},
	{"a link to an asset", "See [Plan \\[2\\]](#asset/A-7).", "See [A-7](#asset/A-7)."},
	{"ordinary text", "- Ask dana@example.com\n- [Site](https://example.com) [x] @dana, a[1]", "- Ask dana@example.com\n- [Site](https://example.com) [x] @dana, a[1]"},
}

func TestDecisionTextDoesNothing(t *testing.T) {
	for _, trap := range decisionTraps {
		title, text, err := checkedDecision(t.Context(), Decision{Title: strings.ReplaceAll(trap.text, "\n", " "), Text: trap.text})
		if err != nil || text != trap.kept {
			t.Errorf("%s: %q, %v", trap.name, text, err)
		}
		list := projectsfolder.PageList{Pages: []projectsfolder.Page{{Path: "pages/a.md"}}}
		if found := list.PageReminders(map[string]string{"pages/a.md": "# " + title + "\n\n" + text}).Reminders; len(found) > 0 {
			t.Errorf("%s reminds: %v", trap.name, found)
		}
	}
}

func TestDecisionTitleHidesNoReplacement(t *testing.T) {
	for _, title := range []string{"New (replaces A-12)", "New (replaces  A-12)", "New (replaces\u00a0A-12)", "New (replaces\u2003\u2028A-12)", "New (REPLACES\u3000a-12)", "New (replace\u017f  A-12)"} {
		if kept, _, err := checkedDecision(t.Context(), Decision{Title: title, Text: "Why."}); err == nil || !strings.Contains(err.Error(), `in "replaces"`) {
			t.Errorf("%q is kept as %q: %v", title, kept, err)
		}
	}
	// What looks alike is no mark for the reader of memory either.
	for _, title := range []string{"New (replaces\tA-12)", "New \uff08replaces A-12\uff09", "New (replaces \uff21-12)", "New (replaces A-\uff11\uff12)", "New (replaces\u200b A-12)", "New (replaces \u2060A-12)", "New (replaces A\u201112)", "New (repl\u0430ces A-12)"} {
		kept, _, err := checkedDecision(t.Context(), Decision{Title: title, Text: "Why."})
		if err == nil && len(replacedDecisions([]memoryItem{{id: "A-20", title: kept, kind: "decision"}})) > 0 {
			t.Errorf("%q replaces a decision", title)
		}
	}
}

func TestSQLiteRememberQuietPage(t *testing.T)   { testRememberQuietPage(t) }
func TestPostgresRememberQuietPage(t *testing.T) { testRememberQuietPage(t) }
func testRememberQuietPage(t *testing.T) {
	w := newLeakWorld(t)
	notes := w.watchNotes()
	bob := memoryAgent(t, w.handler, w.group(bobHere, "Garden Club", openNotebook), "bob")
	bob.agent.Name = "Bot @2027-04-01"
	for _, trap := range decisionTraps {
		title := trap.name + " @2027-04-01"
		if first := bob.keep(title, trap.text, ""); bob.keep(title, trap.text, "") != first {
			t.Errorf("%s: the same call made a second page", trap.name)
		}
	}
	list := projectsfolder.PageList{}
	pages := notes.texts(t)
	for name := range pages {
		list.Pages = append(list.Pages, projectsfolder.Page{Path: name})
	}
	if found := list.PageReminders(pages).Reminders; len(found) > 0 || len(pages) != len(decisionTraps) {
		t.Errorf("%d pages, reminders %v", len(pages), found)
	}
}

func TestSQLiteRememberAccessGone(t *testing.T)   { testRememberAccessGone(t) }
func TestPostgresRememberAccessGone(t *testing.T) { testRememberAccessGone(t) }
func testRememberAccessGone(t *testing.T) {
	w := newLeakWorld(t)
	notes := w.watchNotes()
	bob := memoryAgent(t, w.handler, w.group(bobHere, "Garden Club", openNotebook), "bob")
	decision := Decision{Title: "Blue", Text: "Calm."}

	revoked := errors.New("disconnected")
	var gone atomic.Bool
	notes.slow = func() { gone.Store(true) }
	_, kept, err := w.handler.Remember(t.Context(), func() (restserver.Principal, ActingAgent, error) {
		if gone.Load() {
			return restserver.Principal{}, ActingAgent{}, revoked
		}
		return bob.caller()
	}, decision)
	if kept || !errors.Is(err, revoked) {
		t.Errorf("a disconnected agent: %v %v", kept, err)
	}

	notes.slow = func() {
		w.must(adminHere, "PUT", "/v1/project-folders/"+openNotebook, moveBody("", bob.project))
	}
	bob.refused(decision, "Not kept. The project changed")

	// A notebook added in the meantime can hold the same decision.
	grown := memoryAgent(t, w.handler, w.group(bobHere, "Grown Club", openNotebook), "bob")
	notes.slow = func() {
		w.must(adminHere, "PUT", "/v1/project-folders/"+limitedNotebook, moveBody(grown.project, ""))
	}
	grown.refused(decision, "Not kept. The project changed")
	w.must(adminHere, "PUT", "/v1/project-folders/"+limitedNotebook, moveBody("", grown.project))

	hidden := memoryAgent(t, w.handler, w.group(bobHere, "Secret Club", limitedNotebook), "bob")
	notes.slow = func() { w.limit("alice") }
	hidden.refused(decision, "Not kept.")
	if pages := notes.texts(t); len(pages) > 0 {
		t.Errorf("pages made: %q", pages)
	}
}

func TestSQLiteRememberUnreadPage(t *testing.T)   { testRememberUnreadPage(t) }
func TestPostgresRememberUnreadPage(t *testing.T) { testRememberUnreadPage(t) }
func testRememberUnreadPage(t *testing.T) {
	w := newLeakWorld(t)
	notes := w.watchNotes()
	bob := memoryAgent(t, w.handler, w.group(bobHere, "Garden Club", openNotebook), "bob")
	// An earlier call's page appears between the list and the save, and cannot be read at first.
	notes.late = func(notebook, path, text string) {
		notes.unread = notebook + "/" + path
		notes.add(t, notebook, path, earlier(text))
	}
	if text, kept, err := w.handler.Remember(t.Context(), bob.caller, Decision{Title: "Blue", Text: "Calm."}); err == nil || kept {
		t.Errorf("%s %v", text, kept)
	}
	notes.unread = ""
	bob.keep("Blue", "Calm.", "")
	if saves, pages := notes.saves.Load(), notes.texts(t); saves > 0 || len(pages) != 1 {
		t.Errorf("%d saves, pages %q", saves, pages)
	}
	// A page whose name has other capitals does not stop a decision for ever.
	notes.add(t, openNotebook, "pages/GREEN.md", "# Lawn\n")
	bob.keep("Green", "Fresh.", "")
	if saves := notes.saves.Load(); saves != 1 {
		t.Errorf("%d saves, pages %q", saves, notes.texts(t))
	}
}

// A list of the pages can be slow, so one call asks for at most one, and a page that is no decision for none.
func TestSQLiteMemoryListsOnce(t *testing.T) {
	w := newLeakWorld(t)
	notes := w.watchNotes()
	notes.add(t, openNotebook, "pages/plain.md", "# Shopping\n")
	bob := memoryAgent(t, w.handler, w.group(bobHere, "Garden Club", openNotebook), "bob")
	plain := w.assetID(restjobs.AssetPage, openNotebook+"/plain.md")
	blue := bob.keep("Blue", "Calm.", "")
	for name, call := range map[string]struct {
		request MemoryRequest
		lists   int32
	}{"overview": {MemoryRequest{}, 1}, "decision": {MemoryRequest{ID: blue}, 1}, "note": {MemoryRequest{ID: plain}, 0}} {
		before := notes.lists.Load()
		bob.memory(call.request)
		if got := notes.lists.Load() - before; got != call.lists {
			t.Errorf("%s: %d lists", name, got)
		}
	}
}
