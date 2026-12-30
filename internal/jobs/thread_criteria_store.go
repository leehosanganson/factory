package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

var errCriteria = errors.New("ticket criteria unavailable")

func (s sqlAssetIDs) ThreadCriteria(ctx context.Context, id string) ([]Criterion, error) {
	return readCriteria(ctx, s.db, id)
}

func readCriteria(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, id string) ([]Criterion, error) {
	rows, err := q.QueryContext(ctx, `SELECT id,text,position,checked,COALESCE(checked_by,''),COALESCE(checked_by_kind,''),COALESCE(checked_at,0),revision,created_by,created_by_kind,created_at,updated_at FROM factory_thread_criteria WHERE thread_id=$1 ORDER BY position`, id)
	if err != nil {
		return nil, errCriteria
	}
	defer rows.Close()
	var lines []Criterion
	for rows.Next() {
		var c Criterion
		var checked, created, updated int64
		if err := rows.Scan(&c.ID, &c.Text, &c.position, &c.Checked, &c.CheckedBy, &c.CheckedByKind, &checked, &c.Revision, &c.createdBy, &c.createdByKind, &created, &updated); err != nil {
			return nil, errCriteria
		}
		if c.Checked {
			c.CheckedAt = time.UnixMicro(checked).UTC()
		}
		c.createdAt = time.UnixMicro(created).UTC()
		c.updatedAt = time.UnixMicro(updated).UTC()
		lines = append(lines, c)
	}
	if rows.Err() != nil {
		return nil, errCriteria
	}
	return lines, nil
}

func listCriteriaSummaries(ctx context.Context, tx *sql.Tx, threads []ThreadSummary) error {
	if len(threads) == 0 {
		return nil
	}
	var args []any
	var slots []string
	index := make(map[string]int, len(threads))
	for i, t := range threads {
		args = append(args, t.ID)
		slots = append(slots, "$"+strconv.Itoa(i+1))
		index[t.ID] = i
	}
	rows, err := tx.QueryContext(ctx, `SELECT thread_id,count(*),count(*) FILTER (WHERE NOT checked) FROM factory_thread_criteria WHERE thread_id IN (`+strings.Join(slots, ",")+`) GROUP BY thread_id`, args...)
	if err != nil {
		return errCriteria
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var s CriteriaSummary
		if rows.Scan(&id, &s.Total, &s.Open) != nil {
			return errCriteria
		}
		threads[index[id]].CriteriaSummary = &s
	}
	if rows.Err() != nil {
		return errCriteria
	}
	return nil
}

func insertCriteria(ctx context.Context, tx *sql.Tx, id, person, agent string, input []string) error {
	lines, err := initialCriteria(input, person, agent)
	if err != nil {
		return err
	}
	for _, line := range lines {
		if err := insertCriterion(ctx, tx, id, line); err != nil {
			return err
		}
	}
	return nil
}

func insertCriterion(ctx context.Context, tx *sql.Tx, id string, c Criterion) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_criteria(id,thread_id,text,position,checked,revision,created_by,created_by_kind,created_at,updated_at) VALUES($1,$2,$3,$4,false,1,$5,$6,$7,$7)`, c.ID, id, c.Text, c.position, c.createdBy, c.createdByKind, c.createdAt.UnixMicro())
	if err != nil {
		return errCriteria
	}
	return nil
}

func changeCriterion(actor string, change CriterionChange, result *Criterion) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		lines, err := readCriteria(ctx, tx, id)
		if err != nil {
			return err
		}
		next, line, err := change.apply(slices.Clone(lines), actor)
		*result = line
		if err != nil {
			return err
		}
		if change.Delete {
			if _, err := tx.ExecContext(ctx, `DELETE FROM factory_thread_criteria WHERE id=$1`, line.ID); err != nil {
				return errCriteria
			}
			return markThreadChanged(ctx, tx, id, change.changer(actor))
		}
		if slices.Equal(next, lines) {
			return nil
		}
		for _, c := range next {
			i := criterionIndex(lines, c.ID)
			if i < 0 {
				if err := insertCriterion(ctx, tx, id, c); err != nil {
					return err
				}
				continue
			}
			if lines[i] == c {
				continue
			}
			var stamp any
			if c.Checked {
				stamp = c.CheckedAt.UnixMicro()
			}
			if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_criteria SET text=$1,position=$2,checked=$3,checked_by=NULLIF($4,''),checked_by_kind=NULLIF($5,''),checked_at=$6,revision=$7,updated_at=$8 WHERE id=$9`, c.Text, c.position, c.Checked, c.CheckedBy, c.CheckedByKind, stamp, c.Revision, c.updatedAt.UnixMicro(), c.ID); err != nil {
				return errCriteria
			}
		}
		return markThreadChanged(ctx, tx, id, change.changer(actor))
	}
}

func (s *SQLiteStore) ChangeCriterionAs(id, actor string, operator bool, change CriterionChange) (Criterion, error) {
	var line Criterion
	_, err := s.changeThreadAs(id, actor, operator, changeCriterion(actor, change, &line))
	return line, err
}
func (s *PostgresStore) ChangeCriterionAs(id, actor string, operator bool, change CriterionChange) (Criterion, error) {
	var line Criterion
	_, err := s.changeThreadAs(id, actor, operator, false, func(ctx context.Context, tx *sql.Tx, id string) error {
		if err := changeCriterion(actor, change, &line)(ctx, tx, id); err != nil || !change.Delete {
			return err
		}
		snap, err := s.threadMembersTx(ctx, tx, id, "")
		if err != nil || snap.hasCriteria || len(snap.Steps) == 0 {
			return err
		}
		step := snap.Steps[len(snap.Steps)-1]
		if step.Checker == SkipStep || step.Checker == OwnerStep || step.finished {
			return nil
		}
		if step.Kind == "check" {
			if step.State != StatusQueued {
				return nil
			}
			// Claims lock the job first. Never withdraw a running Check.
			var status Status
			if err := tx.QueryRowContext(ctx, `SELECT status FROM factory_jobs WHERE id=$1 FOR UPDATE NOWAIT`, step.JobID).Scan(&status); err != nil || status != StatusQueued {
				return err
			}
		}
		return s.editStepTx(ctx, tx, snap, actor, actor, "check", step.Checker, SkipStep)
	})
	return line, err
}
