package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// GitHubIssue is the latest report, not a job. A run freezes its separately quoted Task.
type GitHubIssue struct {
	Repository string   `json:"repository"`
	Number     int      `json:"number"`
	ID         int64    `json:"id"`
	Title      string   `json:"title"`
	Body       string   `json:"body"`
	URL        string   `json:"url"`
	State      string   `json:"state"`
	Version    string   `json:"version"`
	Labels     []string `json:"labels,omitempty"`
	Changed    bool     `json:"changed,omitempty"`
}

func (i GitHubIssue) Key() string {
	return strings.ToLower(i.Repository) + "#" + strconv.Itoa(i.Number)
}

var issueBox = regexp.MustCompile(`^[-*+]\s+\[([ xX])\]\s+(.+)$`)

func (report *GitHubIssue) Criteria() []Criterion {
	if report == nil {
		return nil
	}
	var lines []Criterion
	fence := ""
	for index, line := range strings.Split(report.Body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			if fence == "" {
				fence = line[:3]
			} else if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		if m := issueBox.FindStringSubmatch(line); m != nil {
			lines = append(lines, Criterion{ID: "github-" + strconv.Itoa(index), Revision: 1, Text: m[2], Checked: m[1] != " "})
		}
	}
	return lines
}

func (i *GitHubIssue) openCriteria() int {
	if s := SummarizeCriteria(i.Criteria()); s != nil {
		return s.Open
	}
	return 0
}

var ErrIssueChanged = errors.New("GitHub issue changed")

func (i *GitHubIssue) accepts(version string) bool {
	return i == nil || version != "" && i.State == "open" && i.Version == version
}

func (i *GitHubIssue) accepted() *GitHubIssue {
	accepted := *i
	accepted.Changed = false
	return &accepted
}

type GitHubTicketStore interface {
	ClaimReview(context.Context, string, string, time.Time, time.Time) (bool, error)
	ReleaseIssueRead(context.Context, string, time.Time)
	GitHubTicket(context.Context, string, string) (string, error)
	DueGitHubTickets(context.Context, time.Time) ([]string, error)
	RefreshGitHubTicket(context.Context, string, GitHubIssue, GitHubIssue, string) error
}

// Release only our claim: an expired lease may already belong to another Controller.
func (m *LocalManager) ReleaseIssueRead(_ context.Context, key string, until time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reviewClaims[key].Equal(until) {
		delete(m.reviewClaims, key)
	}
}
func (s *SQLiteStore) ReleaseIssueRead(ctx context.Context, key string, until time.Time) {
	releaseIssueRead(ctx, s.db, key, until)
}
func (s *PostgresStore) ReleaseIssueRead(ctx context.Context, key string, until time.Time) {
	releaseIssueRead(ctx, s.db, key, until)
}
func releaseIssueRead(ctx context.Context, db *sql.DB, key string, until time.Time) {
	_, _ = db.ExecContext(ctx, `DELETE FROM factory_review_claims WHERE scope=$1 AND until_ms=$2`, key, until.UnixMilli())
}

