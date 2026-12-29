package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// UsageTotals covers retained terminal runs admitted in [from, to). Runs without counters
// count towards Runs but not Reported. A missing counter on a report leaves its sum unknown.
type UsageTotals struct {
	ByAgent   map[string]UsageTotal `json:"by_agent"`
	ByProject map[string]UsageTotal `json:"by_project"`
}

type UsageTotal struct {
	Runs     int `json:"runs"`
	Reported int `json:"reported"`
	ModelUsage
}

func newTotals() UsageTotals {
	return UsageTotals{ByAgent: map[string]UsageTotal{}, ByProject: map[string]UsageTotal{}}
}

func (t UsageTotals) add(project, agent string, report *ModelUsage) {
	if project == "" {
		return
	}
	add := func(groups map[string]UsageTotal, key string) {
		g := groups[key]
		g.Runs++
		if report != nil && (report.Input != nil || report.Output != nil || report.Cached != nil) {
			if g.Reported == 0 {
				g.ModelUsage = *report.Clone()
			} else {
				g.ModelUsage = g.ModelUsage.Plus(*report)
			}
			g.Model = ""
			g.Reported++
		}
		groups[key] = g
	}
	add(t.ByProject, project)
	add(t.ByAgent, agent)
}

func (m *LocalManager) Usage(ctx context.Context, open OpenProjects, from, to time.Time) (UsageTotals, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	totals := newTotals()
	for _, entry := range m.jobs {
		if err := ctx.Err(); err != nil {
			return UsageTotals{}, err
		}
		j := entry.snapshot
		if !j.Status.Terminal() || j.CreatedAt.Before(from) || !j.CreatedAt.Before(to) || j.Verification == nil || j.Verification.Run == nil || !m.jobOpenLocked(entry, open) {
			continue
		}
		totals.add(j.Request.Repository, cmp.Or(j.ClaimedAgent, j.Request.Agent), j.Verification.Run.Usage)
	}
	return totals, nil
}

func (s *SQLiteStore) Usage(ctx context.Context, open OpenProjects, from, to time.Time) (UsageTotals, error) {
	// Stored RFC3339Nano fractions vary in length. Bound by whole UTC days first and compare exactly below.
	query := `SELECT j.created_at,j.request_json->>'repository',COALESCE(j.request_json->>'agent',''),e.evidence_json->'run'->'usage'
 FROM factory_jobs j JOIN factory_job_verification_evidence e ON e.job_id=j.id
 WHERE j.status IN ('succeeded','failed','canceled') AND e.evidence_json->>'run' IS NOT NULL AND j.created_at>=?1 AND j.created_at<?2`
	args := []any{from.UTC().Format(time.DateOnly), to.UTC().AddDate(0, 0, 1).Format(time.DateOnly)}
	if !open.All {
		param, err := open.param()
		if err != nil {
			return UsageTotals{}, err
		}
		args = append(args, param)
		query += " AND " + sqliteProjectSQL.jobOpen("?3")
	}
	return readUsage(ctx, s.db, from, to, query, args...)
}

func (s *PostgresStore) Usage(ctx context.Context, open OpenProjects, from, to time.Time) (UsageTotals, error) {
	query := `SELECT j.created_at,j.request_json::jsonb->>'repository',COALESCE(NULLIF((SELECT c.harness_json::jsonb->>'agent' FROM factory_rest_remote_claims c WHERE c.job_id=j.id ORDER BY c.generation DESC LIMIT 1),''),j.request_json::jsonb->>'agent',''),e.evidence_json::jsonb->'run'->'usage'
 FROM factory_jobs j JOIN factory_job_verification_evidence e ON e.job_id=j.id
 WHERE j.status IN ('succeeded','failed','canceled') AND e.evidence_json::jsonb->>'run' IS NOT NULL AND j.created_at>=$1 AND j.created_at<$2`
	args := []any{from, to}
	if !open.All {
		param, err := open.param()
		if err != nil {
			return UsageTotals{}, err
		}
		args = append(args, param)
		query += " AND " + postgresProjectSQL.jobOpen("$3")
	}
	return readUsage(ctx, s.db, from, to, query, args...)
}

func readUsage(ctx context.Context, db *sql.DB, from, to time.Time, query string, args ...any) (UsageTotals, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return UsageTotals{}, err
	}
	defer rows.Close()
	totals := newTotals()
	for rows.Next() {
		var stamp, project, agent string
		var raw []byte
		if err := rows.Scan(&stamp, &project, &agent, &raw); err != nil {
			return UsageTotals{}, err
		}
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			return UsageTotals{}, err
		}
		if at.Before(from) || !at.Before(to) {
			continue
		}
		var report *ModelUsage
		if raw != nil {
			if err := json.Unmarshal(raw, &report); err != nil {
				return UsageTotals{}, err
			}
			if !report.Valid() {
				return UsageTotals{}, errors.New("invalid stored model usage")
			}
		}
		totals.add(project, agent, report)
	}
	if err := rows.Err(); err != nil {
		return UsageTotals{}, err
	}
	return totals, nil
}
