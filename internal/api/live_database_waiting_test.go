package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

var errOutage = errors.New("no answer")

// outage is the database while it does not answer some of the calls that add an agent's changes to a note.
type outage struct {
	*restjobs.PostgresStore
	mu     sync.Mutex
	down   map[string]bool
	missed map[string]int
}

func (o *outage) miss(call string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.down[call] {
		return nil
	}
	o.missed[call]++
	return errOutage
}

func (o *outage) set(down ...string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.down, o.missed = map[string]bool{}, map[string]int{}
	for _, call := range down {
		o.down[call] = true
	}
}

// tried waits until the call failed more than once.
func (o *outage) tried(t *testing.T, call string) {
	t.Helper()
	for range 1000 {
		o.mu.Lock()
		missed := o.missed[call]
		o.mu.Unlock()
		if missed > 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%s was not tried again", call)
}

func (o *outage) ReviewProposal(ctx context.Context, job, notebook, person string) ([]restjobs.ReviewNote, []restjobs.NoteFile, *restjobs.NoteReceipt, error) {
	if err := o.miss("result"); err != nil {
		return nil, nil, nil, err
	}
	return o.PostgresStore.ReviewProposal(ctx, job, notebook, person)
}

func (o *outage) LoadLivePage(notebook, page string) (restjobs.LivePage, bool, error) {
	if err := o.miss("open"); err != nil {
		return restjobs.LivePage{}, false, err
	}
	return o.PostgresStore.LoadLivePage(notebook, page)
}

func (o *outage) SaveNote(ctx context.Context, note restjobs.NoteRef, text, base string, change restjobs.NoteChange) (restjobs.Note, error) {
	if err := o.miss("save"); err != nil {
		return restjobs.Note{}, err
	}
	return o.PostgresStore.SaveNote(ctx, note, text, base, change)
}

func (o *outage) SaveLivePageState(notebook, page string, rev int, state json.RawMessage) error {
	if err := o.miss("add"); err != nil {
		return err
	}
	return o.PostgresStore.SaveLivePageState(notebook, page, rev, state)
}

func (o *outage) SaveLiveDelegation(d restjobs.LiveDelegation) error {
	if livepage.DelegationFinished(d.Status) {
		if err := o.miss("finish"); err != nil {
			return err
		}
	}
	return o.PostgresStore.SaveLiveDelegation(d)
}

func (o *outage) Get(id string) (restjobs.Snapshot, error) {
	if err := o.miss("job"); err != nil {
		return restjobs.Snapshot{}, err
	}
	return o.PostgresStore.Get(id)
}

func (n *noteWork) outage() *outage {
	o := &outage{PostgresStore: n.store}
	o.set()
	return o
}

func (n *noteWork) use(o *outage) {
	n.x.handler.keepNotebooksIn(o)
	n.x.handler.live.store, n.x.handler.manager = o, o
}

// oneSuggestion checks that the agent's change was added once and is still one after another start.
func (n *noteWork) oneSuggestion(text string) {
	n.t.Helper()
	for range 2 {
		if page := n.x.open("admin"); len(page.Suggestions) != 1 || page.Suggestions[0].Insert != "Tuesday" || page.Text != text {
			n.t.Fatalf("page %q with %+v", page.Text, page.Suggestions)
		}
		n.dropped()
		n.restart()
	}
}

// The agent's work outlives a database that does not answer for a while, whichever call it misses, also over a restart.
func TestPostgresAgentsWorkWaitsForTheDatabase(t *testing.T) {
	for _, call := range []string{"result", "open", "save", "add"} {
		for name, restart := range map[string]bool{"": false, " and a restart": true} {
			t.Run(call+name, func(t *testing.T) {
				n := newNoteWork(t, syncPage)
				o, text := n.outage(), syncPage
				n.use(o)
				page := n.x.open("admin")
				created := n.ask("admin", "d1")
				n.w.claim("d1")
				n.w.call("notes", 200, nil)
				n.x.await(created.ID, livepage.DelegationWorking)
				switch call {
				case "save":
					text = "Note\n" + syncPage
					n.x.mustStep("admin", page, 0, "typed", `[[0,"Note\n"],34]`)
				case "open":
					n.x.handler.live.forget(n.x.handler.live.lookup("plan", liveNotePrefix+n.note.ID))
				}
				n.hand(n.tuesday())
				o.set(call)
				n.finish(restjobs.StatusSucceeded)
				o.tried(t, call)
				if waits := n.x.get("admin", created.ID); waits.Status != livepage.DelegationWorking || waits.Activity != activityWaiting {
					t.Fatalf("meanwhile %+v", waits)
				}
				n.check(n.store.DropEndedNotes(t.Context()))
				if n.copies() != 1 {
					t.Fatal("the agent's work is gone")
				}
				if restart {
					n.restart()
				} else {
					o.set()
				}
				n.x.await(created.ID, livepage.DelegationDone)
				n.oneSuggestion(text)
			})
		}
	}
}

func TestPostgresWorkOfAnUnreadableJobWaits(t *testing.T) {
	n := newNoteWork(t, syncPage)
	o := n.outage()
	n.use(o)
	n.x.open("admin")
	created := n.ask("admin", "d1")
	o.set("job")
	n.propose("d1", n.tuesday())
	o.tried(t, "job")
	o.set()
	n.x.await(created.ID, livepage.DelegationDone)
	n.oneSuggestion(syncPage)
}

// Without this the work would be done again after a restart, when the page no longer remembers what people decided.
func TestPostgresDoneIsKeptLater(t *testing.T) {
	n := newNoteWork(t, syncPage)
	o := n.outage()
	n.use(o)
	n.x.open("admin")
	created := n.ask("admin", "d1")
	o.set("finish")
	n.propose("d1", n.tuesday())
	n.x.await(created.ID, livepage.DelegationDone)
	o.set()
	for range 1000 {
		var status string
		n.check(n.db.QueryRow(`SELECT status FROM factory_live_delegations WHERE id=$1`, created.ID).Scan(&status))
		if status == livepage.DelegationDone {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the database still says that the agent works")
}

func TestPostgresPersonCancelsWaitingWork(t *testing.T) {
	n := newNoteWork(t, syncPage)
	o := n.outage()
	n.use(o)
	n.x.open("admin")
	created := n.ask("admin", "d1")
	o.set("result")
	n.propose("d1", n.tuesday())
	o.tried(t, "result")
	if status, _, data := n.x.send("admin", http.MethodPost, delegationsPath+"/"+created.ID+"/cancel", "", ""); status != 200 {
		t.Fatalf("cancel %d %s", status, data)
	}
	n.dropped()
	if page := n.x.open("admin"); len(page.Suggestions) != 0 {
		t.Fatalf("suggestions %+v", page.Suggestions)
	}
}

func TestAgentsWorkWaitsWhileNotesAreAway(t *testing.T) {
	x := newDelegationHarness(t, syncPage)
	page := x.open("admin")
	created := x.delegate("d1", selectionBody(8, 33, 0, "Weekly sync is on Monday.", "Tuesday please."))
	claim := x.claim()
	x.results.set(syncPage, "# Plan\n\nWeekly sync is on Tuesday.\n")
	setErr := func(err error) {
		x.results.mu.Lock()
		defer x.results.mu.Unlock()
		x.results.err = err
	}
	setErr(noteFailure(t.Context(), errOutage))
	x.finish(claim, restjobs.StatusSucceeded)
	for deadline := time.Now().Add(5 * time.Second); x.get("admin", created.ID).Activity != activityWaiting; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("meanwhile %+v", x.get("admin", created.ID))
		}
	}
	// Typed text has to be saved first, and that call fails too.
	x.mustStep("admin", page, 0, "typed", `[[0,"Note\n"],34]`)
	x.pages.mu.Lock()
	x.pages.failNext = noteFailure(t.Context(), context.DeadlineExceeded)
	x.pages.mu.Unlock()
	if x.results.wasDiscarded(x.job(created.ID).ID) {
		t.Fatal("the agent's work is gone")
	}
	setErr(nil)
	x.await(created.ID, livepage.DelegationDone)
	if page := x.open("admin"); len(page.Suggestions) != 1 || page.Suggestions[0].Insert != "Tuesday" {
		t.Fatalf("suggestions %+v", page.Suggestions)
	}
}

func TestPassingFailure(t *testing.T) {
	for name, test := range map[string]struct {
		err  error
		want bool
	}{
		"where the notebook is":     {locationFailure(t.Context(), projectsfolder.ErrPageNotFound), true},
		"an unknown error":          {errOutage, true},
		"the database":              {noteFailure(t.Context(), errOutage), true},
		"too late":                  {context.DeadlineExceeded, true},
		"no Worker":                 {errNoNotebookWorker, true},
		"the Worker could not":      {notebookFailure("failed", ""), true},
		"moving":                    {errNotebookMoving, true},
		"someone else saved":        {noteFailure(t.Context(), projectsfolder.ErrPageChanged), true},
		"changes cannot be kept":    {liveError(livepage.CodeNotebookUnavailable, ""), true},
		"no result":                 {projectsfolder.ErrResultMissing, false},
		"no result on the Worker":   {notebookFailure("not_found", ""), false},
		"moved":                     {errNotebookNotAvailable, false},
		"no page":                   {noteFailure(t.Context(), projectsfolder.ErrPageNotFound), false},
		"too large":                 {noteFailure(t.Context(), projectsfolder.ErrPageTooLarge), false},
		"no room":                   {noteFailure(t.Context(), projectsfolder.ErrNotebookFull), false},
		"changes that do not fit":   {liveError(livepage.CodeInvalidChanges, ""), false},
		"too many open suggestions": {livepage.ErrTooManySuggestions, false},
	} {
		if got := passingFailure(test.err); got != test.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}
