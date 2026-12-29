package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

const maxSchedulesPerDispatch = 32

var allScheduleKinds = []string{"automatic", "agent", "person"}

func (s *SQLiteStore) DispatchDueScheduleOccurrences(ctx context.Context, now time.Time, limit int) error {
	return s.DispatchDueScheduleKinds(ctx, now, limit, allScheduleKinds)
}

func (s *SQLiteStore) DispatchDueScheduleKinds(ctx context.Context, now time.Time, limit int, kinds []string) error {
	if ctx == nil || limit < 1 || len(kinds) == 0 {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	if limit > maxSchedulesPerDispatch {
		limit = maxSchedulesPerDispatch
	}
	processed := make(map[string]struct{}, limit)
	for range limit {
		id, before, err := s.nextDueScheduleOccurrence(ctx, now, processed, kinds)
		if err != nil {
			return err
		}
		if !before {
			return nil
		}
		if err := s.dispatchScheduleOccurrence(ctx, now, id, kinds); err != nil {
			return err
		}
		processed[id] = struct{}{}
	}
	return nil
}

func (s *PostgresStore) DispatchDueScheduleOccurrences(ctx context.Context, now time.Time, limit int) error {
	return s.DispatchDueScheduleKinds(ctx, now, limit, allScheduleKinds)
}

func (s *PostgresStore) DispatchDueScheduleKinds(ctx context.Context, now time.Time, limit int, kinds []string) error {
	if ctx == nil || limit < 1 || len(kinds) == 0 {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	if limit > maxSchedulesPerDispatch {
		limit = maxSchedulesPerDispatch
	}
	processed := make(map[string]struct{}, limit)
	for range limit {
		id, before, err := s.nextDueScheduleOccurrence(ctx, now, processed, kinds)
		if err != nil {
			return err
		}
		if !before {
			return nil
		}
		if err := s.dispatchScheduleOccurrence(ctx, now, id, kinds); err != nil {
			return err
		}
		processed[id] = struct{}{}
	}
	return nil
}

func (s *SQLiteStore) nextDueScheduleOccurrence(ctx context.Context, now time.Time, processed map[string]struct{}, kinds []string) (string, bool, error) {
	if err := s.checkAccepting(); err != nil {
		return "", false, err
	}
	query := `SELECT id FROM factory_schedules WHERE status='active' AND (pending_occurrence_at IS NOT NULL OR next_occurrence_at<=?)`
	args := []any{now.UTC().Format(time.RFC3339Nano)}
	query += ` AND assignee_kind IN (` + strings.TrimRight(strings.Repeat("?,", len(kinds)), ",") + `)`
	for _, kind := range kinds {
		args = append(args, kind)
	}
	if len(processed) > 0 {
		query += ` AND id NOT IN (` + strings.TrimRight(strings.Repeat("?,", len(processed)), ",") + `)`
		for id := range processed {
			args = append(args, id)
		}
	}
	query += ` ORDER BY COALESCE(pending_occurrence_at,next_occurrence_at),id LIMIT 1`
	var id string
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&id); errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	} else if err != nil {
		return "", false, errors.New("check SQLite due schedules")
	}
	return id, true, nil
}

