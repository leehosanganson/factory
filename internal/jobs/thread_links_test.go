package restjobs

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

type linkCounter struct {
	*sql.DB
	calls int
}

func (c *linkCounter) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.calls++
	return c.DB.QueryContext(ctx, query, args...)
}

func TestMemoryThreadLinks(t *testing.T) {
	m, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ticket, _, err := m.CreateTicketAs("first", "alice", Ticket{Repository: "widget", Task: "Title"})
	if err != nil {
		t.Fatal(err)
	}
	id := ticket.Thread.ID
	for i, body := range []string{"[x](#asset/A-420)", "[x](#asset/A-42)"} {
		if _, err := m.AddComment(t.Context(), Comment{ThreadID: id, Author: "alice", Key: []string{"one", "two"}[i], Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.AddThreadAssetAs(id, "alice", false, ThreadAsset{Number: 42, AddedByKind: "person"}); err != nil {
		t.Fatal(err)
	}
	q := ThreadLinkQuery{Folders: []string{"widget"}, Open: OpenProjects{All: true}, Limit: 500, Target: 42}
	rows, more, err := m.ThreadLinks(t.Context(), q)
	if err != nil || more || len(rows) != 1 || len(rows[0].Entries) != 1 || len(rows[0].Manual) != 1 {
		t.Fatalf("rows=%+v more=%t err=%v", rows, more, err)
	}
	q.Holder = "bob"
	if rows, more, err := m.ThreadLinks(t.Context(), q); err != nil || more || len(rows) != 0 {
		t.Fatal("unheld ticket visible")
	}
}

func TestSQLiteThreadLinks(t *testing.T) {
	testThreadLinks(t, openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "links.db")).db, false)
}

func TestPostgresThreadLinks(t *testing.T) { testThreadLinks(t, postgresTicketStore(t).db, true) }

func testThreadLinks(t *testing.T, db *sql.DB, postgres bool) {
	for _, statement := range []string{
		`WITH RECURSIVE numbers(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM numbers WHERE n<500)
 INSERT INTO factory_threads(id,submitter,created_at,repository,task,list_sequence,position)
 SELECT 'ticket-'||n,'alice','2026-01-01T00:00:00Z','widget','Title',n,n FROM numbers`,
		`WITH RECURSIVE numbers(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM numbers WHERE n<100)
 INSERT INTO factory_thread_entries(id,thread_id,kind,author_kind,author,body,created_at,idempotency_key)
 SELECT id||'-'||n,id,'comment','person','alice',CASE WHEN n=100 AND id='ticket-1' THEN '[a](#asset/A-42)' WHEN n=1 THEN '[b](#asset/A-420)' ELSE 'A comment about this ticket.' END,'2026-01-01T00:00:00Z','key-'||n FROM factory_threads CROSS JOIN numbers`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []int64{42, 0} {
		c := &linkCounter{DB: db}
		start := time.Now()
		rows, more, err := readThreadLinks(t.Context(), c, postgres, ThreadLinkQuery{Folders: []string{"widget"}, Open: OpenProjects{All: true}, Limit: 500, Target: target})
		t.Logf("500 x 100 target=%d: %d queries in %s", target, c.calls, time.Since(start))
		want := 1
		if target == 0 {
			want = 500
		}
		if err != nil || c.calls != 1 || more || len(rows) != want || len(rows[0].Entries) != 1 && target != 0 {
			t.Fatalf("got %d rows, more=%t, error=%v", len(rows), more, err)
		}
	}
}