type issueLookup interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func githubTicket(ctx context.Context, db issueLookup, alias, key string) (string, error) {
	var id string
	err := db.QueryRowContext(ctx, `SELECT id FROM factory_threads WHERE repository=$1 AND github_key=$2`, alias, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
func (s *SQLiteStore) GitHubTicket(ctx context.Context, alias, key string) (string, error) {
	return githubTicket(ctx, s.db, alias, key)
}
func (s *PostgresStore) GitHubTicket(ctx context.Context, alias, key string) (string, error) {
	return postgresGitHubTicket(ctx, s.db, alias, key)
}

// Older intake tickets store their source on the job rather than the thread.
func postgresGitHubTicket(ctx context.Context, db issueLookup, alias, key string) (string, error) {
	id, err := githubTicket(ctx, db, alias, key)
	if err != nil || id != "" {
		return id, err
	}
	source, number, _ := strings.Cut(key, "#")
	err = db.QueryRowContext(ctx, `SELECT m.thread_id FROM factory_job_issue_provenance p
 JOIN factory_jobs j ON j.id=p.job_id JOIN factory_thread_jobs m ON m.job_id=j.id
 WHERE p.tracker='github' AND lower(p.source_repository)=$1 AND p.issue_number=$2
 AND j.request_json::jsonb->>'repository'=$3 ORDER BY j.created_at,m.thread_id LIMIT 1`, source, number, alias).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
func (m *LocalManager) GitHubTicket(_ context.Context, alias, key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.githubTicketLocked(alias, key), nil
}
func (m *LocalManager) githubTicketLocked(alias, key string) string {
	for _, t := range m.threads {
		if t.repository == alias && t.ticket != nil && t.ticket.GitHub != nil && t.ticket.GitHub.Key() == key {
			return t.id
		}
	}
	return ""
}
func attachIssue(ctx context.Context, tx *sql.Tx, id string, i *GitHubIssue) error {
	if i == nil {
		return nil
	}
	data, err := json.Marshal(i)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE factory_threads SET github_key=$1,github_issue=$2,github_checked=$3 WHERE id=$4`, i.Key(), string(data), time.Now().Unix(), id)
	return err
}
func dueGitHubTickets(ctx context.Context, db *sql.DB, before time.Time) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT id FROM factory_threads WHERE github_key IS NOT NULL AND github_checked<$1 ORDER BY github_checked,id LIMIT 10`, before.Unix())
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
	return ids, rows.Err()
}
func (s *SQLiteStore) DueGitHubTickets(ctx context.Context, before time.Time) ([]string, error) {
	return dueGitHubTickets(ctx, s.db, before)
}
func (s *PostgresStore) DueGitHubTickets(ctx context.Context, before time.Time) ([]string, error) {
	return dueGitHubTickets(ctx, s.db, before)
}
func (m *LocalManager) DueGitHubTickets(_ context.Context, before time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for _, t := range m.threads {
		if t.ticket != nil && t.ticket.GitHub != nil && t.issueChecked.Before(before) {
			ids = append(ids, t.id)
			if len(ids) == 10 {
				break
			}
		}
	}
	return ids, nil
}

// Compare with the report we read before going to GitHub. A slow reply cannot undo another reader's update.
func refreshGitHubTicket(ctx context.Context, db *sql.DB, id string, old, next GitHubIssue, task string) error {
	previous, err := json.Marshal(old)
	if err != nil {
		return err
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET github_issue=$1,task=$2,github_checked=$3 WHERE id=$4 AND github_issue=$5`, string(data), task, time.Now().Unix(), id, string(previous))
	if err != nil {
		return err
	}
	// A waiting assignment only covers the report that the person saw.
	if next.State != "open" || old.Version != next.Version {
		if n, err := result.RowsAffected(); err != nil || n == 0 {
			return err
		}
		if err := clearPending(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *SQLiteStore) RefreshGitHubTicket(ctx context.Context, id string, old, next GitHubIssue, task string) error {
	return refreshGitHubTicket(ctx, s.db, id, old, next, task)
}
func (s *PostgresStore) RefreshGitHubTicket(ctx context.Context, id string, old, next GitHubIssue, task string) error {
	return refreshGitHubTicket(ctx, s.db, id, old, next, task)
}
func (m *LocalManager) RefreshGitHubTicket(_ context.Context, id string, old, next GitHubIssue, task string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.threads[id]
	if t == nil || t.ticket == nil || t.ticket.GitHub == nil {
		return ErrNotFound
	}
	if t.ticket.GitHub.Version == old.Version && t.ticket.GitHub.State == old.State && t.ticket.GitHub.Changed == old.Changed {
		if next.State != "open" || old.Version != next.Version {
			t.pending, t.reason = nil, ""
		}
		t.ticket.GitHub = &next
		t.task = task
		t.issueChecked = time.Now()
		m.touchThreadLocked(id)
	}
	return nil
}
