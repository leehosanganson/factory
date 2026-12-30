package restjobs

import (
	"context"
	"database/sql"
	"strings"
)

// A removed repository must not inherit a new project's permissions. This is
// not a valid project alias. Keep the issue key so a reconnect finds the ticket.
const detachedIssue = "github.com/"

func issueAlias(aliases map[string]string, key string) string {
	repository, _, _ := strings.Cut(key, "#")
	if alias := aliases[repository]; alias != "" {
		return alias
	}
	return detachedIssue
}

func (m *LocalManager) BindGitHubTickets(_ context.Context, aliases map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.threads {
		if t.ticket == nil || t.ticket.GitHub == nil {
			continue
		}
		if alias := issueAlias(aliases, t.ticket.GitHub.Key()); alias != t.repository {
			t.repository, t.issueReviewed = alias, ""
			t.pending, t.reason = nil, ""
		}
	}
	return nil
}

func (s *SQLiteStore) BindGitHubTickets(ctx context.Context, aliases map[string]string) error {
	return bindGitHubTickets(ctx, s.db, aliases)
}

func (s *PostgresStore) BindGitHubTickets(ctx context.Context, aliases map[string]string) error {
	return bindGitHubTickets(ctx, s.db, aliases)
}

func bindGitHubTickets(ctx context.Context, db *sql.DB, aliases map[string]string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT id,github_key,repository FROM factory_threads WHERE github_key IS NOT NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	changes := map[string]string{}
	for rows.Next() {
		var id, key, current string
		if err := rows.Scan(&id, &key, &current); err != nil {
			return err
		}
		if alias := issueAlias(aliases, key); alias != current {
			changes[id] = alias
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for id, alias := range changes {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_threads SET repository=$1,github_reviewed='' WHERE id=$2`, alias, id); err != nil {
			return err
		}
		if err := clearPending(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
