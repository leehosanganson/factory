package restjobs

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestThreadCriteriaMemory(t *testing.T) {
	m, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	runCriteria(t, m)
}
func TestThreadCriteriaSQLite(t *testing.T) {
	runCriteria(t, openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "criteria.db")))
}
func TestThreadCriteriaPostgres(t *testing.T) {
	s := postgresTicketStore(t)
	s.db.SetMaxOpenConns(4)
	runCriteria(t, s)
}

func runCriteria(t *testing.T, s ThreadStore) {
	ticket := Ticket{Repository: "widget", Task: "Paint", Owner: "bob"}
	for _, bad := range []string{"", "  ", "one\ntwo", "a\rb", "x\u2028y", strings.Repeat("花", 501)} {
		ticket.Criteria = []string{"ok", bad}
		if _, _, err := s.CreateTicketAs("paint", "alice", ticket); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("bad line: %v", err)
		}
	}
	ticket.Criteria = []string{"  青  ", strings.Repeat("花", 500), "dry"}
	thread, replay, err := s.CreateTicketAs("paint", "alice", ticket)
	if err != nil || replay {
		t.Fatal(err, replay)
	}
	id := thread.Thread.ID
	read := func() []Criterion {
		t.Helper()
		lines, err := s.ThreadCriteria(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return lines
	}
	change := func(c CriterionChange, want error) Criterion {
		t.Helper()
		line, err := s.ChangeCriterionAs(id, "alice", false, c)
		if !errors.Is(err, want) {
			t.Fatalf("change %+v: %v want %v", c, err, want)
		}
		return line
	}
	lines := read()
	if len(lines) != 3 || lines[0].Text != "青" || lines[0].Revision != 1 {
		t.Fatal(lines)
	}
	a, b, c := lines[0].ID, lines[1].ID, lines[2].ID
	yes := true
	edit := CriterionChange{ID: a, Checked: &yes, Revision: 1}
	if _, err := s.ChangeCriterionAs(id, "dana", false, edit); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	checked, err := s.ChangeCriterionAs(id, "bob", false, edit)
	if err != nil || checked.CheckedBy != "bob" || checked.Revision != 2 {
		t.Fatal(checked, err)
	}
	if current := change(edit, ErrCriterionConflict); current != checked {
		t.Fatal(current)
	}
	edit.Revision = 2
	if same := change(edit, nil); same != checked {
		t.Fatal(same)
	}
	text := "new"
	edit.Text = &text
	if updated := change(edit, nil); updated.Checked || updated.CheckedBy != "" || !updated.CheckedAt.IsZero() || updated.Revision != 3 {
		t.Fatal(updated)
	}
	for range 35 {
		change(CriterionChange{ID: c, Below: a}, nil)
		lines = read()
		if lines[0].ID != a || lines[1].ID != c || lines[2].ID != b {
			t.Fatal(lines)
		}
		b, c = c, b
	}
	change(CriterionChange{ID: a, Above: a}, ErrInvalidInput)
	change(CriterionChange{ID: b, Delete: true}, nil)
	change(CriterionChange{ID: a, Below: b}, ErrNotFound)
	req := Request{Repository: "widget", Task: "Other", InitialCriteria: []string{"test"}}
	other, _, err := s.AdmitThreadAs("other", "alice", req)
	if err != nil {
		t.Fatal(err)
	}
	if _, again, err := s.AdmitThreadAs("other", "alice", req); err != nil || !again {
		t.Fatal(err, again)
	}
	foreign, err := s.ThreadCriteria(t.Context(), other.Thread.ID)
	if err != nil || len(foreign) != 1 {
		t.Fatal(err, foreign)
	}
	change(CriterionChange{ID: a, Above: foreign[0].ID}, ErrNotFound)
	if _, again, err := s.CreateTicketAs("paint", "alice", ticket); err != nil || !again || len(read()) != 2 {
		t.Fatal(err, again)
	}
	done, err := s.CompleteThreadAs(id, "alice", false)
	if err != nil || done.OpenCriteria != 2 {
		t.Fatal(done.OpenCriteria, err)
	}
	add := CriterionChange{Text: &text}
	for range 27 {
		change(add, nil)
	}
	result := make(chan error, 2)
	for _, actor := range []string{"alice", "bob"} {
		go func() { _, err := s.ChangeCriterionAs(id, actor, false, add); result <- err }()
	}
	first, second := <-result, <-result
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, ErrInvalidInput) || len(read()) != 30 {
		t.Fatal(first, second, len(read()))
	}
	page, err := s.ListThreads(t.Context(), 0, 0, 10)
	if err != nil || len(page.Threads) != 2 {
		t.Fatal(err, page)
	}
	for _, row := range page.Threads {
		want := 1
		if row.ID == id {
			want = 30
		}
		if row.CriteriaSummary == nil || *row.CriteriaSummary != (CriteriaSummary{Open: want, Total: want}) {
			t.Fatal(row.CriteriaSummary)
		}
	}
	switch store := s.(type) {
	case *SQLiteStore:
		_, err = store.db.Exec("DELETE FROM factory_threads WHERE id=$1", id)
	case *PostgresStore:
		_, err = store.db.Exec("DELETE FROM factory_threads WHERE id=$1", id)
	case *LocalManager:
		store.mu.Lock()
		delete(store.threads, id)
		store.mu.Unlock()
	}
	if err != nil || len(read()) != 0 {
		t.Fatal("criteria survived deletion", err)
	}
	change(add, ErrNotFound)
}
