package restjobs

import "slices"

// An Update is a delivery attempt, never a turn. Keep the actual job list for
// history positions and optimistic concurrency, including an Update in flight.
func (s ThreadSnapshot) stepHistory() []Snapshot {
	if len(s.Steps) == 0 {
		return s.Jobs
	}
	update := func(j Snapshot) bool { return j.Request.UpdateOf != "" }
	if !slices.ContainsFunc(s.Jobs, update) {
		return s.Jobs
	}
	return slices.DeleteFunc(slices.Clone(s.Jobs), update)
}

// DeliveredResult follows the current Build, not a previous round's files.
// A standalone Check answers only for itself. Only a publication to the same
// open pull request can replace a delivery, never an Update's local reply.
func (s ThreadSnapshot) DeliveredResult() *Snapshot {
	if len(s.Steps) == 0 {
		return nil
	}
	step := s.Steps[len(s.Steps)-1]
	if step.Builder != SkipStep {
		for i := len(s.Steps) - 1; i >= 0; i-- {
			step = s.Steps[i]
			if step.Kind == "build" {
				break
			}
		}
		if step.Kind != "build" {
			return nil
		}
	}
	var result *Snapshot
	for i := range s.Jobs {
		job := &s.Jobs[i]
		if job.Status != StatusSucceeded || job.AwaitingAnswer() {
			continue
		}
		if job.ID == step.JobID {
			if step.Builder == SkipStep && (job.Provider != nil || job.Verification == nil || !job.Verification.AnswerOnly()) {
				return nil
			}
			result = job
		} else if result != nil && job.Request.UpdateOf == result.ID && result.Provider != nil && job.Provider != nil {
			p, q := result.Provider, job.Provider
			if q.State == "open" && q.Commit != "" && q.Provider == p.Provider && q.Repository == p.Repository && q.Number == p.Number && q.Branch == p.Branch {
				result = job
			}
		}
	}
	return result
}

// TicketReview identifies the result separately from the last admitted job.
// A withdrawn Check can leave its earlier attempts in the history.
type TicketReview struct {
	LatestID    string    `json:"latest_id,omitempty"`
	JobID       string    `json:"job_id,omitempty"`
	Paired      bool      `json:"paired,omitempty"`
	SendBack    bool      `json:"send_back,omitempty"`
	CommentBack bool      `json:"comment_back,omitempty"`
	TakeOver    bool      `json:"take_over,omitempty"`
	Restart     bool      `json:"restart,omitempty"`
	Result      *Snapshot `json:"-"`
}

// ReviewDecision is also called under the assignment lock, after replaying
// idempotent writes. Delivery and viewer permissions can narrow its offer.
func (s ThreadSnapshot) ReviewDecision() TicketReview {
	var d TicketReview
	if len(s.Jobs) == 0 {
		return d
	}
	// Any newer run makes an approval out of date, also one in another line of work.
	d.LatestID = s.Jobs[len(s.Jobs)-1].ID
	s = s.Current()
	if len(s.Jobs) == 0 {
		return d
	}
	latest := &s.Jobs[len(s.Jobs)-1]
	if len(s.Steps) == 0 {
		d.Result = latest
		return d
	}
	step := s.Steps[len(s.Steps)-1]
	history := s.stepHistory()
	if s.PersonalWork() || len(history) == 0 {
		return d
	}
	latest = &history[len(history)-1]
	if !latest.Status.Terminal() {
		return d
	}
	paired := step.Builder != SkipStep && step.Checker != SkipStep && step.Checker != OwnerStep
	if s.Thread.CompletedAt == nil && step.JobID == latest.ID {
		stopped := latest.Status == StatusFailed || latest.Status == StatusCanceled
		pairDecision := paired && (stopped || step.Report != nil)
		d.Paired = pairDecision && s.hasCriteria
		d.SendBack = d.Paired
		d.CommentBack = !s.hasCriteria && stopped && step.Kind == "check"
		d.TakeOver = d.Paired && step.Round == 2 && step.Report != nil && step.Report.Answer == "needs_changes" && latest.AwaitingAnswer()
		d.Restart = !paired && stopped
		if step.Kind == "check" {
			d.Restart = s.hasCriteria && (d.Restart || step.finished && step.Report == nil || step.Report != nil && step.Report.Stale)
		}
	}
	if !s.hasCriteria && s.Thread.CompletedAt == nil && s.StepTurn() == NobodyTurn {
		d.CommentBack = true
	}
	if g := s.githubChecks(); g.blocks() {
		d.TakeOver = g.State == "waiting" || g.State == "offline" || g.State == "failed"
		return d
	}
	if step.Checker == SkipStep && s.StepTurn() != NobodyTurn {
		return d
	}
	result := s.DeliveredResult()
	if result == nil {
		return d
	}
	if step.Checker != SkipStep && (s.hasCriteria || !step.finished) {
		r := step.Report
		if step.Kind != "check" || step.JobID != latest.ID || latest.Status != StatusSucceeded || latest.AwaitingAnswer() || r == nil || r.Stale || r.Answer != "good" || len(r.Results) == 0 {
			return d
		}
		if (result.Provider == nil) != (r.Commit == "") {
			return d
		}
	}
	// The original publication remains immutable. Only approval targets the
	// commit pinned to this Check, even if the branch moved since Build.
	if r := step.Report; r != nil && !r.Stale && r.Commit != "" && result.Provider != nil && step.Checker != SkipStep {
		checked, delivery := *result, *result.Provider
		delivery.Commit = r.Commit
		checked.Provider = &delivery
		result = &checked
	}
	d.Result = result
	d.JobID = result.ID
	return d
}
