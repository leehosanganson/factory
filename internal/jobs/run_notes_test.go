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
		notes   []RunNote
		leftOut map[string]int
	}{
		"none":                           {nil, nil},
		"one":                            {[]RunNote{good}, nil},
		"a type":                         {changed(func(n *RunNote) { n.Kind = "decision" }), nil},
		"the longest title":              {changed(func(n *RunNote) { n.Title = strings.Repeat("😀", MaxRunNoteTitleRunes) }), nil},
		"one file name in two notebooks": {append([]RunNote{good}, changed(func(n *RunNote) { n.Folder = "ideas" })...), nil},
		"a full list":                    {manyRunNotes(MaxRunNotes), nil},
		"a list that is cut":             {manyRunNotes(MaxRunNotes), map[string]int{"plan": 299, "ideas": 1}},
	} {
		if err := validateVerificationEvidence(VerificationEvidence{Notes: tc.notes, NotesLeftOut: tc.leftOut}); err != nil {
			t.Errorf("%s was refused: %v", name, err)
		}
	}
	for name, tc := range map[string]struct {
		notes   []RunNote
		leftOut map[string]int
	}{
		"no notebook":               {changed(func(n *RunNote) { n.Folder = "" }), nil},
		"a notebook with a path":    {changed(func(n *RunNote) { n.Folder = "../plan" }), nil},
		"no file":                   {changed(func(n *RunNote) { n.File = "" }), nil},
		"a file with a path":        {changed(func(n *RunNote) { n.File = "../a.md" }), nil},
		"a file in pages":           {changed(func(n *RunNote) { n.File = "pages/a.md" }), nil},
		"a picture":                 {changed(func(n *RunNote) { n.File = "photo.png" }), nil},
		"no title":                  {changed(func(n *RunNote) { n.Title = "" }), nil},
		"a long title":              {changed(func(n *RunNote) { n.Title = strings.Repeat("a", MaxRunNoteTitleRunes+1) }), nil},
		"a title of two lines":      {changed(func(n *RunNote) { n.Title = "a\nb" }), nil},
		"a title with a separator":  {changed(func(n *RunNote) { n.Title = "a b" }), nil},
		"a title with a control":    {changed(func(n *RunNote) { n.Title = "a\x1bb" }), nil},
		"a title that is no text":   {changed(func(n *RunNote) { n.Title = "\xff" }), nil},
		"an unknown type":           {changed(func(n *RunNote) { n.Kind = "secret" }), nil},
		"the same page twice":       {[]RunNote{good, good}, nil},
		"too many":                  {manyRunNotes(MaxRunNotes + 1), nil},
		"others without a list":     {nil, map[string]int{"plan": 1}},
		"others and a short list":   {manyRunNotes(MaxRunNotes - 1), map[string]int{"plan": 1}},
		"more others than fit":      {manyRunNotes(MaxRunNotes), map[string]int{"plan": 299, "ideas": 2}},
		"no others of a notebook":   {manyRunNotes(MaxRunNotes), map[string]int{"plan": 0}},
		"others under zero":         {manyRunNotes(MaxRunNotes), map[string]int{"plan": 5, "ideas": -1}},
		"others outside a notebook": {manyRunNotes(MaxRunNotes), map[string]int{"../plan": 1}},
	} {
		if err := validateVerificationEvidence(VerificationEvidence{Notes: tc.notes, NotesLeftOut: tc.leftOut}); !errors.Is(err, ErrInvalidInput) {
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
	for _, status := range []Status{StatusSucceeded, StatusFailed, StatusCanceled} {
		admitted, _, err := store.AdmitThreadAs("notes-"+string(status), "alice", Request{Repository: "widget", Task: "Paint"})
		if err != nil {
			t.Fatal(err)
		}
		evidence := VerificationEvidence{Checks: []VerificationCheck{}, Limitations: []string{}, Notes: manyRunNotes(MaxRunNotes), NotesLeftOut: map[string]int{"plan": 120, "ideas": 1}}
		evidence.Notes[0] = RunNote{Folder: "ideas", File: "日本語.md", Title: "A \"secret\" title", Kind: "research"}
		want := cloneVerificationEvidence(evidence)
		if pg, ok := store.(*PostgresStore); ok {
			claim, err := pg.ClaimRemoteAttempt(t.Context(), "claim-"+string(status), "worker-one", "boot-one", []string{"widget"}, false)
			if err != nil {
				t.Fatal(err)
			}
			if status == StatusCanceled {
				if _, err := pg.Cancel(claim.Attempt.JobID); err != nil {
					t.Fatal(err)
				}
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
		evidence.Notes[0].Title, evidence.NotesLeftOut["plan"] = "changed after it was stored", 7
		for range 2 {
			thread, err := store.GetThread(admitted.Thread.ID)
			if err != nil {
				t.Fatal(err)
			}
			job := thread.Jobs[0]
			if job.Status != status || job.Verification == nil || !reflect.DeepEqual(job.Verification.Notes, want.Notes) || job.Verification.NotesTotal() != 321 || !reflect.DeepEqual(job.Verification.NotesLeftOut, want.NotesLeftOut) {
				t.Fatalf("%s run = %+v, want the notes it was given", status, job)
			}
			if public, err := json.Marshal(job); err != nil || strings.Contains(string(public), "notes") || strings.Contains(string(public), "secret") {
				t.Errorf("the JSON of a run is %s, %v; want no notes", public, err)
			}
			job.Verification.Notes[0].Title = "changed by a reader"
		}
	}
}
