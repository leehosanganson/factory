package restjobs

import (
	"context"
	"errors"
	"time"
)

const (
	// MaxPastTickets is how many finished tickets a run gets, the newest ones.
	MaxPastTickets = 50
	// MaxPastTicketBytes is for the text of one ticket: half for what was asked and half for the answer.
	MaxPastTicketBytes = 8 << 10
	// MaxPastTicketsBytes is for all of them together, as they are written in the claim.
	MaxPastTicketsBytes = 256 << 10
)

// PastTicket is a finished ticket, for a run of the same project.
type PastTicket struct {
	ThreadID, Submitter, Owner string
	Finished                   time.Time
	// Task is what was asked. Only its beginning is read, which is longer than a run gets.
	Task string
	// Answer is of the last run that succeeded, and Question is what that run asked at its end. Both can be empty.
	Answer, Question string
}

// pastTicketsSQL takes the folders, the job, the ticket and both limits. A ticket that began with a run can have its project only
// there. OFFSET 0 keeps PostgreSQL from reading every run first: it goes down the index until it has enough tickets.
const pastTicketsSQL = `SELECT t.id,t.submitter,COALESCE(t.owner,''),t.completed_at,left(COALESCE(first.request_json::jsonb->>'task',t.task),$5),COALESCE(last.answer,''),COALESCE(last.question,'')
	FROM (SELECT * FROM factory_threads t WHERE t.completed_at IS NOT NULL AND t.id<>$3
  AND (t.github_issue='' OR t.initial_job_id IS NOT NULL)
		AND t.id IS DISTINCT FROM (SELECT thread_id FROM factory_thread_jobs WHERE job_id=$2)
		AND (t.repository='' AND t.initial_job_id IS NOT NULL OR t.repository IN (SELECT jsonb_array_elements_text($1::jsonb)))
		AND NOT EXISTS (SELECT 1 FROM factory_thread_jobs run JOIN factory_jobs named ON named.id=run.job_id
			WHERE run.thread_id=t.id AND named.request_json::jsonb->>'repository' NOT IN (SELECT jsonb_array_elements_text($1::jsonb)) OFFSET 0)
		ORDER BY t.completed_at DESC,t.id LIMIT $4) t
	LEFT JOIN factory_jobs first ON first.id=t.initial_job_id
	LEFT JOIN LATERAL (SELECT e.evidence_json::jsonb->>'reply' AS answer,e.evidence_json::jsonb->'awaiting_answer'->>'question' AS question
		FROM factory_thread_jobs run JOIN factory_jobs j ON j.id=run.job_id LEFT JOIN factory_job_verification_evidence e ON e.job_id=j.id
		WHERE run.thread_id=t.id AND j.status='succeeded' ORDER BY run.position DESC LIMIT 1) last ON true
	ORDER BY t.completed_at DESC,t.id`

// PastTickets are the newest tickets that a person closed or approved, as DeriveThreadState says done, and whose runs
// all name one of folders. The ticket of jobID and the one with the ID threadID are left out. It checks no access.
func (s *PostgresStore) PastTickets(ctx context.Context, folders []string, jobID, threadID string) ([]PastTicket, error) {
	list, err := OpenProjects{Aliases: folders}.param()
	if err != nil {
		return nil, err
	}
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, projectAccessTimeout)
	defer cancel()
	rows, err := s.db.QueryContext(ctx, pastTicketsSQL, list, jobID, threadID, MaxPastTickets, MaxPastTicketBytes)
	if err != nil {
		return nil, errors.New("read PostgreSQL past tickets")
	}
	defer rows.Close()
	var tickets []PastTicket
	for rows.Next() {
		var ticket PastTicket
		if err := rows.Scan(&ticket.ThreadID, &ticket.Submitter, &ticket.Owner, &ticket.Finished, &ticket.Task, &ticket.Answer, &ticket.Question); err != nil {
			return nil, errors.New("read PostgreSQL past tickets")
		}
		tickets = append(tickets, ticket)
	}
	if rows.Err() != nil {
		return nil, errors.New("read PostgreSQL past tickets")
	}
	return tickets, nil
}
