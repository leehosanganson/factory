package restapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// pageWorker is a Worker that keeps pages in memory. It answers a page that exists like a real one.
type pageWorker struct {
	sync.Mutex
	pages map[string]string // By notebook and file.
	saves int
	made  int
	// late is a page that appears just before the next save, as when an earlier call ended after its caller left.
	late func(op notebookOpDeliver)
	// lose makes the Worker save a page and then report a failure.
	lose bool
}

func (p *pageWorker) answer(op notebookOpDeliver) notebookResultDTO {
	p.Lock()
	defer p.Unlock()
	var args struct{ Path, Content, Title string }
	_ = json.Unmarshal(op.Args, &args)
	key := op.Notebook + "/" + strings.TrimPrefix(args.Path, "pages/")
	var data any
	switch op.Kind {
	case "list_pages", "search_pages":
		pages := []map[string]string{}
		for name, content := range p.pages {
			if notebook, file, _ := strings.Cut(name, "/"); notebook == op.Notebook {
				pages = append(pages, map[string]string{"file": file, "title": decisionTitle(content), "type": projectsfolder.PageType(content), "updated_at": "2026-12-01T00:00:00Z"})
			}
		}
		if op.Kind == "search_pages" {
			return notebookResultDTO{ID: op.ID, Code: "unsupported", Message: "Old."}
		}
		data = map[string]any{"pages": pages}
	case "read_page":
		content, found := p.pages[key]
		if !found {
			return notebookResultDTO{ID: op.ID, Code: "not_found", Message: "Gone."}
		}
		data = map[string]string{"content": content}
	case "save_page":
		if p.late != nil {
			p.late(op)
			p.late = nil
		}
		if _, found := p.pages[key]; found {
			return notebookResultDTO{ID: op.ID, Code: "page_exists", Message: "There is one."}
		}
		p.pages[key] = args.Content
		p.saves++
		if p.lose {
			p.lose = false
			return notebookResultDTO{ID: op.ID, Code: "internal", Message: "Lost."}
		}
		data = map[string]any{"page": map[string]string{"file": strings.TrimPrefix(args.Path, "pages/")}}
	case "create", notebookCreateNamedKind:
		p.made++
		return notebookResultDTO{ID: op.ID, Code: "unsupported", Message: "No."}
	default:
		return notebookResultDTO{ID: op.ID, Code: "unsupported", Message: "Old."}
	}
	raw, _ := json.Marshal(data)
	return notebookResultDTO{ID: op.ID, OK: true, Message: "Done.", Data: raw}
}

func (p *pageWorker) all() string {
	p.Lock()
	defer p.Unlock()
	return fmt.Sprint(len(p.pages), p.pages)
}

func (p *pageWorker) serve(t *testing.T, h *Handler) (stop func()) {
	done := make(chan struct{})
	var once sync.Once
	h.syncNotebooks(notebookSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	go func() {
		var results []notebookResultDTO
		for {
			select {
			case <-done:
				return
			default:
			}
			response := h.syncNotebooks(notebookSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Results: results})
			results = nil
			for _, op := range response.Ops {
				results = append(results, p.answer(op))
			}
			time.Sleep(time.Millisecond)
		}
	}()
	stop = func() { once.Do(func() { close(done) }) }
	t.Cleanup(stop)
	return stop
}

// rememberer is one person's connected agent in one project.
type rememberer struct {
	t       *testing.T
	h       *Handler
	project string
	person  restserver.Principal
	agent   ActingAgent
}

