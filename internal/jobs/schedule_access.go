package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrScheduleBlocked means someone the schedule needs may not open its project, so it cannot run now.
var ErrScheduleBlocked = errors.New("schedule's owner or assignee may not open its project")

// SchedulePauseReason is why Factory itself paused a schedule. It is empty when a person did, and any later change by
// a person clears it.
type SchedulePauseReason string

const (
	PauseOwnerAccess    SchedulePauseReason = "owner_access"
	PauseAssigneeAccess SchedulePauseReason = "assignee_access"
)

// Reason is the text people read.
func (r SchedulePauseReason) Reason() string {
	switch r {
	case PauseOwnerAccess:
		return "The owner can no longer open this project."
	case PauseAssigneeAccess:
		return "The assignee can no longer open this project."
	}
	return ""
}

// scheduleAuditFactory is the actor of a pause that no person asked for.
const scheduleAuditFactory = "factory"

// scheduleBlocked returns why a schedule may not run now. It is read in the transaction that would run it.
func (p *projectAdmin) scheduleBlocked(ctx context.Context, tx *sql.Tx, schedule Schedule) (SchedulePauseReason, error) {
	rule, err := p.readProjectRule(ctx, tx)
	switch {
	case err != nil:
		return "", err
	case !rule.access.Limited(schedule.Repository):
		return "", nil
	case rule.people == nil:
		// Without the admin's name an admin's schedule would look blocked.
		return "", errProjectAccessUnavailable
	case !rule.mayOpen(schedule.Owner, schedule.Repository):
		return PauseOwnerAccess, nil
	case schedule.Assignee.Kind == "person" && !rule.mayOpen(schedule.Assignee.Owner, schedule.Repository):
		return PauseAssigneeAccess, nil
	}
	return "", nil
}

// pauseBlockedSchedule pauses a due schedule as a person would. It stays paused when the access comes back, until a
// person resumes it.
func pauseBlockedSchedule(ctx context.Context, tx *sql.Tx, schedule Schedule, reason SchedulePauseReason, now time.Time, postgres bool) error {
	next, err := NextScheduleOccurrence(schedule.Cron, now)
	if err != nil {
		return err
	}
	stamp := func(at time.Time) any {
		if postgres {
			return at.UTC()
		}
		return at.UTC().Format(time.RFC3339Nano)
	}
	at, revision := stamp(time.Now()), schedule.Revision+1
	result, err := tx.ExecContext(ctx, `UPDATE factory_schedules SET status='paused',pause_reason=$1,revision=$2,updated_at=$3,next_occurrence_at=$4,pending_occurrence_at=NULL,skipped_revision=$2,skipped_first_at=NULL,skipped_last_at=NULL,skipped_count=0 WHERE id=$5 AND revision=$6 AND status='active'`,
		reason, revision, at, stamp(next), schedule.ID, schedule.Revision)
	if err != nil {
		return errors.New("pause blocked schedule")
	}
	if changed, err := result.RowsAffected(); err != nil || changed != 1 {
		return ErrScheduleConflict
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_schedule_audit(schedule_id,revision,creator,actor,action,occurred_at) VALUES($1,$2,$3,$4,$5,$6)`,
		schedule.ID, revision, schedule.Owner, scheduleAuditFactory, SchedulePauseAction, at); err != nil {
		return errors.New("record blocked schedule audit")
	}
	return nil
}
