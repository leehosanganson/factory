package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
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
	if err != nil || more || len(rows) != 1 || len(rows[0].Links) != 1 {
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
	testLinkVisibility(t, db, postgres)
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
		if err != nil || c.calls != 1 || more || len(rows) != want || len(rows[0].Links) != 1 {
			t.Fatalf("got %d rows, more=%t, error=%v", len(rows), more, err)
		}
	}
	for _, body := range []string{"[x](#asset/A-42)", "`[x](#asset/A-42)`"} {
		if _, err := db.Exec("UPDATE factory_thread_entries SET body=$1", body); err != nil {
			t.Fatal(err)
		}
		c := &linkCounter{DB: db}
		start := time.Now()
		rows, more, err := readThreadLinks(t.Context(), c, postgres, ThreadLinkQuery{Folders: []string{"widget"}, Open: OpenProjects{All: true}, Limit: 500, Target: 42})
		t.Logf("50,000 matching texts: %d queries in %s", c.calls, time.Since(start))
		if err != nil || c.calls != 1 {
			t.Fatalf("queries=%d err=%v", c.calls, err)
		}
		if body[0] == '[' {
			if more || len(rows) != 500 || !slices.Equal(rows[0].Links, []int64{42}) {
				t.Errorf("50,000 hits: %d tickets, more=%v", len(rows), more)
			}
		} else if !more || len(rows) != 0 {
			t.Errorf("50,000 code samples: %d tickets, more=%v", len(rows), more)
		}
	}
}

func TestMemoryThreadLinkVisibility(t *testing.T) { testLinkVisibility(t, nil, false) }

