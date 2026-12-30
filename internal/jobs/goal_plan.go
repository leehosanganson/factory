package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

var ErrPlanGoal = errors.New("planning ticket must stay with its goal")
var ErrPlanRunning = errors.New("goal already has an open planning ticket")

func (t Ticket) checkGoal(g Goal, actor string) error {
	switch {
	case g.Repository != t.Repository:
		return ErrGoalProjectMismatch
	case !g.CanEdit(actor, t.GoalOperator):
		return ErrGoalForbidden
	case g.ClosedAt != nil:
		return ErrGoalClosed
	}
	return nil
}

func (m *LocalManager) isPlanLocked(id string) bool {
	t := m.threads[id]
	return t != nil && t.ticket != nil && t.ticket.PlanGoal != ""
}
func (m *LocalManager) openPlanLocked(goal string) string {
	for id, g := range m.goalThreads {
		if g == goal && m.isPlanLocked(id) && m.threads[id].completedAt == nil {
			return id
		}
	}
	return ""
}
func (m *LocalManager) OpenPlan(goal string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.openPlanLocked(goal), nil
}

const openPlanSQL = `SELECT t.id FROM factory_threads t JOIN factory_goal_threads g ON g.thread_id=t.id WHERE g.goal_id=$1 AND t.plan_goal=g.goal_id AND t.completed_at IS NULL ORDER BY t.created_at DESC LIMIT 1`

func readPlan(row *sql.Row) (string, error) {
	var id string
	err := row.Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
func (s *SQLiteStore) OpenPlan(goal string) (string, error) {
	return readPlan(s.db.QueryRow(openPlanSQL, goal))
}
func (s *PostgresStore) OpenPlan(goal string) (string, error) {
	return readPlan(s.db.QueryRow(openPlanSQL, goal))
}

func linkPlan(ctx context.Context, tx *sql.Tx, id, goal string) error {
	current, err := readPlan(tx.QueryRowContext(ctx, openPlanSQL, goal))
	if err != nil {
		return err
	}
	if current != "" {
		return ErrPlanRunning
	}
	_, err = tx.ExecContext(ctx, `UPDATE factory_threads SET plan_goal=$1 WHERE id=$2`, goal, id)
	return err
}

func (s *SQLiteStore) linkGoalTicket(ctx context.Context, tx *sql.Tx, id, actor string, t Ticket) error {
	if t.PlanGoal == "" {
		return nil
	}
	g, err := scanSQLiteGoal(tx.QueryRowContext(ctx, `SELECT `+sqliteGoalColumns+` FROM factory_goals WHERE id=?`, t.PlanGoal))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if err = t.checkGoal(g, actor); err != nil {
		return err
	}
	if err = linkPlan(ctx, tx, id, g.ID); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_goal_threads(thread_id,goal_id,attached_by,attached_at) VALUES(?,?,?,?)`, id, g.ID, actor, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// The ticket, its membership and the proposal receipt commit together or not at all.
func (s *PostgresStore) linkGoalTicket(ctx context.Context, tx *sql.Tx, id, actor string, t Ticket) error {
	goal := t.PlanGoal
	if goal == "" {
		goal = t.ProposalGoal
	}
	if goal == "" {
		return nil
	}
	g, err := lockGoalRow(ctx, tx, goal)
	if err != nil {
		return err
	}
	if err = t.checkGoal(g, actor); err != nil {
		return err
	}
	rule, err := s.readProjectRule(ctx, tx)
	if err != nil {
		return err
	}
	if !rule.mayOpen(actor, g.Repository) || t.Owner != "" && !rule.mayOpen(t.Owner, g.Repository) {
		return ErrNotFound
	}
	if t.PlanGoal != "" {
		if err = linkPlan(ctx, tx, id, g.ID); err != nil {
			return err
		}
	} else {
		var accepted sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT accepted_thread FROM factory_goal_proposals WHERE id=$1 AND goal_id=$2 AND dismissed_at IS NULL FOR UPDATE`, t.Proposal, goal).Scan(&accepted)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if accepted.Valid {
			return ErrIdempotencyConflict
		}
		var n int
		if err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_goal_threads JOIN factory_threads t ON t.id=thread_id WHERE t.plan_goal IS NULL AND goal_id=$1`, goal).Scan(&n); err != nil {
			return err
		}
		if n >= MaxGoalRequests {
			return ErrGoalLimit
		}
		if _, err = tx.ExecContext(ctx, `UPDATE factory_goal_proposals SET accepted_thread=$1 WHERE id=$2`, id, t.Proposal); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_goal_threads(thread_id,goal_id,attached_by) VALUES($1,$2,$3)`, id, goal, actor)
	return err
}

func (m *LocalManager) PlanningGoal(thread string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.isPlanLocked(thread) {
		return m.threads[thread].ticket.PlanGoal, nil
	}
	return "", nil
}

const planningGoalSQL = `SELECT plan_goal FROM factory_threads WHERE id=$1 AND plan_goal IS NOT NULL`

func (s *SQLiteStore) PlanningGoal(thread string) (string, error) {
	return readPlan(s.db.QueryRow(planningGoalSQL, thread))
}

// PlanningGoal deliberately ignores current membership. A late hand-in must never
// become an ordinary ticket just because the goal was deleted or detached.
func (s *PostgresStore) PlanningGoal(thread string) (string, error) {
	return readPlan(s.db.QueryRow(planningGoalSQL, thread))
}

