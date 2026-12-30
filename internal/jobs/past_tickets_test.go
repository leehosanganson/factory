package restjobs

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

type pastTicketsTest struct {
	*testing.T
	store *PostgresStore
	runs  int
}

// ticket makes one with a run for each answer. A run whose answer is "failed" fails.
func (test *pastTicketsTest) ticket(folder, task string, answers ...string) string {
	test.Helper()
	test.runs++
	thread, _, err := test.store.AdmitSessionThreadAs(fmt.Sprintf("ticket-%d", test.runs), "alice", Request{Repository: folder, Task: task})
	if err != nil {
		test.Fatal(err)
	}
	for i, answer := range answers {
		if i > 0 {
			test.runs++
			if _, _, _, err := test.store.AdmitThreadJobAs(thread.Thread.ID, fmt.Sprintf("run-%d", test.runs), "alice", Request{Repository: folder, Task: "Go on"}); err != nil {
				test.Fatal(err)
			}
		}
		test.runs++
		claim, err := test.store.ClaimRemoteAttempt(test.Context(), fmt.Sprintf("claim-%d", test.runs), "worker", "boot", []string{"widget", "other"}, true)
		if err != nil {
			test.Fatal(err)
		}
		status, evidence := StatusSucceeded, VerificationEvidence{Reply: answer}
		if answer == "failed" {
			status = StatusFailed
		}
		if err := test.store.FinishRemoteAttempt(claim.Attempt, status, evidence); err != nil {
			test.Fatal(err)
		}
	}
	return thread.Thread.ID
}

func (test *pastTicketsTest) done(id string) string {
	test.Helper()
	if _, err := test.store.CompleteThreadAs(id, "alice", false); err != nil {
		test.Fatal(err)
	}
	return id
}

func (test *pastTicketsTest) want(step string, folders []string, jobID, threadID string, ids ...string) []PastTicket {
	test.Helper()
	tickets, err := test.store.PastTickets(test.Context(), folders, jobID, threadID)
	if err != nil {
		test.Fatal(err)
	}
	var got []string
	for _, ticket := range tickets {
		got = append(got, ticket.ThreadID)
	}
	if !slices.Equal(got, ids) {
		test.Errorf("%s: %v, want %v", step, got, ids)
	}
	return tickets
}

func TestPostgresPastTickets(t *testing.T) {
	test := &pastTicketsTest{T: t, store: postgresTicketStore(t)}
	both := []string{"widget", "other"}
	test.ticket("widget", "Ready for review", "Done?")
	test.ticket("widget", "It failed", "failed")
	paint := test.done(test.ticket("widget", "Choose the paint\n\nFor the kitchen", "Blue", "Sage green", "failed"))
	other := test.done(test.ticket("other", "Call the plumber", "Called"))
	plain, _, err := test.store.CreateTicketAs("plain", "alice", Ticket{Repository: "widget", Task: "Buy a brush"})
	if err != nil {
		t.Fatal(err)
	}
	test.done(plain.Thread.ID)
	open, _, err := test.store.CreateTicketAs("open", "alice", Ticket{Repository: "widget", Task: "Not done"})
	if err != nil {
		t.Fatal(err)
	}

	// The ticket closed last is first. One that is ready, failed or not started is not there.
	tickets := test.want("two folders", both, "", "", plain.Thread.ID, other, paint)
	if got := tickets[2]; got.Task != "Choose the paint\n\nFor the kitchen" || got.Answer != "Sage green" || got.Submitter != "alice" || got.Finished.IsZero() {
		t.Errorf("the ticket is %+v, want the first request and the last answer of a run that succeeded", got)
	}
	if got := tickets[0]; got.Task != "Buy a brush" || got.Answer != "" {
		t.Errorf("a ticket without a run is %+v", got)
	}
	test.want("one folder", []string{"widget"}, "", "", plain.Thread.ID, paint)
	test.want("no folder", []string{}, "", "")
	test.want("a mention on a ticket", both, "", plain.Thread.ID, other, paint)
	paintThread, err := test.store.GetThread(paint)
	if err != nil {
		t.Fatal(err)
	}
	test.want("a run of a ticket", both, paintThread.Jobs[0].ID, open.Thread.ID, plain.Thread.ID, other)
}

// Only the newest tickets come, and only the beginning of a long request. The newest-first index finds them.
// With fewer rows, reading a whole table costs PostgreSQL about as much as the indexes, and its choice says nothing.
func TestPostgresPastTicketsAreBounded(t *testing.T) {
	store := postgresTicketStore(t)
	for _, statement := range []string{
		`INSERT INTO factory_threads(id,submitter,created_at,repository,task,completed_at,completed_by) SELECT 'made-'||n,'alice',now(),'widget',repeat('é',9000),now()-n*interval '1 minute','alice' FROM generate_series(1,9000) n`,
		`INSERT INTO factory_jobs(id,request_json,status,created_at,updated_at,queue_sequence,submitter) SELECT 'job-'||n,'{"repository":"widget","task":"Go on"}','succeeded',now(),now(),n,'alice' FROM generate_series(1,18000) n`,
		`INSERT INTO factory_thread_jobs(thread_id,job_id,position) SELECT 'made-'||(n+1)/2,'job-'||n,2-n%2 FROM generate_series(1,18000) n`,
		`INSERT INTO factory_job_verification_evidence(job_id,evidence_json,updated_at) SELECT 'job-'||n,'{"checks":[],"limitations":[],"reply":"Answer '||n||'"}',now() FROM generate_series(1,18000) n`,
		`ANALYZE factory_threads, factory_jobs, factory_thread_jobs, factory_job_verification_evidence`,
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	test := &pastTicketsTest{T: t, store: store}
	var newest []string
	for n := range MaxPastTickets {
		newest = append(newest, fmt.Sprintf("made-%d", n+1))
	}
	if tickets := test.want("many", []string{"widget"}, "", "", newest...); len(tickets) == 0 || tickets[0].Task != strings.Repeat("é", MaxPastTicketBytes) || tickets[1].Answer != "Answer 4" {
		t.Error("the tickets are not the beginning of the request and the last answer")
	}
	list, _ := json.Marshal([]string{"widget"})
	rows, err := store.db.Query(`EXPLAIN `+pastTicketsSQL, string(list), "", "", MaxPastTickets, MaxPastTicketBytes)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	if rows.Err() != nil || !strings.Contains(plan.String(), "factory_threads_finished_idx") || strings.Contains(plan.String(), "Seq Scan") {
		t.Errorf("plan:\n%s", plan.String())
	}
}
