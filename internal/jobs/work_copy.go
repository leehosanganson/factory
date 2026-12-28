package restjobs

import (
	"context"
	"time"
)

type WorkCopy struct {
	Base     string `json:"base,omitempty"`
	Commit   string `json:"commit,omitempty"`
	LeftOut  int    `json:"left_out,omitempty"`
	TooLarge bool   `json:"too_large,omitempty"`
}

func (s sqlFiles) RecordCopy(ctx context.Context, id string, c WorkCopy) error {
	if c.LeftOut < 0 || ((c.Base != "" || c.Commit != "") && (!validCommitID(c.Base) || !validCommitID(c.Commit))) {
		return ErrInvalidInput
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO factory_work_copies(job_id,base_commit,original_commit,left_out,too_large) VALUES($1,$2,$3,$4,$5) ON CONFLICT(job_id) DO UPDATE SET base_commit=excluded.base_commit,original_commit=excluded.original_commit,left_out=excluded.left_out,too_large=excluded.too_large`, id, c.Base, c.Commit, c.LeftOut, c.TooLarge)
	return err
}
func (s sqlFiles) WorkCopies(ctx context.Context, ids []string) (map[string]WorkCopy, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	params, args := jobIDParams(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT job_id,base_commit,original_commit,left_out,too_large FROM factory_work_copies WHERE job_id IN (`+params+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]WorkCopy)
	for rows.Next() {
		var id string
		var c WorkCopy
		if err := rows.Scan(&id, &c.Base, &c.Commit, &c.LeftOut, &c.TooLarge); err != nil {
			return nil, err
		}
		result[id] = c
	}
	return result, rows.Err()
}

// Use the current completion time, not the date the copy arrived. Reopening clears it.
func (s sqlFiles) ExpireCopies(ctx context.Context, cutoff time.Time) error {
	var stamp any = cutoff
	if !s.postgres {
		stamp = cutoff.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE factory_files SET state='deleted',changed_us=0 WHERE state='ready' AND job_id IN (
 SELECT c.job_id FROM factory_work_copies c JOIN (SELECT job_id,thread_id FROM factory_thread_jobs UNION ALL SELECT job_id,thread_id FROM factory_agent_replies) j ON j.job_id=c.job_id JOIN factory_threads t ON t.id=j.thread_id
 WHERE c.base_commit<>'' AND t.completed_at<=$1)`, stamp)
	return err
}
