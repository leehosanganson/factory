package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/leehosanganson/factory/internal/postgrestest"
)

func TestPostgresThreadPageUpgrade(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		s := openBoardSQLite(t, filepath.Join(privateSQLiteDir(t), "upgrade.db"))
		checkThreadPageUpgrade(t, s, s.db, false, s.migrate)
	})
	t.Run("postgres", func(t *testing.T) {
		s := postgresTicketStore(t)
		checkThreadPageUpgrade(t, s, s.db, true, s.migrate)
	})
}

func checkThreadPageUpgrade(t *testing.T, s discussionStore, db *sql.DB, postgres bool, migrate func(context.Context) error) {
	ctx := context.Background()
	id := boardTicket(t, s, "question")
	for _, agent := range []string{"codex", "pi"} {
		_, err := s.AddComment(ctx, Comment{ThreadID: id, Key: agent, Author: "bob", Body: "@" + agent, Directory: MentionDirectory{{Mention: Mention{Kind: "agent", ID: agent}}}, Reply: &ReplyPolicy{Repository: "widget", ReadyAgents: []string{agent}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	ledger := "factory_schema_migrations"
	if postgres {
		ledger = "factory_rest_schema_migrations"
	}
	for _, stmt := range append(rewindLastUpdated(postgres), `DELETE FROM `+ledger+` WHERE version>=(SELECT version FROM `+ledger+` WHERE name LIKE '%last_updated.sql')`) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`UPDATE factory_threads SET backlog=true WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	second := time.Now().UTC().Add(2 * time.Second).Truncate(time.Second)
	answered := second.Add(500123 * time.Microsecond)
	for agent, at := range map[string]time.Time{"pi": second, "codex": answered} {
		result, err := db.Exec(`UPDATE factory_jobs SET status='succeeded',updated_at=$1 WHERE id IN (SELECT job_id FROM factory_agent_replies WHERE thread_id=$2 AND agent=$3)`, at.Format(time.RFC3339Nano), id, agent)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("%s replies: %d, %v", agent, n, err)
		}
	}
	if err := migrate(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListThreads(ctx, 0, 0, 10)
	if err != nil || len(page.Threads) != 1 {
		t.Fatalf("listing after upgrade: %d tickets, %v", len(page.Threads), err)
	}
	snapshot, err := s.GetThread(id)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(snapshot.Thread)
	var fields map[string]json.RawMessage
	if err != nil || json.Unmarshal(data, &fields) != nil || string(fields["job_ids"]) != "[]" {
		t.Errorf("job_ids = %s, want []", fields["job_ids"])
	}
	row := page.Threads[0]
	if !row.Backlog || !snapshot.Thread.Backlog {
		t.Error("upgrade lost Backlog membership in the list or ticket")
	}
	if !row.UpdatedAt.Equal(answered) || row.UpdatedBy != (Changer{ChangerAgent, "codex"}) {
		t.Errorf("last change = %s by %+v, want %s by codex", row.UpdatedAt, row.UpdatedBy, answered)
	}
}

type pageQueries int

func (n *pageQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	*n++
	return ctx
}
func (*pageQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestPostgresThreadPageQueries(t *testing.T) {
	store := postgresTicketStore(t)
	var schema string
	if err := store.db.QueryRow(`SELECT current_schema()`).Scan(&schema); err != nil {
		t.Fatal(err)
	}
	config, err := pgx.ParseConfig(postgrestest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	var queries pageQueries
	config.RuntimeParams["search_path"] = schema
	config.Tracer = &queries
	db := stdlib.OpenDB(*config)
	defer db.Close()
	reader := &PostgresStore{db: db, recoveryNeeded: make(map[string]struct{})}
	var single pageQueries
	for _, count := range []int{100, 2000} {
		for _, statement := range []string{
			`INSERT INTO factory_threads(id,submitter,created_at,repository,task,list_sequence) SELECT 't'||n,'alice',now(),'widget','Test',n FROM generate_series(1,$1::int) n ON CONFLICT DO NOTHING`,
			`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,submitter) SELECT 'j'||n,'{"repository":"widget","task":"Test"}','succeeded',now(),now(),n,'alice' FROM generate_series(1,$1::int) n ON CONFLICT DO NOTHING`,
			`INSERT INTO factory_thread_jobs(thread_id,job_id,position) SELECT 't'||n,'j'||n,1 FROM generate_series(1,$1::int) n ON CONFLICT DO NOTHING`,
		} {
			if _, err := store.db.Exec(statement, count); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := store.db.Exec(`ANALYZE factory_threads, factory_jobs, factory_thread_jobs`); err != nil {
			t.Fatal(err)
		}
		read := func(limit int) {
			queries = 0
			page, err := reader.ListThreads(context.Background(), 0, 0, limit)
			if err != nil || len(page.Threads) != limit || page.Threads[0].LatestJob == "" {
				t.Fatalf("page of %d: got %d tickets, err %v", limit, len(page.Threads), err)
			}
		}
		read(1)
		single = queries
		read(100)
		var samples []time.Duration
		for range 9 {
			start := time.Now()
			read(100)
			samples = append(samples, time.Since(start))
		}
		slices.Sort(samples)
		t.Logf("%d tickets, 100 per page: median %s, %d queries including transaction", count, samples[4], queries)
		if queries != single || queries > 10 {
			t.Errorf("one ticket: %d queries, 100 tickets: %d", single, queries)
		}
	}
}
