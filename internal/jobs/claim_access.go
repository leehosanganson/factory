package restjobs

import (
	"context"
	"database/sql"
	"errors"
)

const (
	refusedRunEvent    = "Job not started, because its person can no longer open the project"
	refusedRunEvidence = `{"checks":[],"limitations":[],"failure":"` + string(FailureAccess) + `"}`
)

// runRefuser ends a queued run that may never start. The run fails, because "stopped" means a person stopped it and
// carries no reason.
type runRefuser interface {
	refuseRunTx(ctx context.Context, tx *sql.Tx, id string) error
}

// nextRun picks the run to hand out, in the transaction that claims it. next returns the first queued run the claim can
// take after a queue position. A run whose person may not open its project any more ends as failed. A run of a limited
// project stays queued unless the claim is sandboxed. Neither holds up the runs behind it. The memory store needs none
// of this, because it cannot limit a project.
func (p *projectAdmin) nextRun(ctx context.Context, tx *sql.Tx, store runRefuser, sandboxed bool, next func(after int64) (string, int64, error)) (string, error) {
	var rule *projectRule
	after := int64(-1)
	for {
		id, sequence, err := next(after)
		if err != nil {
			return "", err
		}
		if rule == nil {
			read, err := p.readProjectRule(ctx, tx)
			if err != nil {
				return "", err
			}
			rule = &read
		}
		if _, ok := store.(*PostgresStore); ok {
			allowed, err := taskClaimAllowed(ctx, tx, rule, id)
			if err != nil {
				return "", err
			}
			if !allowed {
				if err := store.refuseRunTx(ctx, tx, id); err != nil {
					return "", err
				}
				after = sequence
				continue
			}
		}
		if rule.access.AllOpen {
			return id, nil
		}
		_, postgres := store.(*PostgresStore)
		person, project, others, err := runProjects(ctx, tx, id, postgres)
		if err != nil {
			return "", err
		}
		switch {
		// A Worker process that claims from the database itself does not know the admin. It leaves such a run alone, and
		// as it is never sandboxed it could not take one of a limited project either.
		case rule.people == nil && rule.access.Limited(append(others, project)...):
		case !rule.mayOpen(person, append(others, project)...):
			if err := store.refuseRunTx(ctx, tx, id); err != nil {
				return "", err
			}
		case sandboxed || !rule.access.Limited(project):
			return id, nil
		}
		after = sequence
	}
}

// runProjects returns the person a run is for, its project, and those of the ticket it works on or answers.
func runProjects(ctx context.Context, tx *sql.Tx, id string, postgres bool) (person, project string, others []string, err error) {
	sqlProject := sqliteProjectSQL
	if postgres {
		sqlProject = postgresProjectSQL
	}
	var thread sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT j.submitter,COALESCE(`+sqlProject.runProject("j")+`,''),
		COALESCE((SELECT thread_id FROM factory_thread_jobs WHERE job_id=j.id),(SELECT thread_id FROM factory_agent_replies WHERE job_id=j.id))
		FROM factory_jobs j WHERE j.id=$1`, id).Scan(&person, &project, &thread); err != nil {
		return "", "", nil, errors.New("read queued run")
	}
	if thread.Valid {
		others, err = threadProjects(ctx, tx, thread.String, postgres)
	}
	return person, project, others, err
}