func (s *PostgresStore) nextDueScheduleOccurrence(ctx context.Context, now time.Time, processed map[string]struct{}, kinds []string) (string, bool, error) {
	if err := s.checkAccepting(); err != nil {
		return "", false, err
	}
	ids := make([]string, 0, len(processed))
	for id := range processed {
		ids = append(ids, id)
	}
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM factory_schedules WHERE status='active' AND (pending_occurrence_at IS NOT NULL OR next_occurrence_at<=$1) AND NOT (id = ANY($2::text[])) AND assignee_kind = ANY($3::text[]) ORDER BY COALESCE(pending_occurrence_at,next_occurrence_at),id LIMIT 1`, now.UTC(), ids, kinds).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, errors.New("check PostgreSQL due schedules")
	}
	return id, true, nil
}

// DispatchScheduleOccurrences commits each due occurrence together with its
// ticket and Job, or durably retains the oldest occurrence when capacity is full.
func (s *SQLiteStore) DispatchScheduleOccurrences(ctx context.Context, now time.Time, limit int) error {
	if ctx == nil || limit < 1 || limit > maxSchedulesPerDispatch {
		return ErrInvalidInput
	}
	processed := make(map[string]struct{}, limit)
	for range limit {
		id, before, err := s.nextDueScheduleOccurrence(ctx, now, processed, allScheduleKinds)
		if err != nil || !before {
			return err
		}
		if err := s.dispatchScheduleOccurrence(ctx, now, id, allScheduleKinds); err != nil {
			return err
		}
		processed[id] = struct{}{}
	}
	return nil
}

func (s *SQLiteStore) dispatchScheduleOccurrence(ctx context.Context, now time.Time, scheduleID string, kinds []string) error {
	if ctx == nil {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin SQLite schedule dispatch")
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,owner,cron,repository,task,status,revision,created_at,updated_at,next_occurrence_at,pending_occurrence_at,skipped_revision,skipped_first_at,skipped_last_at,skipped_count,assignee_kind,assignee_agent,assignee_owner,pause_reason,time_zone,(SELECT actor FROM factory_schedule_audit WHERE schedule_id=factory_schedules.id AND revision=factory_schedules.revision) FROM factory_schedules WHERE status='active' AND (pending_occurrence_at IS NOT NULL OR next_occurrence_at<=?) AND (?='' OR id=?) ORDER BY COALESCE(pending_occurrence_at,next_occurrence_at),id LIMIT 1`, now.UTC().Format(time.RFC3339Nano), scheduleID, scheduleID)
	if err != nil {
		return errors.New("read due SQLite schedules")
	}
	var schedules []Schedule
	for rows.Next() {
		schedule, e := scanSQLiteSchedule(rows)
		if e != nil {
			rows.Close()
			return errors.New("read due SQLite schedule")
		}
		schedules = append(schedules, schedule)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return errors.New("read due SQLite schedules")
	}
	if err = rows.Close(); err != nil {
		return errors.New("close due SQLite schedules")
	}
	for _, schedule := range schedules {
		// An edit may have changed the assignee since this schedule was found due.
		if !slices.Contains(kinds, schedule.Assignee.Kind) {
			return nil
		}
		reason, err := s.scheduleBlocked(ctx, tx, schedule)
		if err != nil {
			return err
		}
		if reason != "" {
			err = pauseBlockedSchedule(ctx, tx, schedule, reason, now, false)
		} else {
			err = s.dispatchSchedule(ctx, tx, s.resolve(schedule), now.UTC())
		}
		if err != nil {
			return err
		}
	}
	if len(schedules) == 0 {
		return nil
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit SQLite schedule dispatch")
	}
	return nil
}

func (s *PostgresStore) DispatchScheduleOccurrences(ctx context.Context, now time.Time, limit int) error {
	if ctx == nil || limit < 1 || limit > maxSchedulesPerDispatch {
		return ErrInvalidInput
	}
	processed := make(map[string]struct{}, limit)
	for range limit {
		id, before, err := s.nextDueScheduleOccurrence(ctx, now, processed, allScheduleKinds)
		if err != nil || !before {
			return err
		}
		if err := s.dispatchScheduleOccurrence(ctx, now, id, allScheduleKinds); err != nil {
			return err
		}
		processed[id] = struct{}{}
	}
	return nil
}

