package livepage

import (
	"slices"
	"strings"
	"unicode/utf16"
)

// maxFinishedDelegations caps the finished delegations a session remembers; active ones are always kept.
const maxFinishedDelegations = 100

// maxLineDiffCells bounds the table of the line diff. Past it the changed lines become one suggestion.
const maxLineDiffCells = 1 << 20

// DelegationFinished reports whether status is one a delegation ends in.
func DelegationFinished(status string) bool {
	return status == DelegationDone || status == DelegationFailed || status == DelegationCancelled
}

// UpdateDelegation records the latest state of one of the page's delegations and sends it to
// everyone on the page: delegation.done when it finished, delegation.status otherwise. The caller
// sends a finished delegation once. It returns the event's seq.
func (s *Session) UpdateDelegation(delegation Delegation) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.storeDelegation(delegation)
	eventType := EventDelegationStatus
	if DelegationFinished(delegation.Status) {
		eventType = EventDelegationDone
	}
	return s.emit(eventType, func(seq int) any { return DelegationEvent{Seq: seq, Delegation: delegation} })
}

// SeedDelegations records delegations that started before this session, without sending events, so
// the snapshot lists the active ones.
func (s *Session) SeedDelegations(delegations []Delegation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, delegation := range delegations {
		s.storeDelegation(delegation)
	}
}

func (s *Session) storeDelegation(delegation Delegation) {
	index := slices.IndexFunc(s.delegations, func(d Delegation) bool { return d.ID == delegation.ID })
	if index >= 0 {
		s.delegations[index] = delegation
	} else {
		s.delegations = append(s.delegations, delegation)
	}
	finished := 0
	for _, d := range s.delegations {
		if DelegationFinished(d.Status) {
			finished++
		}
	}
	for i := 0; finished > maxFinishedDelegations && i < len(s.delegations); {
		if DelegationFinished(s.delegations[i].Status) {
			s.delegations = slices.Delete(s.delegations, i, i+1)
			finished--
			continue
		}
		i++
	}
}

// HasOpenSuggestions reports whether the page holds suggestions nobody has decided.
func (s *Session) HasOpenSuggestions() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, suggestion := range s.suggestions {
		if suggestion.Status == SuggestionOpen || suggestion.Status == SuggestionOutdated {
			return true
		}
	}
	return false
}

func (s *Session) openSuggestions() int {
	open := 0
	for _, suggestion := range s.suggestions {
		if suggestion.Status == SuggestionOpen {
			open++
		}
	}
	return open
}

// MapSelection maps a selection made at rev to the current revision, as suggestions are mapped,
// and returns the current text between the mapped positions. It reports false when rev is not in
// the step log or the range is not a range of the page at rev.
func (s *Session) MapSelection(rev, from, to int) (int, int, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rev < s.logBase() || rev > s.rev || from < 0 || from > to {
		return 0, 0, "", false
	}
	steps := s.log[rev-s.logBase():]
	length := utf16Len(s.text)
	if len(steps) > 0 {
		length = steps[0].Changes.Length()
	}
	if to > length {
		return 0, 0, "", false
	}
	for _, step := range steps {
		from, to = mapRange(step.Changes, from, to)
	}
	doc := utf16.Encode([]rune(s.text))
	if splitsPair(doc, from) || splitsPair(doc, to) {
		return 0, 0, "", false
	}
	return from, to, string(utf16.Decode(doc[from:to])), true
}

// AddSuggestionsOnText adds an agent's result whose positions are in baseText, a text the page is
// not known to have had at any revision still in the log. The change from baseText to the current
// text, line by line, is taken as one step: a suggestion whose range that change touches is added
// as outdated. It refuses as AddSuggestions does.
func (s *Session) AddSuggestionsOnText(author User, delegationID, baseText string, inputs []SuggestionInput) ([]Suggestion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.openSuggestions()+len(inputs) > MaxOpenSuggestions {
		return nil, ErrTooManySuggestions
	}
	changes := lineChanges(baseText, s.text)
	return s.addSuggestions(author, delegationID, utf16Len(baseText), []ChangeSet{changes}, inputs)
}