func testLinkVisibility(t *testing.T, db *sql.DB, postgres bool) {
	m, err := NewManager(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	exec := func(query string, args ...any) {
		if db != nil {
			if _, err := db.Exec(query, args...); err != nil {
				t.Fatal(err)
			}
		}
	}
	const link = `[escaped \] label](#asset/A-42)`
	at := "2026-01-01T00:00:00Z"
	stamp, _ := time.Parse(time.RFC3339, at)
	comment := func(key, thread, body, run string) {
		m.comments = append(m.comments, memoryComment{threadID: thread, entry: ThreadEntry{Body: body, JobID: run}})
		exec("INSERT INTO factory_thread_entries(id,thread_id,kind,author_kind,author,body,created_at,idempotency_key,job_id) VALUES($1,$2,'comment','person','alice',$3,$4,$1,$5)", key, thread, body, at, nullableText(run))
	}
	for i, id := range []string{"a", "b", "c"} {
		r := &threadRecord{id: id, submitter: "alice", createdAt: stamp, repository: "parity", sequence: uint64(i + 1), position: int64(i + 1000), task: "Title"}
		m.threads[id] = r
		exec("INSERT INTO factory_threads(id,submitter,created_at,repository,task,list_sequence,position) VALUES($1,'alice',$2,'parity','Title',$3,$4)", id, at, i+1, i+1000)
		if id != "c" {
			comment(id, id, link, "")
		}
	}
	m.threads["c"].assets = map[int64]threadAssetRecord{42: {ThreadAsset: ThreadAsset{Number: 42, Origin: ThreadAssetPerson}, removed: true}}
	exec("INSERT INTO factory_thread_assets(thread_id,asset_number,origin,added_by,added_by_kind,added_by_name,added_at,removed_at) VALUES('c',42,'person','alice','person','Alice',1,2)")
	wantMore := false
	var c ThreadLinkSource
	check := func(reader string, want ...string) {
		t.Helper()
		q := ThreadLinkQuery{Reader: reader, Folders: []string{"parity"}, Open: OpenProjects{All: true}, Limit: 500, Target: 42}
		var rows []ThreadLinkSource
		var more bool
		if db == nil {
			rows, more, err = m.ThreadLinks(t.Context(), q)
		} else {
			c := &linkCounter{DB: db}
			rows, more, err = readThreadLinks(t.Context(), c, postgres, q)
			if c.calls != 1 {
				t.Errorf("%d queries", c.calls)
			}
		}
		var ids []string
		for _, s := range rows {
			ids = append(ids, s.Thread.ID)
			if s.Thread.ID == "c" {
				c = s
			}
			if !stamp.Equal(s.Thread.UpdatedAt) {
				t.Errorf("time %v", s.Thread.UpdatedAt)
			}
		}
		if err != nil || more != wantMore || !slices.Equal(ids, want) {
			t.Errorf("%s got %v, want %v more=%v err=%v", reader, ids, want, more, err)
		}
	}
	check("bob", "b", "a")
	for i := 1; i <= 200; i++ {
		id := fmt.Sprintf("run%d", i)
		r := m.threads["c"]
		r.jobIDs = append(r.jobIDs, id)
		req := Request{Repository: "parity", Task: "Follow-up"}
		if i == 1 {
			req.Task = "Title\n" + link
		}
		v := VerificationEvidence{Reply: link}
		m.jobs[id] = &job{snapshot: Snapshot{ID: id, Submitter: "alice", Status: StatusFailed, UpdatedAt: stamp, Request: req, Verification: &v}}
		body, _ := json.Marshal(req)
		evidence, _ := json.Marshal(v)
		exec("INSERT INTO factory_jobs(id,submitter,request_json,status,created_at,updated_at,queue_sequence) VALUES($1,'alice',$2,'failed',$3,$3,$4)", id, string(body), "2025-12-31T19:00:00-05:00", i)
		exec("INSERT INTO factory_thread_jobs(thread_id,job_id,position,created_at) VALUES('c',$1,$2,$3)", id, i, at)
		exec("INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) VALUES($1,$2,$3)", id, string(evidence), at)
	}
	check("bob", "b", "a")
	check("alice", "c", "b", "a")
	// The assignee reads the first request, not another person's failed reply, and a comment takes the request's place.
	m.threads["c"].owner = "carol"
	exec("UPDATE factory_threads SET owner='carol' WHERE id='c'")
	check("carol", "c", "b", "a")
	comment("start", "c", "Go", "run1")
	check("carol", "b", "a")
	check("alice", "c", "b", "a")
	// Everyone reads what a finished run asks.
	v := VerificationEvidence{Reply: "Done", AwaitingAnswer: &AwaitingAnswer{Question: link}}
	m.jobs["run200"].snapshot.Status, m.jobs["run200"].snapshot.Verification = StatusSucceeded, &v
	evidence, _ := json.Marshal(v)
	exec("UPDATE factory_jobs SET status='succeeded' WHERE id='run200'")
	exec("UPDATE factory_job_verification_evidence SET evidence_json=$1 WHERE job_id='run200'", string(evidence))
	check("bob", "c", "b", "a")
	// Texts past the limit matter only while the ticket has no link.
	for i := range maxTicketLinkTexts {
		comment(fmt.Sprint("sample", i), "c", "`"+link+"`", "")
	}
	wantMore = true
	check("bob", "b", "a")
	m.comments = slices.DeleteFunc(m.comments, func(c memoryComment) bool { return c.threadID == "c" })
	exec("DELETE FROM factory_thread_entries WHERE thread_id='c'")
	wantMore = false
	check("bob", "c", "b", "a")
	// An address in another case is no link, and takes no place from one.
	for i := range maxTicketLinkTexts {
		comment(fmt.Sprint("case", i), "c", "[x](#asset/a-42)", "")
	}
	check("bob", "c", "b", "a")
	// Of 200 runs come the few that decide the title, the status and the time.
	state := func(want ThreadStatus) {
		t.Helper()
		check("bob", "c", "b", "a")
		if c.Thread.Status != want || SnapshotTitle(c.ThreadSnapshot) != "Title" || len(c.Jobs) > 4 {
			t.Errorf("status %s, want %s, title %q, %d runs", c.Thread.Status, want, SnapshotTitle(c.ThreadSnapshot), len(c.Jobs))
		}
	}
	state(ThreadStatusNeedsAnswer)
	m.jobs["run90"].snapshot.Status = StatusRunning
	exec("UPDATE factory_jobs SET status='running' WHERE id='run90'")
	state(ThreadStatusInProgress)
	stamp = stamp.Add(time.Hour)
	for _, id := range []string{"a", "b"} {
		m.threads[id].createdAt = stamp
		exec("UPDATE factory_threads SET created_at='2026-01-01T01:00:00Z' WHERE id=$1", id)
	}
	m.jobs["run50"].snapshot.UpdatedAt = stamp
	exec("UPDATE factory_jobs SET updated_at='2025-12-31T18:00:00-07:00' WHERE id='run50'")
	state(ThreadStatusInProgress)
}