func (s *PostgresStore) dispatchScheduleOccurrence(ctx context.Context, now time.Time, scheduleID string, kinds []string) error {
	if ctx == nil {
		return ErrInvalidInput
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin PostgreSQL schedule dispatch")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, postgresStoreMigrationLock+1); err != nil {
		return errors.New("lock PostgreSQL schedule admission")
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,owner,cron,repository,task,status,revision,created_at,updated_at,next_occurrence_at,pending_occurrence_at,skipped_revision,skipped_first_at,skipped_last_at,skipped_count,assignee_kind,assignee_agent,assignee_owner,pause_reason,time_zone,(SELECT actor FROM factory_schedule_audit WHERE schedule_id=factory_schedules.id AND revision=factory_schedules.revision) FROM factory_schedules WHERE status='active' AND (pending_occurrence_at IS NOT NULL OR next_occurrence_at<=$1) AND ($2='' OR id=$2) ORDER BY COALESCE(pending_occurrence_at,next_occurrence_at),id LIMIT 1 FOR UPDATE SKIP LOCKED`, now.UTC(), scheduleID)
	if err != nil {
		return errors.New("read due PostgreSQL schedules")
	}
	var schedules []Schedule
	for rows.Next() {
		schedule, e := scanPostgresSchedule(rows)
		if e != nil {
			rows.Close()
			return errors.New("read due PostgreSQL schedule")
		}
		schedules = append(schedules, schedule)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return errors.New("read due PostgreSQL schedules")
	}
	if err = rows.Close(); err != nil {
		return errors.New("close due PostgreSQL schedules")
	}
	for _, schedule := range schedules {
		// An edit may have changed the assignee since this schedule was found due.
		if !slices.Contains(kinds, schedule.Assignee.Kind) {
			return nil
		}
		reason, err := s.scheduleBlocked(ctx, tx, schedule)
		if err != nil {
			return err
		}
		if reason != "" {
			err = pauseBlockedSchedule(ctx, tx, schedule, reason, now, true)
		} else {
			err = s.dispatchSchedule(ctx, tx, s.resolve(schedule), now.UTC())
		}
		if err != nil {
			return err
		}
	}
	if len(schedules) == 0 {
		return nil
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit PostgreSQL schedule dispatch")
	}
	return nil
}

func (s *SQLiteStore) dispatchSchedule(ctx context.Context, tx *sql.Tx, schedule Schedule, now time.Time) error {
	occurrence := schedule.nextOccurrenceAt
	if schedule.pendingOccurrenceAt != nil {
		occurrence = *schedule.pendingOccurrenceAt
	}
	if schedule.pendingOccurrenceAt == nil && occurrence.Before(now.Truncate(time.Minute)) {
		var err error
		schedule, err = skipMissedSQLiteOccurrences(ctx, tx, schedule, now)
		if err != nil {
			return err
		}
		occurrence = schedule.nextOccurrenceAt
		if occurrence.After(now) {
			return nil
		}
	}
	_, _, count, err := schedule.occurrences(occurrence.Add(-time.Minute), now)
	if err != nil {
		return err
	}
	if count == 0 {
		return nil
	}
	if held, err := scheduleHeld(ctx, tx, schedule, false); err != nil {
		return err
	} else if held {
		if schedule.pendingOccurrenceAt == nil {
			_, err = skipMissedSQLiteOccurrences(ctx, tx, schedule, now.Add(time.Minute))
		}
		return err
	}
	skipAfter := occurrence
	if schedule.pendingOccurrenceAt != nil && schedule.skippedRevision == schedule.Revision && schedule.skippedLastAt != nil {
		skipAfter = *schedule.skippedLastAt
	}
	_, lastDue, laterCount, err := schedule.occurrences(skipAfter, now)
	if err != nil {
		return err
	}
	_, admitErr := admitScheduleRun(ctx, s, tx, s.config, schedule, occurrence, scheduleOccurrenceKey(schedule.ID, schedule.Revision, occurrence), false)
	if admitErr != nil && !errors.Is(admitErr, ErrQueueFull) {
		return admitErr
	}
	pending := ""
	firstSkipped, lastSkipped := schedule.skippedFirstAt, schedule.skippedLastAt
	skippedCount, skippedRevision := schedule.skippedCount, schedule.skippedRevision
	if skippedRevision != schedule.Revision {
		firstSkipped, lastSkipped, skippedCount, skippedRevision = nil, nil, 0, schedule.Revision
	}
	if admitErr != nil {
		pending = occurrence.Format(time.RFC3339Nano)
	}
	if laterCount > 0 {
		first, _, _, err := schedule.occurrences(skipAfter, lastDue)
		if err != nil {
			return err
		}
		if firstSkipped == nil {
			firstSkipped = &first
		}
		lastSkipped, skippedCount = &lastDue, skippedCount+laterCount
	}
	next, err := schedule.NextAfter(now)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE factory_schedules SET next_occurrence_at=?,pending_occurrence_at=NULLIF(?,''),skipped_revision=?,skipped_first_at=?,skipped_last_at=?,skipped_count=? WHERE id=? AND revision=? AND status='active'`, next.Format(time.RFC3339Nano), pending, skippedRevision, nullableSQLiteTime(firstSkipped), nullableSQLiteTime(lastSkipped), skippedCount, schedule.ID, schedule.Revision)
	if err != nil {
		return errors.New("update SQLite schedule dispatch state")
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return ErrScheduleConflict
	}
	return nil
}