func (r rememberer) send(d Decision) (string, bool) {
	r.t.Helper()
	text, kept, err := r.h.Remember(r.t.Context(), r.person, r.agent, d)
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

func TestSQLiteRememberInFolder(t *testing.T)   { testRememberInFolder(t) }
func TestPostgresRememberInFolder(t *testing.T) { testRememberInFolder(t) }
func testRememberInFolder(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(bobHere, "Garden Club", openNotebook)
	worker := &pageWorker{pages: map[string]string{}}
	worker.serve(t, w.handler)
	checkRemember(t, memoryAgent(t, w.handler, project, "bob"), false, func(id string) string {
		// A Worker finds the links in the text; this one only shows that the text has one of the form it reads.
		var found []string
		worker.Lock()
		defer worker.Unlock()
		for name, content := range worker.pages {
			restjobs.VisitAssetLinks(projectsfolder.PageBody(content), func(n int64) bool {
				if assetID(n) == id {
					found = append(found, `"`+w.assetID(restjobs.AssetPage, name)+`"`)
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
	s.noWorker()
}

func TestSQLiteRememberRefusals(t *testing.T)   { testRememberRefusals(t) }
func TestPostgresRememberRefusals(t *testing.T) { testRememberRefusals(t) }
func testRememberRefusals(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(bobHere, "Garden Club", openNotebook, limitedNotebook)
	w.group(bobHere, "Elsewhere", "widget")
	decision := func(title string) string { return projectsfolder.PageHead("decision") + "# " + title + "\n\nWhy.\n" }
	worker := &pageWorker{pages: map[string]string{
		openNotebook + "/open.md":     decision("Open choice"),
		openNotebook + "/plain.md":    "# Shopping\n\nApples.\n",
		limitedNotebook + "/hide.md":  decision(leakMarker),
		limitedNotebook + "/hide2.md": decision("Newer " + leakMarker + " (replaces " + w.assetID(restjobs.AssetPage, openNotebook+"/open.md") + ")"),
	}}
	stop := worker.serve(t, w.handler)
	w.limit("alice")
	open := w.assetID(restjobs.AssetPage, openNotebook+"/open.md")
	hidden := w.assetID(restjobs.AssetPage, limitedNotebook+"/hide.md")
	deleted := w.assetID(restjobs.AssetPage, openNotebook+"/deleted.md")
	bob := memoryAgent(t, w.handler, project, "bob")
	before := worker.all()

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
	if after := worker.all(); after != before || worker.saves > 0 {
		t.Errorf("a refused call changed the notes: %s", after)
	}

	// A hidden decision with the same title, or one that replaces the open one, does not show.
	bob.keep(leakMarker, strings.Repeat("木", 2000), "")
	bob.keep("Newer choice", "Why.", open)
	writer := bob
	writer.agent = ActingAgent{ID: "writer", Name: "Writer"}
	if text, kept := writer.send(Decision{Project: project, Title: "From a write key", Text: "Why."}); !kept {
		t.Error(text)
	}

	stop()
	w.handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one"})
	bob.refused(Decision{Title: "Blind", Text: "Why."}, "Not kept.", "cannot be read now")
}

func TestSQLiteRememberAtOnce(t *testing.T)   { testRememberAtOnce(t) }
func TestPostgresRememberAtOnce(t *testing.T) { testRememberAtOnce(t) }
func testRememberAtOnce(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(bobHere, "Garden Club", openNotebook)
	worker := &pageWorker{pages: map[string]string{}}
	worker.serve(t, w.handler)
	bob, alice := memoryAgent(t, w.handler, project, "bob"), memoryAgent(t, w.handler, project, "alice")
	old := bob.keep("Blue", "Calm.", "")
	both := func(a, b Decision) (kept, refused []string) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for agent, d := range map[*rememberer]Decision{&bob: a, &alice: b} {
			wg.Go(func() {
				text, ok, err := w.handler.Remember(t.Context(), agent.person, agent.agent, d)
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
	if worker.saves != 3 {
		t.Errorf("%d pages", worker.saves)
	}
}

func TestSQLiteRememberLostAnswer(t *testing.T)   { testRememberLostAnswer(t) }
func TestPostgresRememberLostAnswer(t *testing.T) { testRememberLostAnswer(t) }
func testRememberLostAnswer(t *testing.T) {
	w := newLeakWorld(t)
	project := w.group(bobHere, "Garden Club", openNotebook)
	worker := &pageWorker{pages: map[string]string{}, lose: true}
	worker.serve(t, w.handler)
	bob := memoryAgent(t, w.handler, project, "bob")
	if text, kept, err := w.handler.Remember(t.Context(), bob.person, bob.agent, Decision{Title: "Blue", Text: "Calm."}); err == nil || kept {
		t.Fatalf("%s %v", text, kept)
	}
	bob.keep("Blue", "Calm.", "")
	if worker.saves != 1 {
		t.Errorf("%d pages", worker.saves)
	}
	// The same page appears between the list and the save.
	worker.late = func(op notebookOpDeliver) {
		var args struct{ Path, Content string }
		_ = json.Unmarshal(op.Args, &args)
		worker.pages[op.Notebook+"/"+strings.TrimPrefix(args.Path, "pages/")] = args.Content
	}
	bob.keep("Green", "Fresh.", "")
	// So does another page under the same file name.
	worker.late = func(op notebookOpDeliver) {
		var args struct{ Path string }
		_ = json.Unmarshal(op.Args, &args)
		worker.pages[op.Notebook+"/"+strings.TrimPrefix(args.Path, "pages/")] = "# Shopping\n\nApples.\n"
	}
	bob.keep("Red", "Warm.", "")
	if worker.saves != 2 || len(worker.pages) != 4 {
		t.Errorf("%d saves, pages %q", worker.saves, worker.pages)
	}
}

func TestSQLiteRememberWithoutNotebook(t *testing.T)   { testRememberWithoutNotebook(t) }
func TestPostgresRememberWithoutNotebook(t *testing.T) { testRememberWithoutNotebook(t) }
func testRememberWithoutNotebook(t *testing.T) {
	w := newLeakWorld(t)
	worker := &pageWorker{pages: map[string]string{}}
	worker.serve(t, w.handler)
	code, empty := w.group(bobHere, "Garden Club", "widget"), w.group(bobHere, "Empty Club")
	for _, project := range []string{code, empty} {
		bob := memoryAgent(t, w.handler, project, "bob")
		if text := bob.refused(Decision{Title: "Blue", Text: "Calm."}); text != "Not kept. This project has no notebook to keep it in." {
			t.Error(text)
		}
	}
	if worker.saves > 0 || worker.made > 0 {
		t.Errorf("%d pages and %d notebooks made", worker.saves, worker.made)
	}
}
