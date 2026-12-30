package restjobs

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
	latest := &s.Jobs[len(s.Jobs)-1]
	d.LatestID = latest.ID
	if len(s.Steps) == 0 {
		d.Result = latest
		return d
	}
	step := s.Steps[len(s.Steps)-1]
	if s.PersonalWork() || !latest.Status.Terminal() {
		return d
	}
	// Updating a pull request changes its delivery, not whose turn it is.
	for i := len(s.Jobs) - 1; i > 0 && latest.Request.UpdateOf != ""; i-- {
		latest = &s.Jobs[i-1]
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
	if step.Checker == SkipStep && s.StepTurn() != NobodyTurn {
		return d
	}
	var result *Snapshot
	if step.Builder == SkipStep {
		// A standalone check only answers for itself, even after a rejected build.
		if step.JobID != latest.ID || latest.Provider != nil || latest.Verification == nil || !latest.Verification.AnswerOnly() {
			return d
		}
		result = latest
	} else {
		for i := len(s.Steps) - 1; i >= 0; i-- {
			if s.Steps[i].Kind != "build" {
				continue
			}
			for j := len(s.Jobs) - 1; j >= 0; j-- {
				if s.Jobs[j].ID == s.Steps[i].JobID {
					result = &s.Jobs[j]
					break
				}
			}
			break
		}
	}
	if result != nil && result.Provider != nil {
		for i := range s.Jobs {
			update := &s.Jobs[i]
			if update.Request.UpdateOf == result.ID && update.Status == StatusSucceeded && update.Provider != nil {
				result = update
			}
		}
	}
	if result == nil || result.Status != StatusSucceeded || result.AwaitingAnswer() {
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