// scheduleHeld reports whether a due occurrence is skipped, because an earlier run still waits for an agent or for a person.
func scheduleHeld(ctx context.Context, tx *sql.Tx, schedule Schedule, postgres bool) (bool, error) {
	if waiting, err := agentRunWaiting(ctx, tx, schedule); err != nil || waiting {
		return waiting, err
	}
	ticket, err := openScheduleTicket(ctx, tx, schedule, postgres)
	return ticket != "", err
}

type scheduleTicketQuery interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// openScheduleTicket is the rule that keeps a schedule from filling the Board: while the ticket of an agent's last timed
// run is not closed, the next timed runs are skipped. It returns that ticket, or an empty ID when nothing holds the
// schedule. A Run now is told apart by its time, which is no whole minute, so its ticket never holds a schedule. Neither
// do a ticket that is gone, the ticket of a project the schedule has left, and a run from before runs had tickets.
func openScheduleTicket(ctx context.Context, query scheduleTicketQuery, schedule Schedule, postgres bool) (string, error) {
	if schedule.Assignee.Kind == "person" {
		return "", nil
	}
	timed := `occurrence_at LIKE '%:00Z'`
	if postgres {
		timed = `occurrence_at=date_trunc('minute',occurrence_at)`
	}
	var id string
	err := query.QueryRowContext(ctx, `SELECT t.id FROM (SELECT job_id FROM factory_schedule_runs WHERE schedule_id=$1 AND `+timed+` ORDER BY occurrence_at DESC LIMIT 1) last
		JOIN factory_thread_jobs m ON m.job_id=last.job_id JOIN factory_threads t ON t.id=m.thread_id WHERE t.completed_at IS NULL AND t.repository=$2`, schedule.ID, schedule.Repository).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", errors.New("read the open ticket of a schedule")
	}
	return id, nil
}

// OpenScheduleTicket returns the ticket that keeps the schedule's timed runs from starting, or an empty ID.
func (s *SQLiteStore) OpenScheduleTicket(ctx context.Context, schedule Schedule) (string, error) {
	return openScheduleTicket(ctx, s.db, schedule, false)
}

// OpenScheduleTicket returns the ticket that keeps the schedule's timed runs from starting, or an empty ID.
func (s *PostgresStore) OpenScheduleTicket(ctx context.Context, schedule Schedule) (string, error) {
	return openScheduleTicket(ctx, s.db, schedule, true)
}

