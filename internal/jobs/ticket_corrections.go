package restjobs

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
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

// Updating only the pull request description still returns a Provider outcome.
func (s ThreadSnapshot) unchangedCorrection(e *VerificationEvidence) bool {
	last := len(s.Jobs) - 1
	p := s.Jobs[last].Provider
	if p == nil {
		return len(e.Changes) == 0 && !e.ChangesTruncated
	}
	for _, job := range slices.Backward(s.Jobs[:last]) {
		if q := job.Provider; q != nil && q.Provider == p.Provider && q.Repository == p.Repository && q.Number == p.Number && q.Branch == p.Branch {
			return q.Commit == p.Commit
		}
	}
	return false
}

func correctionSentence(text string, limit int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	text = strings.TrimRight(fmt.Sprintf("%.*s", limit, text), " .!?:;,")
	return text + "."
}

func (s ThreadSnapshot) stuck(report *CheckReport, github *GitHubChecks) *AwaitingAnswer {
	step := s.Steps[len(s.Steps)-1]
	why := "The new plan did not help."
	if !step.correctionLeft() {
		why = "Five corrections did not finish it."
	}
	// seen is only what Factory knows. proof is the checker's own words, which are not part of what happened.
	seen, proof := "No files changed.", ""
	choices := []AnswerChoice{{"Try another way", "Make a new plan from what failed."}, {"Explain the gap", "Say what stopped the work and what you need."}}
	if github != nil {
		seen = "GitHub still fails: " + correctionSentence(strings.Join(github.names(), ", "), 80)
	} else if report != nil {
		seen = fmt.Sprintf("Met %d of %d.", len(report.Results)-unmet(report, nil), len(report.Results))
		for _, result := range report.Results {
			if result.Passed != nil && !*result.Passed {
				proof = " " + correctionSentence(result.Proof, 80)
				break
			}
		}
	} else {
		choices = slices.Insert(choices, 1, AnswerChoice{"Check first", "See if the work is already there."})
	}
	// Keep one short reply per correction within MaxAwaitingQuestionRunes,
	// even when the agent resumed after a question.
	var attempts [maxCorrections]string
	for _, turn := range s.series() {
		if turn.Kind != "build" || turn.Round == 1 {
			continue
		}
		i := slices.IndexFunc(s.Jobs, func(j Snapshot) bool { return j.ID == turn.JobID })
		if i >= 0 && s.Jobs[i].Status == StatusSucceeded && s.Jobs[i].Verification != nil {
			reply := strings.TrimSpace(s.Jobs[i].Verification.Reply)
			if reply != "" {
				attempts[turn.Round-2] = fmt.Sprintf("%d: %s", turn.Round-1, correctionSentence(reply, 55))
			}
		}
	}
	tried := []string{why}
	for _, attempt := range attempts {
		if attempt != "" {
			tried = append(tried, attempt)
		}
	}
	// A Unicode line separator preserves the question's no-control-characters contract.
	const need = "What should the builder try next?"
	return factoryAsks(strings.Join(append(tried, seen+proof, need), "\u2028"), why+" "+seen, need, choices...)
}
