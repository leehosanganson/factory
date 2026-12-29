package restjobs

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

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
	config, err := pgx.ParseConfig(os.Getenv("FACTORY_TEST_POSTGRES_URL"))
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
