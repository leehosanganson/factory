package restjobs

import (
	"context"
	"maps"
	"slices"
)

// InterruptedIDs lists only runs that need inspection, independent of the recent jobs window.
func (s *SQLiteStore) InterruptedIDs(ctx context.Context) ([]string, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	s.recoveryMu.RLock()
	defer s.recoveryMu.RUnlock()
	return slices.Sorted(maps.Keys(s.recoveryNeeded)), ctx.Err()
}

// Read current leases like ReadRecoveryNeeded, not the process-local startup cache:
// a Worker can disappear or another server can close a run while we are up.
func (s *PostgresStore) InterruptedIDs(ctx context.Context) ([]string, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT j.id FROM factory_jobs j LEFT JOIN factory_rest_worker_ownership o ON o.job_id=j.id
 WHERE j.status='running' AND (o.job_id IS NULL OR o.lease_until<=clock_timestamp())`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids, rows.Err()
}
