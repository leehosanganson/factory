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

var issueList = regexp.MustCompile(`^(?:[-*+]|[0-9]{1,9}[.)])\s+`)
var issueBox = regexp.MustCompile(`^\[([ xX])\]\s+(.+)$`)

func (report *GitHubIssue) Criteria() []Criterion {
	if report == nil {
		return nil
	}
	var lines []Criterion
	var fence string
	// Indentation inside a list is relative to its parent's content column.
	columns := []int{0}
	for index, raw := range strings.Split(report.Body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		indent := 0
		for _, c := range raw {
			if c == ' ' {
				indent++
			} else if c == '\t' {
				indent += 4 - indent%4
			} else {
				break
			}
		}
		for indent < columns[len(columns)-1] {
			columns = columns[:len(columns)-1]
		}
		if indent >= columns[len(columns)-1]+4 {
			continue
		}
		marker := issueList.FindString(line)
		if marker != "" {
			columns = append(columns, indent+len(marker))
			line = line[len(marker):]
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			continue
		}
		if m := issueBox.FindStringSubmatch(line); marker != "" && m != nil {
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

// checkStart is the admission rule for every job on an imported ticket.
// An empty version means the current text could not be saved.
func (i *GitHubIssue) checkStart(reviewed, alias, target string) error {
	if i != nil && (target != "" && target != alias || i.State != "open" || i.Version == "" || i.Version != reviewed) {
		return ErrIssueChanged
	}
	return nil
}

type reviewedIssue struct {
	ReviewedBody      string `json:"_reviewed_body,omitempty"`
	ReviewedVersion   string `json:"_reviewed_version,omitempty"`
	ReviewedTask      string `json:"_reviewed_task,omitempty"`
	ReviewedTitle     string `json:"_reviewed_title,omitempty"`
	PriorInstructions string `json:"_prior_instructions,omitempty"`
}

// Keep private prompt context in request_json, not public Job responses.
type storedTicketRequest struct {
	Request
	reviewedIssue
}

func (r *Request) readStored(raw string) error {
	var stored storedTicketRequest
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return err
	}
	*r = stored.Request
	r.reviewedIssue = stored.reviewedIssue
	return nil
}

// The caller holds the thread lock until the job or waiting assignment commits.
func checkIssueStartTx(ctx context.Context, tx *sql.Tx, id string, request *Request) error {
	var data, reviewed, alias, task string
	if err := tx.QueryRowContext(ctx, `SELECT github_issue,github_reviewed,repository,CASE WHEN github_issue<>'' THEN task ELSE '' END FROM factory_threads WHERE id=$1`, id).Scan(&data, &reviewed, &alias, &task); err != nil || data == "" {
		return err
	}
	var issue GitHubIssue
	if err := json.Unmarshal([]byte(data), &issue); err != nil {
		return err
	}
	var previous Request
	if request.Task != "" && request.Reply == nil {
		var raw string
		err := tx.QueryRowContext(ctx, `SELECT j.request_json FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=$1 ORDER BY m.position DESC LIMIT 1`, id).Scan(&raw)
		if err == nil {
			if err := previous.readStored(raw); err != nil {
				return err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return issue.freeze(request, reviewed, alias, task, previous)
}

func (i *GitHubIssue) freeze(request *Request, reviewed, alias, task string, previous Request) error {
	if i == nil {
		return nil
	}
	if err := i.checkStart(reviewed, alias, request.Repository); err != nil {
		return err
	}
	request.ReviewedTitle, request.ReviewedTask = i.Title, task
	request.ReviewedBody, request.ReviewedVersion = i.Body, i.Version
	if request.Reply == nil {
		request.PriorInstructions = previous.issueInstructions()
	}
	if len(request.WorkerTask()) > maxTaskBytes {
		return ErrInvalidInput
	}
	return nil
}

func (r Request) issueInstructions() string {
	// Assignments and restarts use the reviewed report as their specification.
	if r.ReviewedTask == "" || r.Task == r.ReviewedTask || r.Task == "" {
		return r.PriorInstructions
	}
	return r.PriorInstructions + "\n\nFollow-up:\n" + r.Task
}

// WorkerTask includes the report even on a fresh computer with no earlier conversation.
func (r Request) WorkerTask() string {
	if r.ReviewedTask == "" || r.Reply != nil {
		return r.Task
	}
	return r.ReviewedTask + r.issueInstructions()
}

func (t *threadRecord) checkIssueStart(target string) error {
	if t.ticket == nil {
		return nil
	}
	return t.ticket.GitHub.checkStart(t.issueReviewed, t.repository, target)
}

func (t *threadRecord) reviewIssue(version []string) error {
	if len(version) != 1 || version[0] == "" || t.ticket == nil || t.ticket.GitHub == nil {
		return nil
	}
	i := t.ticket.GitHub
	if err := i.checkStart(version[0], "", ""); err != nil {
		return err
	}
	t.issueReviewed, t.ticket.GitHub = version[0], i.accepted()
	return nil
}

func reviewIssueTx(ctx context.Context, tx *sql.Tx, id string, version []string) error {
	if len(version) != 1 || version[0] == "" {
		return nil
	}
	var data string
	if err := tx.QueryRowContext(ctx, `SELECT github_issue FROM factory_threads WHERE id=$1`, id).Scan(&data); err != nil || data == "" {
		return err
	}
	var issue GitHubIssue
	if err := json.Unmarshal([]byte(data), &issue); err != nil {
		return err
	}
	if err := issue.checkStart(version[0], "", ""); err != nil {
		return err
	}
	if issue.Changed {
		if err := attachIssue(ctx, tx, id, issue.accepted()); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE factory_threads SET github_reviewed=$1 WHERE id=$2`, version[0], id)
	return err
}

func (i *GitHubIssue) accepted() *GitHubIssue {
	accepted := *i
	accepted.Changed = false
	return &accepted
}

type GitHubTicketStore interface {
	ClaimReview(context.Context, string, string, time.Time, time.Time) (bool, error)
	ReleaseIssueRead(context.Context, string, time.Time)
	IssueReadsPaused(context.Context, time.Time) (bool, error)
	GitHubTicket(context.Context, string) (string, error)
	GitHubTicketProjects(context.Context) (map[string]string, error)
	DueGitHubTickets(context.Context, time.Time) ([]string, error)
	RefreshGitHubTicket(context.Context, string, GitHubIssue, GitHubIssue, string) error
}

func (m *LocalManager) IssueReadsPaused(_ context.Context, now time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return now.Before(m.reviewClaims["github"]), nil
}
func (s *SQLiteStore) IssueReadsPaused(ctx context.Context, now time.Time) (bool, error) {
	return issueReadsPaused(ctx, s.db, now)
}
func (s *PostgresStore) IssueReadsPaused(ctx context.Context, now time.Time) (bool, error) {
	return issueReadsPaused(ctx, s.db, now)
}
func issueReadsPaused(ctx context.Context, db *sql.DB, now time.Time) (bool, error) {
	var paused bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_review_claims WHERE scope='github' AND until_ms>$1)`, now.UnixMilli()).Scan(&paused)
	return paused, err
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

func githubTicket(ctx context.Context, db issueLookup, key string) (string, error) {
	var id string
	err := db.QueryRowContext(ctx, `SELECT id FROM factory_threads WHERE github_key=$1`, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
func (s *SQLiteStore) GitHubTicket(ctx context.Context, key string) (string, error) {
	return githubTicket(ctx, s.db, key)
}
func (s *PostgresStore) GitHubTicket(ctx context.Context, key string) (string, error) {
	return githubTicket(ctx, s.db, key)
}

// A standalone REST dispatch has no ticket. Do not start a second job from a label.
func checkAutomaticIssue(ctx context.Context, tx *sql.Tx, issue GitHubIssue) error {
	id, err := githubTicket(ctx, tx, issue.Key())
	if err != nil {
		return err
	}
	if id != "" {
		return ErrProvenanceConflict
	}
	var dispatched bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_job_issue_provenance WHERE tracker='github' AND lower(source_repository)=lower($1) AND issue_number=$2)`, issue.Repository, issue.Number).Scan(&dispatched); err != nil {
		return err
	}
	if dispatched {
		return ErrProvenanceConflict
	}
	return nil
}

func (p IssueProvenance) issueKey() string {
	return GitHubIssue{Repository: p.SourceRepository, Number: p.IssueNumber}.Key()
}

func (m *LocalManager) GitHubTicket(_ context.Context, key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.githubTicketLocked(key), nil
}
func (m *LocalManager) githubTicketLocked(key string) string {
	for _, t := range m.threads {
		if t.ticket != nil && t.ticket.GitHub != nil && t.ticket.GitHub.Key() == key {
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
	rows, err := db.QueryContext(ctx, `SELECT id FROM factory_threads WHERE github_key IS NOT NULL AND github_issue<>'' AND github_checked<$1 ORDER BY github_checked,id LIMIT 10`, before.Unix())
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
	invalidate := next.State != "open" || old.Version != next.Version
	result, err := tx.ExecContext(ctx, `UPDATE factory_threads SET github_issue=$1,task=$2,github_checked=$3,
 github_reviewed=CASE WHEN $6 THEN '' ELSE github_reviewed END WHERE id=$4 AND github_issue=$5`, string(data), task, time.Now().Unix(), id, string(previous), invalidate)
	if err != nil {
		return err
	}
	// A waiting assignment only covers the report that the person saw.
	if invalidate {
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
			t.issueReviewed = ""
			t.pending, t.reason = nil, ""
		}
		t.ticket.GitHub = &next
		t.task = task
		t.issueChecked = time.Now()
		m.touchThreadLocked(id)
	}
	return nil
}
