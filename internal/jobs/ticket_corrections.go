package restjobs

import (
	"fmt"
	"slices"
	"strings"
)

const maxCorrections = 5

func (step TicketStep) correctionLeft() bool { return step.Round <= maxCorrections }

func unmet(report *CheckReport, checks *GitHubChecks) int {
	n := 0
	for _, result := range report.Results {
		if result.Passed == nil || !*result.Passed {
			n++
		}
	}
	if checks != nil {
		for _, failure := range checks.Failed {
			if failure.Blocking() {
				n++
			}
		}
	}
	return n
}

// A Send back starts a new series. Compare criterion revisions, not the stale
// flag: a correction's own push can mark the previous commit stale.
func (s ThreadSnapshot) series() []TicketStep {
	for i, step := range slices.Backward(s.Steps) {
		if step.Kind == "build" && step.Round == 1 {
			return s.Steps[i:]
		}
	}
	return s.Steps
}

// The caller supplies the result being settled. It isn't stored yet. A nil
// report means the builder returned no changes and cannot claim progress.
func (s ThreadSnapshot) correction(report *CheckReport, github *GitHubChecks) (TicketStep, bool) {
	step := s.Steps[len(s.Steps)-1]
	if !step.correctionLeft() || step.Builder == OwnerStep || step.Builder == SkipStep {
		return TicketStep{}, false
	}
	newPlan := report == nil
	if report != nil && step.Round > 1 {
		criteria := make([]Criterion, len(report.Results))
		for i, result := range report.Results {
			criteria[i] = Criterion{ID: result.ID, Revision: result.Revision}
		}
		count := unmet(report, github)
		for _, prior := range slices.Backward(s.series()) {
			if prior.Round >= step.Round || prior.Report == nil {
				continue
			}
			if !prior.Report.matches(criteria) {
				break
			}
			if prior.Report.Answer == "needs_changes" || prior.GitHub.fixable() {
				if count >= unmet(prior.Report, prior.GitHub) {
					newPlan = true
					break
				}
			}
		}
	}
	if newPlan && step.NewPlan {
		return TicketStep{}, false
	}
	return TicketStep{Kind: "build", Round: step.Round + 1, Builder: step.Builder, Checker: step.Checker, NewPlan: newPlan}, true
}

func (s ThreadSnapshot) stuck(report *CheckReport, github *GitHubChecks) string {
	step := s.Steps[len(s.Steps)-1]
	why := "The new plan did not help."
	if !step.correctionLeft() {
		why = "Used all five corrections."
	}
	seen := "No files changed."
	if github != nil {
		seen = fmt.Sprintf("GitHub still fails: %.80s.", strings.Join(github.names(), ", "))
	} else if report != nil {
		seen = fmt.Sprintf("Met %d of %d.", len(report.Results)-unmet(report, nil), len(report.Results))
		for _, result := range report.Results {
			if result.Passed != nil && !*result.Passed {
				seen += fmt.Sprintf(" %.80s", strings.Join(strings.Fields(result.Proof), " "))
				break
			}
		}
	}
	// Keep one short reply per correction within MaxAwaitingQuestionRunes,
	// even when the agent resumed after a question.
	var attempts [maxCorrections]string
	for _, turn := range s.series() {
		if turn.Kind != "build" || turn.Round == 1 {
			continue
		}
		i := slices.IndexFunc(s.Jobs, func(j Snapshot) bool { return j.ID == turn.JobID })
		if i >= 0 && s.Jobs[i].Verification != nil {
			reply := strings.Join(strings.Fields(s.Jobs[i].Verification.Reply), " ")
			if reply != "" {
				attempts[turn.Round-2] = fmt.Sprintf("%d: %.60s", turn.Round-1, reply)
			}
		}
	}
	tried := []string{why}
	for _, attempt := range attempts {
		if attempt != "" {
			tried = append(tried, attempt)
		}
	}
	return strings.Join(append(tried, seen, "What should the builder try next?"), " ")
}