// agentRunWaiting reports whether an agent schedule still has a run in the queue. A new occurrence is then skipped, so
// an agent that is away for days comes back to one run, not to a backlog that fills the queue for everyone.
// Both drivers accept numbered parameters.
func agentRunWaiting(ctx context.Context, tx *sql.Tx, schedule Schedule) (bool, error) {
	if schedule.Assignee.Kind != "agent" {
		return false, nil
	}
	var waiting bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_schedule_runs r JOIN factory_jobs j ON j.id=r.job_id WHERE r.schedule_id=$1 AND r.schedule_revision=$2 AND j.status='queued')`, schedule.ID, schedule.Revision).Scan(&waiting)
	if err != nil {
		return false, errors.New("read waiting schedule runs")
	}
	return waiting, nil
}

func skipMissedSQLiteOccurrences(ctx context.Context, tx *sql.Tx, schedule Schedule, now time.Time) (Schedule, error) {
	missedThrough := now.Truncate(time.Minute).Add(-time.Minute)
	first, last, count, err := schedule.occurrences(schedule.nextOccurrenceAt.Add(-time.Minute), missedThrough)
	if err != nil {
		return Schedule{}, err
	}
	next, err := schedule.NextAfter(missedThrough)
	if err != nil {
		return Schedule{}, err
	}
	firstSkipped, lastSkipped, total, revision := schedule.skippedFirstAt, schedule.skippedLastAt, schedule.skippedCount, schedule.skippedRevision
	if revision != schedule.Revision {
		firstSkipped, lastSkipped, total, revision = nil, nil, 0, schedule.Revision
	}
	if count > 0 {
		if firstSkipped == nil {
			firstSkipped = &first
		}
		lastSkipped, total = &last, total+count
	}
	result, err := tx.ExecContext(ctx, `UPDATE factory_schedules SET next_occurrence_at=?,skipped_revision=?,skipped_first_at=?,skipped_last_at=?,skipped_count=? WHERE id=? AND revision=? AND status='active'`, next.Format(time.RFC3339Nano), revision, nullableSQLiteTime(firstSkipped), nullableSQLiteTime(lastSkipped), total, schedule.ID, schedule.Revision)
	if err != nil {
		return Schedule{}, errors.New("record missed SQLite schedule occurrences")
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return Schedule{}, ErrScheduleConflict
	}
	schedule.nextOccurrenceAt, schedule.skippedRevision, schedule.skippedFirstAt, schedule.skippedLastAt, schedule.skippedCount = next, revision, firstSkipped, lastSkipped, total
	return schedule, nil
}

func (s *PostgresStore) dispatchSchedule(ctx context.Context, tx *sql.Tx, schedule Schedule, now time.Time) error {
	occurrence := schedule.nextOccurrenceAt
	if schedule.pendingOccurrenceAt != nil {
		occurrence = *schedule.pendingOccurrenceAt
	}
	if schedule.pendingOccurrenceAt == nil && occurrence.Before(now.Truncate(time.Minute)) {
		var err error
		schedule, err = skipMissedPostgresOccurrences(ctx, tx, schedule, now)
		if err != nil {
			return err
		}
		occurrence = schedule.nextOccurrenceAt
		if occurrence.After(now) {
			return nil
		}
	}
	_, _, count, err := schedule.occurrences(occurrence.Add(-time.Minute), now)
	if err != nil {
		return err
	}
	if count == 0 {
		return nil
	}
	if held, err := scheduleHeld(ctx, tx, schedule, true); err != nil {
		return err
	} else if held {
		if schedule.pendingOccurrenceAt == nil {
			_, err = skipMissedPostgresOccurrences(ctx, tx, schedule, now.Add(time.Minute))
		}
		return err
	}
	skipAfter := occurrence
	if schedule.pendingOccurrenceAt != nil && schedule.skippedRevision == schedule.Revision && schedule.skippedLastAt != nil {
		skipAfter = *schedule.skippedLastAt
	}
	_, lastDue, laterCount, err := schedule.occurrences(skipAfter, now)
	if err != nil {
		return err
	}
	_, admitErr := admitScheduleRun(ctx, s, tx, s.config, schedule, occurrence, scheduleOccurrenceKey(schedule.ID, schedule.Revision, occurrence), true)
	if admitErr != nil && !errors.Is(admitErr, ErrQueueFull) {
		return admitErr
	}
	var pending any
	firstSkipped, lastSkipped := schedule.skippedFirstAt, schedule.skippedLastAt
	skippedCount, skippedRevision := schedule.skippedCount, schedule.skippedRevision
	if skippedRevision != schedule.Revision {
		firstSkipped, lastSkipped, skippedCount, skippedRevision = nil, nil, 0, schedule.Revision
	}
	if admitErr != nil {
		pending = occurrence
	}
	if laterCount > 0 {
		first, _, _, err := schedule.occurrences(skipAfter, lastDue)
		if err != nil {
			return err
		}
		if firstSkipped == nil {
			firstSkipped = &first
		}
		lastSkipped, skippedCount = &lastDue, skippedCount+laterCount
	}
	next, err := schedule.NextAfter(now)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE factory_schedules SET next_occurrence_at=$1,pending_occurrence_at=$2,skipped_revision=$3,skipped_first_at=$4,skipped_last_at=$5,skipped_count=$6 WHERE id=$7 AND revision=$8 AND status='active'`, next, pending, skippedRevision, firstSkipped, lastSkipped, skippedCount, schedule.ID, schedule.Revision)
	if err != nil {
		return errors.New("update PostgreSQL schedule dispatch state")
	}
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return ErrScheduleConflict
	}
	return nil
}

