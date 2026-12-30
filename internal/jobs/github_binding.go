package restjobs

import (
	"context"
	"database/sql"
	"strings"
)

// GitHubTicketProjects maps each short project name to the repository that
// still uses it, including tickets whose project was removed.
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
	return githubTicketProjects(ctx, s.db, `SELECT repository,split_part(github_key,'#',1)
		FROM factory_threads WHERE github_key IS NOT NULL
		UNION SELECT j.request_json::jsonb->>'repository',lower(p.source_repository)
		FROM factory_job_issue_provenance p JOIN factory_jobs j ON j.id=p.job_id
		JOIN factory_thread_jobs m ON m.job_id=j.id WHERE p.tracker='github' AND j.submitter <> 'github-issue-poller'`)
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