// lineChanges is the change from before to after as one ChangeSet with a section per run of
// changed lines, so a suggestion mapped over it is outdated only where the lines changed.
func lineChanges(before, after string) ChangeSet {
	out := ChangeSet{}
	pos := 0
	for _, input := range lineReplacements(before, after, trimmedSuggestion) {
		if input.From > pos {
			out = append(out, ChangeSection{Keep: input.From - pos})
		}
		section := ChangeSection{Delete: input.To - input.From, Replace: true}
		if input.Insert != "" {
			section.Insert = strings.Split(input.Insert, "\n")
		}
		out = append(out, section)
		pos = input.To
	}
	if length := utf16Len(before); length > pos {
		out = append(out, ChangeSection{Keep: length - pos})
	}
	return out
}

// lineReplacements is the change from before to after as one replacement per run of changed lines,
// each cut down by trim. Positions are UTF-16 code units in before.
func lineReplacements(before, after string, trim func(from int, removed, added string) SuggestionInput) []SuggestionInput {
	a, b := strings.SplitAfter(before, "\n"), strings.SplitAfter(after, "\n")
	if before == "" {
		a = nil
	}
	if after == "" {
		b = nil
	}
	// offsets[i] is where line i of before starts.
	offsets := make([]int, len(a)+1)
	for i, line := range a {
		offsets[i+1] = offsets[i] + utf16Len(line)
	}
	var out []SuggestionInput
	for _, hunk := range lineHunks(a, b) {
		from := offsets[hunk.aFrom]
		removed := strings.Join(a[hunk.aFrom:hunk.aTo], "")
		added := strings.Join(b[hunk.bFrom:hunk.bTo], "")
		out = append(out, trim(from, removed, added))
	}
	return out
}

// trimmedSuggestion is the replacement of removed, at from, by added, without the characters both
// start or end with.
func trimmedSuggestion(from int, removed, added string) SuggestionInput {
	input := SuggestionInput{From: from, To: from + utf16Len(removed), Insert: added}
	if removed == added {
		return input
	}
	changes := Diff(removed, added)
	if len(changes) > 0 && !changes[0].Replace {
		input.From += changes[0].Keep
	}
	if last := changes[len(changes)-1]; len(changes) > 1 && !last.Replace {
		input.To -= last.Keep
	}
	for _, section := range changes {
		if section.Replace {
			input.Insert = strings.Join(section.Insert, "\n")
		}
	}
	return input
}

// lineHunk replaces lines aFrom..aTo of before with lines bFrom..bTo of after.
type lineHunk struct{ aFrom, aTo, bFrom, bTo int }

// lineHunks finds the runs of lines that differ, by the longest common subsequence of the lines
// between the common first and last lines.
func lineHunks(a, b []string) []lineHunk {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	midA, midB := a[prefix:len(a)-suffix], b[prefix:len(b)-suffix]
	if len(midA) == 0 && len(midB) == 0 {
		return nil
	}
	n, m := len(midA), len(midB)
	if n == 0 || m == 0 || (n+1)*(m+1) > maxLineDiffCells {
		return []lineHunk{{prefix, prefix + n, prefix, prefix + m}}
	}
	// common[i][j] is the length of the longest common subsequence of midA[i:] and midB[j:].
	common := make([]int32, (n+1)*(m+1))
	at := func(i, j int) int32 { return common[i*(m+1)+j] }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if midA[i] == midB[j] {
				common[i*(m+1)+j] = at(i+1, j+1) + 1
			} else {
				common[i*(m+1)+j] = max(at(i+1, j), at(i, j+1))
			}
		}
	}
	var hunks []lineHunk
	open := false
	var current lineHunk
	i, j := 0, 0
	for i < n || j < m {
		if i < n && j < m && midA[i] == midB[j] {
			if open {
				current.aTo, current.bTo = prefix+i, prefix+j
				hunks = append(hunks, current)
				open = false
			}
			i++
			j++
			continue
		}
		if !open {
			current = lineHunk{aFrom: prefix + i, bFrom: prefix + j}
			open = true
		}
		if j < m && (i == n || at(i, j+1) >= at(i+1, j)) {
			j++
		} else {
			i++
		}
	}
	if open {
		current.aTo, current.bTo = prefix+i, prefix+j
		hunks = append(hunks, current)
	}
	return hunks
}