type GoalProposal struct {
	ID            string    `json:"id"`
	ThreadID      string    `json:"-"`
	Title         string    `json:"title"`
	Body          string    `json:"body"`
	By            string    `json:"by"`
	ByName        string    `json:"by_name"`
	Suggested     string    `json:"suggested_assignee"`
	SuggestedName string    `json:"suggested_name"`
	CreatedAt     time.Time `json:"created_at"`
	Accepted      string    `json:"-"`
}

// TicketContent moves only a complete checklist. Older plans can put Result after it.
func (p GoalProposal) TicketContent() (string, []string) {
	original := strings.TrimSpace(p.Title + "\n\n" + p.Body)
	lines := strings.Split(p.Body, "\n")
	start, fence := -1, ""
	for i, line := range lines {
		// A list inside a code block is an example, not the ticket's own checks.
		if mark := strings.TrimLeft(line, " "); fence != "" {
			if strings.HasPrefix(mark, fence) && strings.Trim(mark, fence[:1]+" \t\r") == "" {
				fence = ""
			}
			continue
		} else if strings.HasPrefix(mark, "```") || strings.HasPrefix(mark, "~~~") {
			fence = mark[:len(mark)-len(strings.TrimLeft(mark, mark[:1]))]
			continue
		}
		if line == "Done when:" {
			if start >= 0 {
				return original, nil
			}
			start = i
		}
	}
	if start < 0 {
		return original, nil
	}
	var checks []string
	end := start + 1
	for ; end < len(lines) && !strings.HasPrefix(lines[end], "Result:"); end++ {
		check, ok := strings.CutPrefix(lines[end], "- ")
		if !ok || len(checks) == 5 {
			return original, nil
		}
		checks = append(checks, check)
	}
	criteria, err := normalizeCriteria(checks)
	if err != nil || len(criteria) < 2 {
		return original, nil
	}
	body := strings.Join(append(lines[:start], lines[end:]...), "\n")
	return strings.TrimSpace(p.Title + "\n\n" + body), criteria
}

func (s *PostgresStore) Propose(ctx context.Context, goal, actor string, p GoalProposal) error {
	if !validText(strings.TrimSpace(p.Title+"\n\n"+p.Body), 1, s.config.MaxTaskBytes, true) {
		return ErrInvalidInput
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	g, err := lockGoalRow(ctx, tx, goal)
	if err != nil {
		return err
	}
	if g.ClosedAt != nil {
		return ErrGoalClosed
	}
	rule, err := s.readProjectRule(ctx, tx)
	if err != nil {
		return err
	}
	if !rule.mayOpen(actor, g.Repository) {
		return ErrNotFound
	}
	var attached bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_goal_threads WHERE goal_id=$1 AND thread_id=$2)`, goal, p.ThreadID).Scan(&attached); err != nil {
		return err
	}
	if !attached {
		return ErrNotFound
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_goal_proposals(id,goal_id,plan_id,title,body,agent,agent_name,suggested,suggested_name) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(id) DO NOTHING`, p.ID, goal, p.ThreadID, p.Title, p.Body, p.By, p.ByName, p.Suggested, p.SuggestedName)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// A specific lookup includes the saved receipt for retries. Lists are pending only.
func (s *PostgresStore) GoalProposals(ctx context.Context, goal, id string) ([]GoalProposal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,plan_id,title,body,agent,agent_name,suggested,suggested_name,created_at,COALESCE(accepted_thread,'') FROM factory_goal_proposals WHERE goal_id=$1 AND dismissed_at IS NULL AND (($2='' AND accepted_thread IS NULL) OR id=$2) ORDER BY created_at,id`, goal, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []GoalProposal
	for rows.Next() {
		var p GoalProposal
		if err = rows.Scan(&p.ID, &p.ThreadID, &p.Title, &p.Body, &p.By, &p.ByName, &p.Suggested, &p.SuggestedName, &p.CreatedAt, &p.Accepted); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// The request key fixes the selection. The proposal itself records the ticket,
// even when two editors have different keys.
func (s *PostgresStore) CheckGoalAccept(ctx context.Context, goal, actor, key string, ids []string) error {
	var matches bool
	err := s.db.QueryRowContext(ctx, `INSERT INTO factory_goal_accept_keys(actor,key,goal_id,proposals) VALUES($1,$2,$3,$4)
 ON CONFLICT(actor,key) DO UPDATE SET key=EXCLUDED.key
 RETURNING goal_id=$3 AND proposals=$4`, actor, key, goal, ids).Scan(&matches)
	if err == nil && !matches {
		return ErrIdempotencyConflict
	}
	return err
}

func (s *PostgresStore) ProposalPlans(ctx context.Context, goal string, ids []string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT plan_id FROM factory_goal_proposals WHERE goal_id=$1 AND id=ANY($2) AND accepted_thread IS NULL`, goal, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plans []string
	for rows.Next() {
		var plan string
		if err := rows.Scan(&plan); err != nil {
			return nil, err
		}
		plans = append(plans, plan)
	}
	return plans, rows.Err()
}

func (s *PostgresStore) DismissProposals(ctx context.Context, goal string, plans []string, actor string, ids []string, dismiss bool) error {
	result, err := s.db.ExecContext(ctx, `UPDATE factory_goal_proposals SET dismissed_by=CASE WHEN $1 THEN $2::text END,dismissed_at=CASE WHEN $1 THEN clock_timestamp() END WHERE goal_id=$3 AND plan_id=ANY($4) AND id=ANY($5) AND accepted_thread IS NULL AND (dismissed_at IS NULL)=$1`, dismiss, actor, goal, plans, ids)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
