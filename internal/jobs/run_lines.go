package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

// A ticket can have several lines of work, and each run belongs to one of them (Snapshot.Line). A later run replaces an
// earlier one only in its own line: that is how a retry, an answer or a correction takes the place of the run before it.
// Runs of the ticket itself have the empty line.
//
// This file is the one place that decides which run speaks for the ticket. ThreadSnapshot.decide is the rule, and
// threadStatusSQL is the same rule for the statements that cannot read the runs first: the Job listing and the inbox
// notices. They differ in one case. An automatic pull request update of a ticket with steps counts as a run in the SQL,
// so the ticket reads "in progress" in the Job listing while the update waits or runs, and its end gives a notice. Ticket
// reads leave it out (stepHistory), so the Board keeps the result of the last step.

// lines are the lines of work of the ticket, in the order they started.
func (s ThreadSnapshot) lines() []string {
	if len(s.Jobs)+len(s.Steps) > 0 && !slices.ContainsFunc(s.Jobs, func(job Snapshot) bool { return job.Line != "" }) {
		return []string{""}
	}
	var lines []string
	for _, job := range s.Jobs {
		if !slices.Contains(lines, job.Line) {
			lines = append(lines, job.Line)
		}
	}
	for _, step := range s.Steps {
		if line := s.lineOf(step.JobID); !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	return lines
}

// lineOf is the line of a run. A step that was withdrawn has no run and belongs to the ticket itself.
func (s ThreadSnapshot) lineOf(jobID string) string {
	for _, job := range s.Jobs {
		if job.ID == jobID {
			return job.Line
		}
	}
	return ""
}

// inLine is the ticket with the runs and steps of one line only. With one line of work it is the ticket itself.
func (s ThreadSnapshot) inLine(line string) ThreadSnapshot {
	if lines := s.lines(); len(lines) == 0 || len(lines) == 1 && lines[0] == line {
		return s
	}
	all := s
	s.Jobs = slices.DeleteFunc(slices.Clone(all.Jobs), func(job Snapshot) bool { return job.Line != line })
	s.Steps = slices.DeleteFunc(slices.Clone(all.Steps), func(step TicketStep) bool { return all.lineOf(step.JobID) != line })
	return s
}

// LineOf is the ticket as the line of this run sees it; see inLine.
func (s ThreadSnapshot) LineOf(jobID string) ThreadSnapshot { return s.inLine(s.lineOf(jobID)) }

// NewestInLines has the last run of each line of work, the ones no later run took the place of.
func (s ThreadSnapshot) NewestInLines() map[string]bool {
	last := map[string]string{}
	for _, job := range s.Jobs {
		last[job.Line] = job.ID
	}
	newest := make(map[string]bool, len(last))
	for _, id := range last {
		newest[id] = true
	}
	return newest
}

// Current is the line of work that speaks for the ticket: its last run has the question, failure or result to show, and
// an answer or a retry goes to it.
func (s ThreadSnapshot) Current() ThreadSnapshot {
	lines := s.lines()
	if len(lines) < 2 {
		return s
	}
	if s.speaks != nil && slices.Contains(lines, *s.speaks) {
		return s.inLine(*s.speaks)
	}
	line, _ := s.decide(nil)
	return s.inLine(line)
}

// settle stores the status of the ticket, and which line of work it comes from. recovery is as in DeriveThreadStatus.
func (s *ThreadSnapshot) settle(recovery func(string) bool) {
	line, status := s.decide(recovery)
	s.speaks, s.Thread.Status = &line, status
}

// threadStatus is the status of the ticket over all its lines of work.
func (s ThreadSnapshot) threadStatus(recovery func(string) bool) ThreadStatus {
	_, status := s.decide(recovery)
	return status
}

// decide picks the line of work that speaks for the ticket. What waits for a person comes first and stays until its own
// line goes on: a question or an interrupted run, then a failure, the oldest first. Then comes work in progress, a
// stopped run, a step a person still has to do, and finished work, the newest first.
func (s ThreadSnapshot) decide(recovery func(string) bool) (string, ThreadStatus) {
	lines := s.lines()
	if len(lines) == 0 {
		return "", s.lineStatus(recovery)
	}
	if len(lines) == 1 {
		return lines[0], s.lineStatus(recovery)
	}
	const calls, failed, working, queued, stopped, todo, done = 0, 1, 2, 3, 4, 5, 6
	best, bestRank, bestAt, active := "", done+1, -1, false
	var status ThreadStatus
	for _, line := range lines {
		one := s.inLine(line)
		st, rank := one.lineStatus(recovery), done
		history := one.stepHistory()
		switch {
		case st == ThreadStatusNeedsAnswer || st == ThreadStatusNeedAttention:
			rank = calls
		case st == ThreadStatusInProgress:
			active, rank = true, working
			if ThreadQueued(history) {
				rank = queued
			}
			if ThreadStopping(history) {
				rank = stopped
			}
		case st == ThreadStatusTodo:
			rank = todo
		case len(history) > 0 && one.StepTurn() != NobodyTurn && history[len(history)-1].Status == StatusFailed:
			rank = failed
		case len(history) > 0 && one.StepTurn() != NobodyTurn && history[len(history)-1].Status == StatusCanceled:
			rank = stopped
		}
		at := -1
		if len(one.Jobs) > 0 {
			last := one.Jobs[len(one.Jobs)-1].ID
			at = slices.IndexFunc(s.Jobs, func(job Snapshot) bool { return job.ID == last })
		}
		if rank < bestRank || rank == bestRank && (rank > failed) == (at > bestAt) {
			best, bestRank, bestAt, status = line, rank, at, st
		}
	}
	if active && bestRank != calls {
		status = ThreadStatusInProgress
	}
	return best, status
}

// lineStatus is the status of a ticket with one line of work.
func (s ThreadSnapshot) lineStatus(recovery func(string) bool) ThreadStatus {
	if s.PersonalWork() {
		return ThreadStatusTodo
	}
	if g := s.githubChecks(); g.blocks() {
		if g.State == "waiting" || g.State == "offline" {
			return ThreadStatusInProgress
		}
		return ThreadStatusNeedsAnswer
	}
	if s.StepTurn() == NobodyTurn {
		return ThreadStatusDone
	}
	return DeriveThreadStatus(s.stepHistory(), recovery)
}

// newestInLineSQL is true for the last run m of each line of work.
const newestInLineSQL = `NOT EXISTS(SELECT 1 FROM factory_thread_jobs newer WHERE newer.thread_id=m.thread_id AND newer.line=m.line AND newer.position>m.position)`

// lineStatusSQL selects line, position, status and run, the status of the last run, for each line of work of the ticket.
// It is lineStatus for one database: interrupted is true for a running Job j that lost its Worker, asked for evidence e
// with a question, and gate is the state of the GitHub checks of the last step s.
type lineStatusSQL struct{ interrupted, asked, gate, steps, personal string }

func (d lineStatusSQL) rows() string {
	inLine := func(active string) string {
		return `EXISTS(SELECT 1 FROM factory_thread_jobs r JOIN factory_jobs j ON j.id=r.job_id WHERE r.thread_id=m.thread_id AND r.line=m.line AND ` + active + `)`
	}
	return `SELECT m.line,m.position,j.status AS run,CASE
		WHEN ` + d.gate + ` IN ('waiting','offline') THEN 'in_progress'
		WHEN ` + d.gate + ` IN ('failed','stale','stopped') THEN 'needs_answer'
		WHEN j.status='running' AND ` + d.interrupted + ` THEN 'need_attention'
		WHEN ` + inLine(`(j.status='queued' OR j.status='running' AND NOT `+d.interrupted+`)`) + ` THEN 'in_progress'
		WHEN ` + inLine(`j.status NOT IN ('queued','running','succeeded','failed','canceled')`) + ` THEN 'need_attention'
		WHEN j.status='succeeded' AND EXISTS(SELECT 1 FROM factory_job_verification_evidence e WHERE e.job_id=j.id AND ` + d.asked + ` IS NOT NULL) THEN 'needs_answer'
		ELSE 'done' END AS status
		FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id ` + d.steps + `
		WHERE m.thread_id=$1 AND ` + newestInLineSQL + ` AND NOT (m.line='' AND ` + d.personal + `)`
}

// threadStatusSQL is the status of decide. $1 is the Thread ID.
func (d lineStatusSQL) threadStatusSQL() string {
	return `SELECT COALESCE((SELECT status FROM (` + d.rows() + `
		UNION ALL SELECT '',0,'','todo' WHERE ` + d.personal + `) lines
		ORDER BY CASE WHEN status IN ('needs_answer','need_attention') THEN 0 WHEN status='in_progress' THEN 1 WHEN run IN ('failed','canceled') THEN 2 WHEN status='todo' THEN 3 ELSE 4 END,position LIMIT 1),'todo')
		FROM factory_threads ticket WHERE ticket.id=$1`
}

// momentSQL selects the status of the ticket, and the status and last run of the line of work in this parameter.
func (d lineStatusSQL) momentSQL(line string) string {
	return `SELECT (` + d.threadStatusSQL() + `),COALESCE((SELECT status||' '||run FROM (` + d.rows() + `) lines WHERE line=` + line + `),'') FROM factory_threads ticket WHERE ticket.id=$1`
}

// lineMoment is the ticket before or after one of its runs changed.
type lineMoment struct {
	line         string
	ticket, work ThreadStatus
	failed       bool
}

func (s ThreadSnapshot) moment(line string) lineMoment {
	one := s.inLine(line)
	n := len(one.Jobs)
	return lineMoment{line: line, ticket: s.Thread.Status, work: one.lineStatus(nil), failed: n > 0 && one.Jobs[n-1].Status == StatusFailed}
}

// scan reads a row of momentSQL.
func (m *lineMoment) scan(row *sql.Row) error {
	var work string
	err := row.Scan(&m.ticket, &work)
	status, run, _ := strings.Cut(work, " ")
	m.work, m.failed = ThreadStatus(status), run == string(StatusFailed)
	return err
}

// notice is the status to tell the people of the ticket after a run changed, or empty. They hear when the ticket itself
// reaches a notifiable status, and also when this line of work asks or fails while the ticket already has another
// status to show. With one line of work only the first can happen.
func (before lineMoment) notice(after lineMoment) ThreadStatus {
	switch {
	case after.ticket != before.ticket && threadNotifies(after.ticket):
		return after.ticket
	case after.work == before.work:
		return ""
	case after.work == ThreadStatusNeedsAnswer:
		return ThreadStatusNeedsAnswer
	case after.work == ThreadStatusDone && after.failed:
		return ThreadStatusDone
	}
	return ""
}

// followupLine is the line of work a new run of the ticket joins: that of the result it updates, or else the one that
// speaks for the ticket. Nearly every ticket has one line, which this finds without reading the runs.
func followupLine(ctx context.Context, tx *sql.Tx, threadID, updateOf string, snapshot func(ctx context.Context, tx *sql.Tx, id, principalID string) (ThreadSnapshot, error)) (string, error) {
	var several bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_thread_jobs WHERE thread_id=$1 AND line<>'')`, threadID).Scan(&several); err != nil {
		return "", errors.New("read the lines of work of a Thread")
	}
	if !several {
		return "", nil
	}
	current, err := snapshot(ctx, tx, threadID, "")
	if err != nil {
		return "", err
	}
	return current.followupLine(updateOf), nil
}

func (s ThreadSnapshot) followupLine(updateOf string) string {
	if updateOf != "" {
		return s.lineOf(updateOf)
	}
	if jobs := s.Current().Jobs; len(jobs) > 0 {
		return jobs[len(jobs)-1].Line
	}
	return ""
}