func skipMissedPostgresOccurrences(ctx context.Context, tx *sql.Tx, schedule Schedule, now time.Time) (Schedule, error) {
	missedThrough := now.Truncate(time.Minute).Add(-time.Minute)
	first, last, count, err := schedule.occurrences(schedule.nextOccurrenceAt.Add(-time.Minute), missedThrough)
	if err != nil {
		return Schedule{}, err
	}
	next, err := schedule.NextAfter(missedThrough)
	if err != nil {
		return Schedule{}, err
	}
	firstSkipped, lastSkipped, total, revision := schedule.skippedFirstAt, schedule.skippedLastAt, schedule.skippedCount, schedule.skippedRevision
	if revision != schedule.Revision {
		firstSkipped, lastSkipped, total, revision = nil, nil, 0, schedule.Revision
	}
	if count > 0 {
		if firstSkipped == nil {
			firstSkipped = &first
		}
		lastSkipped, total = &last, total+count
	}
	result, err := tx.ExecContext(ctx, `UPDATE factory_schedules SET next_occurrence_at=$1,skipped_revision=$2,skipped_first_at=$3,skipped_last_at=$4,skipped_count=$5 WHERE id=$6 AND revision=$7 AND status='active'`, next, revision, firstSkipped, lastSkipped, total, schedule.ID, schedule.Revision)
	if err != nil {
		return Schedule{}, errors.New("record missed PostgreSQL schedule occurrences")
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return Schedule{}, ErrScheduleConflict
	}
	schedule.nextOccurrenceAt, schedule.skippedRevision, schedule.skippedFirstAt, schedule.skippedLastAt, schedule.skippedCount = next, revision, firstSkipped, lastSkipped, total
	return schedule, nil
}

func normalizeScheduleRequest(schedule Schedule, maxTaskBytes int) (Request, error) {
	_, request, err := normalizeAdmission("schedule:"+schedule.ID, Request{Repository: schedule.Repository, Task: schedule.Task, Agent: schedule.Assignee.Agent}, maxTaskBytes)
	return request, err
}

func scheduleOccurrenceKey(id string, revision int64, occurrence time.Time) string {
	return fmt.Sprintf("schedule:%s:%d:%s", id, revision, occurrence.UTC().Format(time.RFC3339))
}

