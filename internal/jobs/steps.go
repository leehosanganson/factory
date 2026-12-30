package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
	"unicode"
)

type Step struct {
	Conflict string    `json:"conflict,omitempty"`
	Code     string    `json:"code"`
	At       time.Time `json:"at"`
}

func (s Step) Valid() bool {
	if s.Conflict != "" && (s.Code != "updating" || len(s.Conflict) > 255 || strings.ContainsAny(s.Conflict, "/\\") || strings.IndexFunc(s.Conflict, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0) {
		return false
	}
	switch s.Code {
	case "updating", "checking", "reading", "editing", "running", "testing", "searching", "planning", "helping", "working", "thinking":
		return !s.At.IsZero()
	}
	return false
}

func addStep(steps []Step, step Step) []Step {
	if n := len(steps); n > 0 && steps[n-1].Code == step.Code {
		steps[n-1] = step
		return steps
	}
	steps = append(steps, step)
	return steps[max(0, len(steps)-20):]
}

func (m *LocalManager) RecordStepForAttempt(a AttemptHandle, step Step) error {
	if !step.Valid() {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, err := m.ownsAttemptLocked(a)
	if err != nil {
		return err
	}
	entry.snapshot.Steps = addStep(entry.snapshot.Steps, step)
	m.touchJobLocked(entry)
	return nil
}

func (s *PostgresStore) RecordStepForAttempt(a AttemptHandle, step Step) error {
	if !step.Valid() {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return writeStep(ctx, tx, a.JobID, step)
}

func (s *SQLiteStore) RecordStepForAttempt(a AttemptHandle, step Step) error {
	if !step.Valid() {
		return ErrInvalidInput
	}
	tx, ctx, cancel, err := s.beginAttemptTx(a)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	return writeStep(ctx, tx, a.JobID, step)
}

func writeStep(ctx context.Context, tx *sql.Tx, id string, step Step) error {
	var steps stepList
	err := tx.QueryRowContext(ctx, `SELECT steps FROM factory_job_steps WHERE job_id=$1`, id).Scan(&steps)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	data, err := json.Marshal(addStep(steps, step))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_job_steps(job_id,steps) VALUES($1,$2) ON CONFLICT(job_id) DO UPDATE SET steps=excluded.steps`, id, string(data))
	if err != nil {
		return err
	}
	return tx.Commit()
}

type stepList []Step

func (s *stepList) Scan(value any) error {
	if value == nil {
		return nil
	}
	raw, ok := value.(string)
	if !ok || json.Unmarshal([]byte(raw), s) != nil || len(*s) > 20 {
		return ErrInvalidInput
	}
	for _, step := range *s {
		if !step.Valid() {
			return ErrInvalidInput
		}
	}
	return nil
}
