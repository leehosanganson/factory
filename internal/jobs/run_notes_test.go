package restjobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func manyRunNotes(count int) []RunNote {
	notes := make([]RunNote, count)
	for i := range notes {
		notes[i] = RunNote{Folder: "plan", File: fmt.Sprintf("page-%d.md", i), Title: "Page"}
	}
	return notes
}

func TestRunNotesAreChecked(t *testing.T) {
	good := RunNote{Folder: "plan", File: "Café – Plan (2027).md", Title: "Café <plan> & more"}
	changed := func(change func(*RunNote)) []RunNote {
		note := good
		change(&note)
		return []RunNote{note}
	}
	for name, tc := range map[string]struct {
		notes []RunNote
		total int
	}{
		"none":                           {nil, 0},
		"one":                            {[]RunNote{good}, 1},
		"a type":                         {changed(func(n *RunNote) { n.Kind = "decision" }), 1},
		"the longest title":              {changed(func(n *RunNote) { n.Title = strings.Repeat("😀", MaxRunNoteTitleRunes) }), 1},
		"one file name in two notebooks": {append([]RunNote{good}, changed(func(n *RunNote) { n.Folder = "ideas" })...), 2},
		"a full list":                    {manyRunNotes(MaxRunNotes), MaxRunNotes},
		"a list that is cut":             {manyRunNotes(MaxRunNotes), MaxRunNotesTotal},
	} {
		if err := validateVerificationEvidence(VerificationEvidence{Notes: tc.notes, NotesTotal: tc.total}); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
	for name, tc := range map[string]struct {
		notes []RunNote
		total int
	}{
		"no notebook":               {changed(func(n *RunNote) { n.Folder = "" }), 1},
		"a notebook with a path":    {changed(func(n *RunNote) { n.Folder = "../plan" }), 1},
		"no file":                   {changed(func(n *RunNote) { n.File = "" }), 1},
		"a file with a path":        {changed(func(n *RunNote) { n.File = "../a.md" }), 1},
		"a file in pages":           {changed(func(n *RunNote) { n.File = "pages/a.md" }), 1},
		"a picture":                 {changed(func(n *RunNote) { n.File = "photo.png" }), 1},
		"no title":                  {changed(func(n *RunNote) { n.Title = "" }), 1},
		"a long title":              {changed(func(n *RunNote) { n.Title = strings.Repeat("a", MaxRunNoteTitleRunes+1) }), 1},
		"a title of two lines":      {changed(func(n *RunNote) { n.Title = "a\nb" }), 1},
		"a title with a separator":  {changed(func(n *RunNote) { n.Title = "a b" }), 1},
		"a title with a control":    {changed(func(n *RunNote) { n.Title = "a\x1bb" }), 1},
		"a title that is no text":   {changed(func(n *RunNote) { n.Title = "\xff" }), 1},
		"an unknown type":           {changed(func(n *RunNote) { n.Kind = "secret" }), 1},
		"the same page twice":       {[]RunNote{good, good}, 2},
		"more than the total":       {[]RunNote{good}, 0},
		"less than the total":       {[]RunNote{good}, 2},
		"a total without a list":    {nil, 1},
		"a total under zero":        {nil, -1},
		"too many":                  {manyRunNotes(MaxRunNotes + 1), MaxRunNotes + 1},
		"a total over what fits":    {manyRunNotes(MaxRunNotes), MaxRunNotesTotal + 1},
		"a short list with a total": {manyRunNotes(MaxRunNotes - 1), MaxRunNotesTotal},
	} {
		if err := validateVerificationEvidence(VerificationEvidence{Notes: tc.notes, NotesTotal: tc.total}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s was accepted: %v", name, err)
		}
	}
}

func TestRunNotesInMemory(t *testing.T) {
	manager := testManager(t, testConfig())
	t.Cleanup(manager.Close)
	runStoredRunNotes(t, manager)
}

func TestRunNotesInSQLite(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "notes.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.CloseStore() })
	runStoredRunNotes(t, store)
}

func TestPostgresRunNotes(t *testing.T) {
	runStoredRunNotes(t, postgresTicketStoreWithConfig(t, testConfig()))
}

// A run keeps the list of its notes however it ends. The JSON of a run, which API tokens read, never has it.
func runStoredRunNotes(t *testing.T, store replyContractStore) {
	for _, status := range []Status{StatusSucceeded, StatusFailed} {
		admitted, _, err := store.AdmitThreadAs("notes-"+string(status), "alice", Request{Repository: "widget", Task: "Paint"})
		if err != nil {
			t.Fatal(err)
		}
		evidence := VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{}, Notes: manyRunNotes(MaxRunNotes), NotesTotal: 321}
		evidence.Notes[0] = RunNote{Folder: "ideas", File: "日本語.md", Title: "A \"secret\" title", Kind: "research"}
		want := cloneVerificationEvidence(evidence)
		if pg, ok := store.(*PostgresStore); ok {
			claim, err := pg.ClaimRemoteAttempt(t.Context(), "claim-"+string(status), "worker-one", "boot-one", []string{"widget"}, false)
			if err != nil {
				t.Fatal(err)
			}
			// The second finish is what a Worker sends that did not hear the answer to the first.
			for range 2 {
				if err := pg.FinishRemoteAttempt(claim.Attempt, status, evidence); err != nil {
					t.Fatal(err)
				}
			}
		} else {
			claim, err := store.ClaimNextAttempt()
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(store.RecordVerificationEvidenceForAttempt(claim.Attempt, evidence), store.FinishAttempt(claim.Attempt, status)); err != nil {
				t.Fatal(err)
			}
		}
		evidence.Notes[0].Title = "changed after it was stored"
		for range 2 {
			thread, err := store.GetThread(admitted.Thread.ID)
			if err != nil {
				t.Fatal(err)
			}
			job := thread.Jobs[0]
			if job.Status != status || job.Verification == nil || !reflect.DeepEqual(job.Verification.Notes, want.Notes) || job.Verification.NotesTotal != 321 {
				t.Fatalf("%s run = %+v, want the notes it was given", status, job)
			}
			if public, err := json.Marshal(job); err != nil || strings.Contains(string(public), "notes") || strings.Contains(string(public), "secret") {
				t.Errorf("the JSON of a run is %s, %v; want no notes", public, err)
			}
			job.Verification.Notes[0].Title = "changed by a reader"
		}
	}
}