// scheduleRunNowKey is nanosecond-precise so each explicit run gets its own identity.
func scheduleRunNowKey(id string, revision int64, now time.Time) string {
	return fmt.Sprintf("schedule-run-now:%s:%d:%d", id, revision, now.UTC().UnixNano())
}
func nullableSQLiteTime(value *time.Time) any {
	if value == nil {
		return nil
	}
	return value.UTC().Format(time.RFC3339Nano)
}

func scheduleCronDayMatches(cron scheduleCron, day time.Time) bool {
	if !cron.month.values[int(day.Month())] {
		return false
	}
	dom, dow := cron.dom.values[day.Day()], cron.dow.values[int(day.Weekday())]
	if !cron.dom.wildcard && !cron.dow.wildcard {
		return dom || dow
	}
	if cron.dom.wildcard {
		return dow
	}
	return dom
}

func sortedCronValues(field cronField) []int {
	values := make([]int, 0, len(field.values))
	for value := range field.values {
		values = append(values, value)
	}
	sort.Ints(values)
	return values
}

// countScheduleOccurrences returns the first and last moments the cron runs after after and through through, and how many.
func countScheduleOccurrences(expression string, zone *time.Location, after, through time.Time) (time.Time, time.Time, int64, error) {
	cron, err := parseScheduleCron(expression)
	if err != nil {
		return time.Time{}, time.Time{}, 0, ErrInvalidInput
	}
	if !through.After(after) {
		return time.Time{}, time.Time{}, 0, nil
	}
	var first, last time.Time
	var count int64
	minuteValues := sortedCronValues(cron.minute)
	hourValues := sortedCronValues(cron.hour)
	perDay := int64(len(minuteValues) * len(hourValues))
	at := func(day time.Time, hour, minute int) time.Time {
		return scheduleMoment(day.Add(time.Duration(hour)*time.Hour+time.Duration(minute)*time.Minute), zone)
	}
	// One day more: a clock set back over midnight shows an earlier day again.
	lastDay := dayOf(onClock(through.In(zone))).Add(eventDay)
	for day := dayOf(onClock(after.In(zone))); !day.After(lastDay); day = day.Add(eventDay) {
		if !scheduleCronDayMatches(cron, day) {
			continue
		}
		dayFirst := at(day, hourValues[0], minuteValues[0])
		dayLast := at(day, hourValues[len(hourValues)-1], minuteValues[len(minuteValues)-1])
		if dayFirst.After(through) || !dayLast.After(after) {
			continue
		}
		// On a day of 24 hours every time comes once, so there is no need to look at each.
		whole := at(day.Add(eventDay), 0, 0).Sub(at(day, 0, 0)) == eventDay
		if whole && dayFirst.After(after) && !dayLast.After(through) && dayFirst.After(last) {
			if count == 0 {
				first = dayFirst
			}
			last, count = dayLast, count+perDay
			continue
		}
		for _, hour := range hourValues {
			for _, minute := range minuteValues {
				candidate := at(day, hour, minute)
				if !candidate.After(after) || candidate.After(through) || !candidate.After(last) {
					continue
				}
				if count == 0 {
					first = candidate
				}
				last, count = candidate, count+1
			}
		}
	}
	return first, last, count, nil
}

// Tickets and Jobs share the listing sequence. A ticket stays linked even after an agent starts it.
const scheduleRunsQuery = `SELECT r.occurrence_at,COALESCE(j.id,''),COALESCE(j.status,'ticket'),
 COALESCE(j.created_at,t.created_at),COALESCE(j.updated_at,t.created_at),COALESCE(j.queue_sequence,t.list_sequence),COALESCE(t.id,'')
 FROM factory_schedule_runs r LEFT JOIN factory_jobs j ON j.id=r.job_id LEFT JOIN factory_thread_jobs m ON m.job_id=r.job_id
 LEFT JOIN factory_threads t ON t.id=COALESCE(r.thread_id,m.thread_id)`

