package restjobs

import (
	"context"
	"database/sql"
	"strings"
)

// GitHubTicketProjects maps each short project name to the repository that
// still uses it, including removed dashboard projects. Configured webhook
// and CLI destinations are not dashboard connections.
func (m *LocalManager) GitHubTicketProjects(_ context.Context) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	projects := make(map[string]string)
	for _, t := range m.threads {
		if t.ticket != nil && t.ticket.GitHub != nil {
			projects[t.repository] = strings.ToLower(t.ticket.GitHub.Repository)
		}
	}
	return projects, nil
}

func (s *SQLiteStore) GitHubTicketProjects(ctx context.Context) (map[string]string, error) {
	return githubTicketProjects(ctx, s.db, `SELECT DISTINCT repository,substr(github_key,1,instr(github_key,'#')-1)
		FROM factory_threads WHERE github_key IS NOT NULL`)
}

func (s *PostgresStore) GitHubTicketProjects(ctx context.Context) (map[string]string, error) {
	// Tickets created by Issue intake keep the source on the job.
	return githubTicketProjects(ctx, s.db, `SELECT COALESCE(NULLIF(t.repository,''),j.request_json::jsonb->>'repository'),split_part(t.github_key,'#',1)
 FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id
 WHERE t.github_key IS NOT NULL AND t.submitter <> 'github-issue-poller'
 AND NOT EXISTS (SELECT 1 FROM factory_github_issue_webhook_deliveries d WHERE d.thread_id=t.id)`)
}

// SyncGitHubConnections makes the dashboard aliases visible to the separate poller process.
func (s *PostgresStore) SyncGitHubConnections(ctx context.Context, projects map[string]string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_github_connections`); err != nil {
		return err
	}
	for alias, repo := range projects {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_github_connections(alias,repository) VALUES($1,lower($2))`, alias, repo); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// A CLI poller or a former webhook can have sent issues to another project.
// Find destinations by repository only, never by a caller-supplied issue number.
func (s *PostgresStore) GitHubSourceProjects(ctx context.Context, source string) ([]string, error) {
	return githubSourceProjects(ctx, s.db, source)
}

func githubSourceProjects(ctx context.Context, db replyReader, source string) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT alias FROM factory_github_connections WHERE repository=lower($1)
 UNION SELECT COALESCE(NULLIF(t.repository,''),j.request_json::jsonb->>'repository')
 FROM factory_threads t LEFT JOIN factory_jobs j ON j.id=t.initial_job_id
 WHERE t.github_key IS NOT NULL AND split_part(t.github_key,'#',1)=lower($1)`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var aliases []string
	for rows.Next() {
		var alias string
		if err := rows.Scan(&alias); err != nil {
			return nil, err
		}
		aliases = append(aliases, alias)
	}
	return aliases, rows.Err()
}

func githubTicketProjects(ctx context.Context, db *sql.DB, query string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := make(map[string]string)
	for rows.Next() {
		var alias, repository string
		if err := rows.Scan(&alias, &repository); err != nil {
			return nil, err
		}
		projects[alias] = repository
	}
	return projects, rows.Err()
}