// scheduleTickets is what a store does for the ticket of one run.
type scheduleTickets interface {
	insertTicket(ctx context.Context, tx *sql.Tx, threadID, principalID string, ticket Ticket) error
	admitMemberTx(ctx context.Context, tx *sql.Tx, threadID, submitter, starter string, request Request, position int) (string, error)
	notifyAssignedTx(ctx context.Context, tx *sql.Tx, threadID, actorID, owner string, postgres bool) error
}

// admitScheduleRun makes the ticket of one run. A teammate gets it to do, and an agent starts on it at once. The
// ticket, its Job, the notice and the run commit together. No public Thread key is consumed.
func admitScheduleRun(ctx context.Context, store scheduleTickets, tx *sql.Tx, config Config, schedule Schedule, occurrence time.Time, key string, postgres bool) (ScheduleRun, error) {
	id, err := newJobID()
	if err != nil {
		return ScheduleRun{}, err
	}
	run := ScheduleRun{ThreadID: id, Status: "ticket", OccurrenceAt: occurrence, CreatedAt: occurrence, UpdatedAt: occurrence}
	ticket := Ticket{Repository: schedule.Repository, Task: schedule.Task, Owner: schedule.Assignee.Owner, Sessions: schedule.ticketSessions}
	var at any = occurrence.UTC()
	if !postgres {
		at = occurrence.UTC().Format(time.RFC3339Nano)
	}
	if schedule.Assignee.Kind == "person" {
		if err := store.insertTicket(ctx, tx, id, schedule.Owner, ticket); err != nil {
			return ScheduleRun{}, err
		}
		// Work that comes due is news to its owner too, also when they made the schedule. Only the person who pressed Run
		// now already knows.
		if err := store.notifyAssignedTx(ctx, tx, id, schedule.startedBy, ticket.Owner, postgres); err != nil {
			return ScheduleRun{}, errors.New("record schedule ticket notice")
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_schedule_runs(schedule_id,occurrence_at,schedule_revision,thread_id) VALUES($1,$2,$3,$4)`, schedule.ID, at, schedule.Revision, id); err != nil {
			return ScheduleRun{}, errors.New("persist schedule ticket provenance")
		}
		return run, nil
	}
	request, err := normalizeScheduleRequest(schedule, config.MaxTaskBytes)
	if err != nil {
		return ScheduleRun{}, err
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		return ScheduleRun{}, ErrInvalidInput
	}
	// A full queue only delays the run, and the caller then commits, so nothing may be written before this.
	if err := checkQueueCapacityTx(ctx, tx, config); err != nil {
		return ScheduleRun{}, err
	}
	if err := store.insertTicket(ctx, tx, id, schedule.Owner, ticket); err != nil {
		return ScheduleRun{}, err
	}
	if run.JobID, err = store.admitMemberTx(ctx, tx, id, schedule.Owner, schedule.ticketOwner, request, 1); err != nil {
		return ScheduleRun{}, err
	}
	run.Status = StatusQueued
	if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET agent=$1 WHERE id=$2`, cmp.Or(request.Agent, AgentAutomatic), id); err != nil {
		return ScheduleRun{}, errors.New("persist schedule ticket agent")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_job_idempotency(principal_id,key,job_id,request_json) VALUES($1,$2,$3,$4)`, schedule.Owner, key, run.JobID, string(encoded)); err != nil {
		return ScheduleRun{}, errors.New("persist scheduled Job identity")
	}
	// The run names its Job, as runs did before they had tickets. The ticket is the Thread of that Job.
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_schedule_runs(schedule_id,occurrence_at,schedule_revision,job_id) VALUES($1,$2,$3,$4)`, schedule.ID, at, schedule.Revision, run.JobID); err != nil {
		return ScheduleRun{}, errors.New("persist schedule run provenance")
	}
	return run, nil
}
