package restapi

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/livepage"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// Delegation limits and timings. Delegations are kept in the server's job store, so an API restart
// follows their jobs again; with the memory store a restart forgets them, though each job carries on.
const (
	maxDelegationInstructionBytes = 4 << 10
	maxDelegationQuoteBytes       = 16 << 10
	maxDelegationHeadings         = 6
	maxDelegationHeadingBytes     = 256
	// maxDelegationSectionQuote caps the section text quoted in the agent's task.
	maxDelegationSectionQuote = 16 << 10
	// maxFinishedDelegations caps the finished delegations remembered for GET.
	maxFinishedDelegations = 1000
	// delegationApplyTimeout bounds reading an agent's result and adding it to the page.
	delegationApplyTimeout = 2 * time.Minute

	automaticAgentID = "automatic"
)

// Activity lines, each read from the job's real state.
const (
	activityQueued  = "Waiting for an agent"
	activityRunning = "Working on it"
	activityWaiting = "Waiting to add the changes"
	activityFailed  = "The agent couldn't finish this"
	activityLost    = "The agent's work could not be found"
	activityUnread  = "The agent's changes could not be read"
	activityUnsaved = "The page could not be saved before adding the changes"
	activityRefused = "The changes could not be added to the page"
)

// stageActivity is the line for a running job's stage.
var stageActivity = map[string]string{
	"requirements": "Reading the request",
	"implement":    "Making the change",
	"review":       "Checking the change",
	"document":     "Writing up the change",
}

// delegationResults reads and discards an agent's result in a notebook. It runs through the
// Worker, or the database for notes kept there, unless a test replaces it.
type delegationResults interface {
	ResultPage(ctx context.Context, notebook, jobID, pagePath string) (projectsfolder.ResultPageText, error)
	Discard(ctx context.Context, notebook, jobID string) error
}

type workerResults struct{ h *Handler }

func (r workerResults) ResultPage(ctx context.Context, notebook, jobID, pagePath string) (projectsfolder.ResultPageText, error) {
	data, err := r.h.backend.callNotebook(ctx, "result_page", notebook, map[string]string{"short_id": jobID[:8], "path": pagePath})
	if err != nil {
		return projectsfolder.ResultPageText{}, err
	}
	var page projectsfolder.ResultPageText
	if err := json.Unmarshal(data, &page); err != nil {
		return projectsfolder.ResultPageText{}, err
	}
	return page, nil
}

func (r workerResults) Discard(ctx context.Context, notebook, jobID string) error {
	_, err := r.h.backend.callNotebook(ctx, "discard", notebook, map[string]string{"short_id": jobID[:8]})
	return err
}

func (h *Handler) delegationResults(entry *delegationEntry) delegationResults {
	if h.results != nil {
		return h.results
	}
	if strings.HasPrefix(entry.pagePath, liveNotePrefix) {
		return databaseResults{h: h, person: entry.delegation.RequestedBy.ID}
	}
	return workerResults{h: h}
}

// liveDelegations holds this process's delegations. Its lock is taken before the live pages' lock and
// before any session's.
type liveDelegations struct {
	// createMu serializes creation, so two requests with one Idempotency-Key admit one job.
	createMu sync.Mutex

	mu       sync.Mutex
	byID     map[string]*delegationEntry
	finished []string
	answers  map[string]liveAnswer
	order    []liveAnswerKey
}

type delegationEntry struct {
	delegation livepage.Delegation
	// pagePath is the key of the live page: the page's path, or livePageKey for a note in the database.
	pagePath string
	job      string
}

func newLiveDelegations() *liveDelegations {
	return &liveDelegations{byID: map[string]*delegationEntry{}, answers: map[string]liveAnswer{}}
}

func (d *liveDelegations) answer(key string, now time.Time) (liveAnswer, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	drop := 0
	for drop < len(d.order) && now.Sub(d.order[drop].at) > livepage.IdempotencyTTL {
		delete(d.answers, d.order[drop].key)
		drop++
	}
	d.order = d.order[drop:]
	answer, ok := d.answers[key]
	return answer, ok
}

func (d *liveDelegations) remember(key string, answer liveAnswer, now time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.answers[key] = answer
	d.order = append(d.order, liveAnswerKey{key: key, at: now})
	if len(d.order) > maxLiveAnswers {
		delete(d.answers, d.order[0].key)
		d.order = d.order[1:]
	}
}

// serveDelegations answers the delegation routes of a notebook.
func (h *Handler) serveDelegations(w http.ResponseWriter, r *http.Request, route notebookRoute, principal string) {
	if route.delegation == "" {
		h.createDelegation(w, r, route.name, principal)
		return
	}
	if route.cancel && !h.live.canEdit(principal) {
		writeLiveError(w, liveError(livepage.CodeReadOnly, "You may read this page but not edit it."))
		return
	}
	delegations := h.live.delegations
	delegations.mu.Lock()
	entry := delegations.byID[route.delegation]
	if entry == nil || entry.delegation.Notebook != route.name {
		delegations.mu.Unlock()
		writeLiveError(w, liveError(livepage.CodeNotFound, "No such delegation."))
		return
	}
	if !route.cancel {
		delegation := entry.delegation
		delegations.mu.Unlock()
		writeJSON(w, http.StatusOK, delegation)
		return
	}
	if livepage.DelegationFinished(entry.delegation.Status) {
		delegations.mu.Unlock()
		writeLiveError(w, liveError(livepage.CodeDelegationFinished, "This work already finished."))
		return
	}
	// A job that already ended is left to the watcher, which discards a result nobody wants.
	if _, err := h.manager.Cancel(entry.job); err != nil && !errors.Is(err, restjobs.ErrInvalidTransition) {
		delegations.mu.Unlock()
		h.writeManagerError(w, err)
		return
	}
	h.finishDelegationLocked(entry, livepage.DelegationCancelled, "", nil)
	cancelled := entry.delegation
	delegations.mu.Unlock()
	writeJSON(w, http.StatusOK, cancelled)
}

// delegationRequest is a checked request: its page path and the text the agent is asked about.
type delegationRequest struct {
	livepage.DelegationRequest
	pagePath string
	agent    livepage.User
	quoted   string
}

func (h *Handler) createDelegation(w http.ResponseWriter, r *http.Request, notebook, principal string) {
	if !h.live.canEdit(principal) {
		writeLiveError(w, liveError(livepage.CodeReadOnly, "You may read this page but not edit it."))
		return
	}
	key, ok := liveIdempotencyKeyOf(w, r)
	if !ok {
		return
	}
	var request livepage.DelegationRequest
	body, ok := decodeLiveJSON(w, r, &request, maxLiveBodyBytes, false)
	if !ok {
		return
	}
	delegations := h.live.delegations
	delegations.createMu.Lock()
	defer delegations.createMu.Unlock()
	answerKey := principal + "\x00" + notebook + "\x00" + key
	digest := sha256.Sum256(body)
	now := h.live.clock.Now()
	if answer, ok := delegations.answer(answerKey, now); ok {
		if answer.request != digest {
			writeLiveError(w, liveError(livepage.CodeIdempotencyConflict, "The Idempotency-Key was used with a different request."))
			return
		}
		writeLiveAnswer(w, answer)
		return
	}
	checked, err := h.checkDelegation(notebook, request)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	if !h.executionReady() {
		writeError(w, http.StatusServiceUnavailable, "execution_not_ready", "No agent is ready yet. An admin needs to finish AI model setup.")
		return
	}
	if allowed, _, _ := h.repositoryAdmission(r.Context(), notebook); !allowed {
		writeLiveError(w, liveError(livepage.CodeNotFound, "No such notebook."))
		return
	}
	pageKey, err := h.livePageKey(r.Context(), notebook, checked.pagePath)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	live, err := h.live.ensure(r.Context(), h.pages, notebook, pageKey)
	if err != nil {
		writeLiveError(w, err)
		return
	}
	// A session opened only for this request is dropped when nobody uses it.
	h.live.clock.AfterFunc(liveDropAfter, func() { h.dropLiveIfIdle(live) })
	if err := h.checkTarget(live, &checked); err != nil {
		writeLiveError(w, err)
		return
	}
	// The agent starts from the page on disk, so the page is saved first.
	if _, err := h.checkpointLive(r.Context(), live, false); err != nil {
		writeLiveError(w, err)
		return
	}
	task := delegationTask(checked, h.parentInstruction(notebook, request.ParentID))
	if len(task) > h.config.MaxTaskBytes {
		writeLiveError(w, liveError(livepage.CodeInvalidRequest, "The request and the text it is about are too long for one agent request."))
		return
	}
	id := "d-" + newLiveEpoch()
	agentName := request.Agent
	if agentName == automaticAgentID {
		agentName = ""
	}
	note, _ := strings.CutPrefix(pageKey, liveNotePrefix)
	if note == pageKey {
		note = ""
	}
	job, _, err := h.manager.AdmitAs(id, principal, restjobs.Request{Repository: notebook, Task: task, Agent: agentName, Note: note})
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	stamp := now.UTC().Format(time.RFC3339)
	entry := &delegationEntry{
		pagePath: pageKey,
		job:      job.ID,
		delegation: livepage.Delegation{
			ID:          id,
			Notebook:    notebook,
			Page:        request.Page,
			Target:      request.Target,
			Agent:       checked.agent,
			Instruction: request.Instruction,
			Result:      request.Result,
			Status:      livepage.DelegationQueued,
			Activity:    activityQueued,
			ParentID:    request.ParentID,
			RequestedBy: livepage.User{ID: principal, Name: h.PersonName(principal), Kind: livepage.KindPerson},
			CreatedAt:   stamp,
			UpdatedAt:   stamp,
		},
	}
	delegations.mu.Lock()
	// A delegation that cannot be kept would be lost on restart with its job running on, so the job
	// is cancelled and the request refused.
	if err := h.keepDelegationLocked(entry); err != nil {
		delegations.mu.Unlock()
		_, _ = h.manager.Cancel(job.ID)
		writeLiveError(w, liveError(livepage.CodeNotebookUnavailable, "The work could not be kept; try again."))
		return
	}
	delegations.byID[id] = entry
	h.emitDelegationLocked(entry)
	created := entry.delegation
	delegations.mu.Unlock()
	go h.watchDelegation(id)

	data, err := json.Marshal(created)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Internal server error.")
		return
	}
	answer := liveAnswer{request: digest, status: http.StatusCreated, body: data}
	delegations.remember(answerKey, answer, now)
	writeLiveAnswer(w, answer)
}

// checkDelegation checks a request's fields. A pr result or a card target is not_supported: neither
// has a path through the notebook job machinery yet.
func (h *Handler) checkDelegation(notebook string, request livepage.DelegationRequest) (delegationRequest, error) {
	invalid := func(message string) (delegationRequest, error) {
		return delegationRequest{}, liveError(livepage.CodeInvalidRequest, message)
	}
	checked := delegationRequest{DelegationRequest: request}
	target := request.Target
	switch target.Kind {
	case livepage.TargetSelection:
		if target.From == nil || target.To == nil || target.Rev == nil || *target.From < 0 || *target.From >= *target.To || *target.Rev < 0 {
			return invalid("A selection needs from before to, and the rev they are at.")
		}
		if target.Quote == "" || len(target.Quote) > maxDelegationQuoteBytes {
			return invalid("A selection needs its quote, at most 16 KiB.")
		}
		if target.HeadingPath != nil || target.CardID != "" {
			return invalid("A selection takes from, to, rev and quote only.")
		}
		checked.quoted = target.Quote
	case livepage.TargetSection:
		if len(target.HeadingPath) == 0 || len(target.HeadingPath) > maxDelegationHeadings {
			return invalid("A section needs its heading path, at most six headings.")
		}
		for _, heading := range target.HeadingPath {
			if strings.TrimSpace(heading) == "" || len(heading) > maxDelegationHeadingBytes {
				return invalid("Each heading in the path must be a heading's text.")
			}
		}
		if target.From != nil || target.To != nil || target.Rev != nil || target.Quote != "" || target.CardID != "" {
			return invalid("A section takes heading_path only.")
		}
	case livepage.TargetCard:
		if target.CardID == "" || request.Page != "" {
			return invalid("A card target needs card_id and no page.")
		}
	default:
		return invalid("target.kind must be selection, section or card.")
	}
	if strings.TrimSpace(request.Instruction) == "" || len(request.Instruction) > maxDelegationInstructionBytes {
		return invalid("Say what the agent should do, in at most 4 KiB.")
	}
	switch request.Result {
	case livepage.ResultSuggestions, livepage.ResultPR:
	default:
		return invalid("result must be suggestions or pr.")
	}
	if !restjobs.ValidAgentName(request.Agent) {
		return invalid("agent must be the name of a configured agent.")
	}
	if request.Agent != automaticAgentID {
		if message := h.agentChoiceError(request.Agent); message != "" {
			return invalid(message)
		}
	}
	if request.Agent == "" {
		request.Agent = automaticAgentID
	}
	checked.agent = livepage.User{ID: request.Agent, Name: agentLabel(request.Agent, h.agentStatuses()), Kind: livepage.KindAgent}
	if request.ParentID != "" {
		delegations := h.live.delegations
		delegations.mu.Lock()
		parent := delegations.byID[request.ParentID]
		ok := parent != nil && parent.delegation.Notebook == notebook && parent.delegation.Page == request.Page && livepage.DelegationFinished(parent.delegation.Status)
		delegations.mu.Unlock()
		if !ok {
			return invalid("parent_id must name a finished delegation on the same page.")
		}
	}
	if target.Kind == livepage.TargetCard {
		return delegationRequest{}, liveError(livepage.CodeNotSupported, "Cards are not available yet; delegate a selection or a section of a page.")
	}
	if request.Result == livepage.ResultPR {
		return delegationRequest{}, liveError(livepage.CodeNotSupported, "Pull request results are not available yet; choose suggestions instead.")
	}
	checked.pagePath = "pages/" + request.Page
	if !projectsfolder.ValidPagePath(checked.pagePath) {
		return invalid(projectsfolder.ErrBadPageName.Error())
	}
	return checked, nil
}

// checkTarget finds the target in the page as it is now: a selection mapped from its rev, which must
// still read as its quote, or the section under its heading path.
func (h *Handler) checkTarget(live *liveSession, checked *delegationRequest) error {
	target := checked.Target
	if target.Kind == livepage.TargetSection {
		section, ok := findSection(live.session.State().Text, target.HeadingPath)
		if !ok {
			return liveError(livepage.CodeTargetChanged, "The section's heading changed; pick the section again.")
		}
		checked.quoted = section
		return nil
	}
	_, _, text, ok := live.session.MapSelection(*target.Rev, *target.From, *target.To)
	if !ok {
		// A rev the session does not have, such as one from before an API restart: the text at the
		// same positions now must still be the quote.
		text, ok = utf16Slice(live.session.State().Text, *target.From, *target.To)
	}
	if !ok || text != target.Quote {
		return liveError(livepage.CodeTargetChanged, "The selected text changed; select it again.")
	}
	return nil
}

// utf16Slice returns text between two UTF-16 positions, or false when they are not positions of it.
func utf16Slice(text string, from, to int) (string, bool) {
	units := 0
	start, end := -1, -1
	for i, r := range text {
		if units == from {
			start = i
		}
		if units == to {
			end = i
		}
		if r >= 0x10000 {
			units += 2
		} else {
			units++
		}
	}
	if units == from {
		start = len(text)
	}
	if units == to {
		end = len(text)
	}
	if start < 0 || end < 0 || start > end {
		return "", false
	}
	return text[start:end], true
}

// findSection returns the Markdown of the section under headingPath: its heading line and every line
// up to the next heading at its level or above. Headings in fenced code do not count.
func findSection(text string, headingPath []string) (string, bool) {
	type heading struct {
		level int
		text  string
	}
	lines := strings.SplitAfter(text, "\n")
	var stack []heading
	fence := ""
	start, level := -1, 0
	offset := 0
	for _, line := range lines {
		trimmed := strings.TrimRight(line, "\r\n")
		if marker := fenceMarker(trimmed); marker != "" {
			switch {
			case fence == "":
				fence = marker
			case strings.HasPrefix(strings.TrimSpace(trimmed), fence):
				fence = ""
			}
		} else if fence == "" {
			if lvl, title, ok := atxHeading(trimmed); ok {
				if start >= 0 && lvl <= level {
					return text[start:offset], true
				}
				for len(stack) > 0 && stack[len(stack)-1].level >= lvl {
					stack = stack[:len(stack)-1]
				}
				stack = append(stack, heading{lvl, title})
				if start < 0 && len(stack) == len(headingPath) {
					match := true
					for i, h := range stack {
						if h.text != strings.TrimSpace(headingPath[i]) {
							match = false
							break
						}
					}
					if match {
						start, level = offset, lvl
					}
				}
			}
		}
		offset += len(line)
	}
	if start < 0 {
		return "", false
	}
	return text[start:], true
}

func fenceMarker(line string) string {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return ""
	}
	for _, marker := range []string{"```", "~~~"} {
		if strings.HasPrefix(trimmed, marker) {
			return marker
		}
	}
	return ""
}

// atxHeading reads a Markdown ATX heading line: its level and its text without closing hashes.
func atxHeading(line string) (int, string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	if len(line)-len(trimmed) > 3 {
		return 0, "", false
	}
	level := 0
	for level < len(trimmed) && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || (level < len(trimmed) && trimmed[level] != ' ' && trimmed[level] != '\t') {
		return 0, "", false
	}
	title := strings.TrimSpace(trimmed[level:])
	if stripped := strings.TrimRight(title, "#"); stripped != title && (stripped == "" || strings.HasSuffix(stripped, " ")) {
		title = strings.TrimSpace(stripped)
	}
	return level, title, true
}

// parentInstruction is the instruction of the delegation a send-back follows, or "".
func (h *Handler) parentInstruction(notebook, parentID string) string {
	if parentID == "" {
		return ""
	}
	delegations := h.live.delegations
	delegations.mu.Lock()
	defer delegations.mu.Unlock()
	if parent := delegations.byID[parentID]; parent != nil && parent.delegation.Notebook == notebook {
		return parent.delegation.Instruction
	}
	return ""
}

// delegationTask is the job's instruction: the person's words, where the target is, the target's text
// quoted exactly, and that only this page's changes come back.
func delegationTask(checked delegationRequest, parent string) string {
	quote := func(text string) []string {
		var lines []string
		for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			lines = append(lines, strings.TrimRight("> "+line, " "))
		}
		return lines
	}
	lines := []string{checked.Instruction, ""}
	if parent != "" {
		lines = append(lines, "This is a note on earlier work on the same text, which asked:")
		lines = append(lines, quote(parent)...)
		lines = append(lines, "")
	}
	lines = append(lines, pageLines(checked.pagePath), "")
	switch checked.Target.Kind {
	case livepage.TargetSection:
		section, cut := checked.quoted, false
		if len(section) > maxDelegationSectionQuote {
			section, cut = strings.ToValidUTF8(section[:maxDelegationSectionQuote], ""), true
		}
		lines = append(lines, "Section: "+strings.Join(checked.Target.HeadingPath, " > "), "", "The section, quoted exactly:")
		lines = append(lines, quote(section)...)
		if cut {
			lines = append(lines, "", "(The section is long, so only its start is quoted here.)")
		}
		lines = append(lines, "", "Work on this section. Read the rest of the page for context.")
	default:
		lines = append(lines, "Selected words, quoted exactly:")
		lines = append(lines, quote(checked.quoted)...)
		lines = append(lines, "", "Work on the selected words. Read the rest of the page for context.")
	}
	lines = append(lines, "Change only this page: your changes come back to the people editing it as suggestions, and changes to other pages are left out.")
	return strings.Join(lines, "\n")
}

// nameNote gives the task of delegationTask the path that the note has in the agent's copy.
func nameNote(task, path string) string {
	// The person's words come first and can look the same. The quoted text after it cannot: each line starts with ">".
	at := strings.LastIndex(task, "\n\nPage: ")
	if at < 0 {
		return task
	}
	rest := task[at+2:]
	return task[:at+2] + pageLines(path) + rest[max(strings.Index(rest, "\n\n"), 0):]
}

func pageLines(path string) string {
	return "Page: " + strings.TrimPrefix(path, "pages/") + "\nPath: " + path
}

// emitDelegationLocked sends the delegation's state to everyone on its page, when the page has a
// session. The caller holds the delegations' lock.
func (h *Handler) emitDelegationLocked(entry *delegationEntry) {
	if live := h.live.lookup(entry.delegation.Notebook, entry.pagePath); live != nil {
		live.session.UpdateDelegation(entry.delegation)
	}
}

// keepDelegationLocked writes a delegation's state to the store. The caller holds the delegations'
// lock.
func (h *Handler) keepDelegationLocked(entry *delegationEntry) error {
	if h.live.store == nil {
		return nil
	}
	data, err := json.Marshal(entry.delegation)
	if err != nil {
		return err
	}
	return h.live.store.SaveLiveDelegation(restjobs.LiveDelegation{
		ID:         entry.delegation.ID,
		Notebook:   entry.delegation.Notebook,
		Page:       entry.pagePath,
		JobID:      entry.job,
		Status:     entry.delegation.Status,
		Delegation: data,
	})
}

// finishDelegationLocked ends a delegation once. The caller holds the delegations' lock.
func (h *Handler) finishDelegationLocked(entry *delegationEntry, status, activity string, outcome *livepage.Outcome) {
	if livepage.DelegationFinished(entry.delegation.Status) {
		return
	}
	entry.delegation.Status = status
	entry.delegation.Activity = activity
	entry.delegation.Outcome = outcome
	entry.delegation.UpdatedAt = h.live.clock.Now().UTC().Format(time.RFC3339)
	// Best effort: a finish that is not kept is found again from the job after a restart.
	_ = h.keepDelegationLocked(entry)
	h.emitDelegationLocked(entry)
	h.rememberFinishedLocked(entry.delegation.ID)
}

// rememberFinishedLocked lists a finished delegation and forgets the oldest past the cap. The caller
// holds the delegations' lock.
func (h *Handler) rememberFinishedLocked(id string) {
	delegations := h.live.delegations
	delegations.finished = append(delegations.finished, id)
	for len(delegations.finished) > maxFinishedDelegations {
		oldest := delegations.finished[0]
		delete(delegations.byID, oldest)
		delegations.finished = delegations.finished[1:]
		if h.live.store != nil {
			_ = h.live.store.DeleteLiveDelegation(oldest)
		}
	}
}

// restoreLiveDelegations reads the kept delegations after an API start and follows the job of each
// one still queued or working, so its result is applied or discarded. A job that no longer exists
// ends its delegation as failed. A store that cannot be read fails the start.
func (h *Handler) restoreLiveDelegations() error {
	if h.live.store == nil {
		return nil
	}
	kept, err := h.live.store.ListLiveDelegations()
	if err != nil {
		return fmt.Errorf("read live delegations: %w", err)
	}
	var finished, active []*delegationEntry
	for _, record := range kept {
		var delegation livepage.Delegation
		if json.Unmarshal(record.Delegation, &delegation) != nil || delegation.ID != record.ID {
			continue
		}
		delegation.RequestedBy.Name = h.PersonName(delegation.RequestedBy.ID)
		if delegation.Agent.ID == automaticAgentID {
			delegation.Agent.Name = agentLabel(automaticAgentID, nil)
		}
		entry := &delegationEntry{delegation: delegation, pagePath: record.Page, job: record.JobID}
		if livepage.DelegationFinished(delegation.Status) {
			finished = append(finished, entry)
		} else {
			active = append(active, entry)
		}
	}
	slices.SortFunc(finished, func(a, b *delegationEntry) int {
		return cmp.Or(cmp.Compare(a.delegation.UpdatedAt, b.delegation.UpdatedAt), cmp.Compare(a.delegation.ID, b.delegation.ID))
	})
	delegations := h.live.delegations
	delegations.mu.Lock()
	for _, entry := range active {
		delegations.byID[entry.delegation.ID] = entry
	}
	for _, entry := range finished {
		delegations.byID[entry.delegation.ID] = entry
		h.rememberFinishedLocked(entry.delegation.ID)
	}
	delegations.mu.Unlock()
	for _, entry := range active {
		go h.watchDelegation(entry.delegation.ID)
	}
	return nil
}

// hasActiveDelegation reports whether an agent is still working on the page.
func (l *livePages) hasActiveDelegation(notebook, pagePath string) bool {
	l.delegations.mu.Lock()
	defer l.delegations.mu.Unlock()
	for _, entry := range l.delegations.byID {
		if entry.delegation.Notebook == notebook && entry.pagePath == pagePath && !livepage.DelegationFinished(entry.delegation.Status) {
			return true
		}
	}
	return false
}

// maxDelegationPause is how many times longer than usual a watcher waits between attempts while storage keeps failing.
const maxDelegationPause = 60

// watchDelegation follows the delegation's job until it ends, sending each change of status or
// activity. A job that succeeds after its delegation was cancelled has its result discarded.
// While storage or the Worker does not answer, it keeps the result and tries again, each time a little later.
func (h *Handler) watchDelegation(id string) {
	delegations := h.live.delegations
	pause := time.Duration(1)
	for {
		time.Sleep(pause * h.live.delegationPoll)
		delegations.mu.Lock()
		entry := delegations.byID[id]
		if entry == nil {
			delegations.mu.Unlock()
			return
		}
		jobID := entry.job
		finished := livepage.DelegationFinished(entry.delegation.Status)
		delegations.mu.Unlock()
		job, err := h.manager.Get(jobID)
		if err != nil && !errors.Is(err, restjobs.ErrNotFound) && !errors.Is(err, restjobs.ErrManagerClosed) {
			pause = min(2*pause, maxDelegationPause)
			continue
		}
		if err != nil {
			delegations.mu.Lock()
			h.finishDelegationLocked(entry, livepage.DelegationFailed, activityLost, nil)
			delegations.mu.Unlock()
			return
		}
		if job.ClaimedAgent != "" && !finished {
			label := agentLabel(job.ClaimedAgent, h.agentStatuses())
			delegations.mu.Lock()
			d := &entry.delegation
			if label != "" && d.Agent.ID == automaticAgentID && !livepage.DelegationFinished(d.Status) {
				d.Agent = livepage.User{ID: job.ClaimedAgent, Name: label, Kind: livepage.KindAgent}
				d.UpdatedAt = h.live.clock.Now().UTC().Format(time.RFC3339)
				_ = h.keepDelegationLocked(entry)
				h.emitDelegationLocked(entry)
			}
			delegations.mu.Unlock()
		}
		switch job.Status {
		case restjobs.StatusQueued, restjobs.StatusRunning:
			pause = 1
			if !finished {
				h.setDelegationActivity(entry, job)
			}
		case restjobs.StatusSucceeded:
			if finished {
				h.discardResult(context.Background(), entry)
				h.keepFinished(entry)
				return
			}
			ctx := h.notebookOperation(context.Background())
			if !h.applyDelegation(ctx, entry, job) {
				pause = min(2*pause, maxDelegationPause)
				continue
			}
			h.discardResult(ctx, entry)
			h.keepFinished(entry)
			return
		case restjobs.StatusCanceled:
			delegations.mu.Lock()
			h.finishDelegationLocked(entry, livepage.DelegationCancelled, "", nil)
			delegations.mu.Unlock()
			h.dropUnfinishedNotes(entry)
			return
		default:
			delegations.mu.Lock()
			h.finishDelegationLocked(entry, livepage.DelegationFailed, activityFailed, nil)
			delegations.mu.Unlock()
			h.dropUnfinishedNotes(entry)
			return
		}
	}
}

// setDelegationActivity sends a working job's status and activity when either changed.
func (h *Handler) setDelegationActivity(entry *delegationEntry, job restjobs.Snapshot) {
	status, activity := livepage.DelegationQueued, activityQueued
	if job.Status == restjobs.StatusRunning {
		status, activity = livepage.DelegationWorking, activityRunning
		if job.Progress != nil && stageActivity[job.Progress.Stage] != "" {
			activity = stageActivity[job.Progress.Stage]
		}
	}
	delegations := h.live.delegations
	delegations.mu.Lock()
	defer delegations.mu.Unlock()
	d := &entry.delegation
	if livepage.DelegationFinished(d.Status) || (d.Status == status && d.Activity == activity) {
		return
	}
	d.Status, d.Activity = status, activity
	d.UpdatedAt = h.live.clock.Now().UTC().Format(time.RFC3339)
	_ = h.keepDelegationLocked(entry)
	h.emitDelegationLocked(entry)
}

// keepFinished writes how a delegation ended until the store has it. Otherwise a restart much later would add the
// changes again, when the page no longer remembers that they were decided.
func (h *Handler) keepFinished(entry *delegationEntry) {
	delegations := h.live.delegations
	for pause := time.Duration(1); ; pause = min(2*pause, maxDelegationPause) {
		delegations.mu.Lock()
		var err error
		if delegations.byID[entry.delegation.ID] == entry {
			err = h.keepDelegationLocked(entry)
		}
		delegations.mu.Unlock()
		if err == nil || errors.Is(err, restjobs.ErrManagerClosed) {
			return
		}
		time.Sleep(pause * h.live.delegationPoll)
	}
}

// waitDelegationLocked says that the agent's changes are kept and will be added later. The caller holds the
// delegations' lock.
func (h *Handler) waitDelegationLocked(entry *delegationEntry, err error) {
	d := &entry.delegation
	if livepage.DelegationFinished(d.Status) || d.Activity == activityWaiting {
		return
	}
	log.Printf("live pages: an agent's changes wait, because the page or the result could not be reached (%T)", err)
	d.Status, d.Activity = livepage.DelegationWorking, activityWaiting
	d.UpdatedAt = h.live.clock.Now().UTC().Format(time.RFC3339)
	_ = h.keepDelegationLocked(entry)
	h.emitDelegationLocked(entry)
}

// passingFailure reports whether the same attempt can succeed later. Only an answer about the page, the result or the
// person is final: an error that nobody knows keeps the agent's work.
func passingFailure(err error) bool {
	if errors.Is(err, errLocationUnknown) {
		return true
	}
	var refusal *notebookCallError
	if errors.As(err, &refusal) {
		return slices.Contains([]string{"", "timeout", "failed", "page_changed", "notebook_busy"}, refusal.code)
	}
	if code := livepage.ErrorCode(err); code != "" {
		return code == livepage.CodeNotebookUnavailable
	}
	for _, final := range []error{projectsfolder.ErrResultMissing, projectsfolder.ErrPageNotFound, projectsfolder.ErrPageTooLarge, livepage.ErrTooManySuggestions} {
		if errors.Is(err, final) {
			return false
		}
	}
	return true
}

// applyDelegation turns the agent's change to the page into suggestions. The page is saved first.
// The change is diffed from the text the agent started with, and mapped over every step taken since
// when that text is a revision the session still has; otherwise over the change from that text to the
// page now. The text of the page is never changed here.
// It returns false after a passing failure, so the watcher keeps the result and tries again.
func (h *Handler) applyDelegation(ctx context.Context, entry *delegationEntry, job restjobs.Snapshot) bool {
	ctx, cancel := context.WithTimeout(ctx, delegationApplyTimeout)
	defer cancel()
	delegations := h.live.delegations
	delegations.mu.Lock()
	notebook, pagePath, id, agent := entry.delegation.Notebook, entry.pagePath, entry.delegation.ID, entry.delegation.Agent
	delegations.mu.Unlock()
	failLocked := func(err error, activity string) bool {
		if passingFailure(err) {
			h.waitDelegationLocked(entry, err)
			return false
		}
		h.finishDelegationLocked(entry, livepage.DelegationFailed, activity, nil)
		return true
	}
	fail := func(err error, activity string) bool {
		delegations.mu.Lock()
		defer delegations.mu.Unlock()
		return failLocked(err, activity)
	}
	done := func(added []livepage.Suggestion, otherPages bool) {
		outcome := &livepage.Outcome{Message: delegationMessage(len(added), otherPages)}
		for _, suggestion := range added {
			outcome.SuggestionIDs = append(outcome.SuggestionIDs, suggestion.ID)
		}
		h.finishDelegationLocked(entry, livepage.DelegationDone, "", outcome)
	}
	if err := h.refuseInDatabase(ctx, notebook); errors.Is(err, errLocationUnknown) {
		return fail(err, activityUnread)
	}
	page, resultErr := h.delegationResults(entry).ResultPage(ctx, notebook, job.ID, pagePath)
	if resultErr != nil && passingFailure(resultErr) {
		return fail(resultErr, activityUnread)
	}
	live, err := h.live.ensure(ctx, h.pages, notebook, pagePath)
	if err != nil {
		return fail(err, activityUnread)
	}
	h.live.clock.AfterFunc(liveDropAfter, func() { h.dropLiveIfIdle(live) })
	// The server can have stopped after it saved the suggestions and before it saved that the work is done.
	if added := live.session.SuggestionsOf(id); len(added) > 0 {
		delegations.mu.Lock()
		done(added, page.OtherPages)
		delegations.mu.Unlock()
		return true
	}
	if resultErr != nil {
		return fail(resultErr, activityUnread)
	}
	if _, err := h.checkpointLive(ctx, live, false); err != nil {
		return fail(err, activityUnsaved)
	}
	inputs := livepage.LineSuggestions(page.Base, page.After)
	delegations.mu.Lock()
	defer delegations.mu.Unlock()
	if livepage.DelegationFinished(entry.delegation.Status) {
		return true
	}
	var added []livepage.Suggestion
	rev, found := live.session.SavedRev(textHash(page.Base))
	if found {
		added, err = live.session.AddSuggestions(agent, id, rev, inputs)
	}
	if !found || err != nil && !errors.Is(err, livepage.ErrTooManySuggestions) && !passingFailure(err) {
		added, err = live.session.AddSuggestionsOnText(agent, id, page.Base, inputs)
	}
	switch {
	case errors.Is(err, livepage.ErrTooManySuggestions):
		h.finishDelegationLocked(entry, livepage.DelegationFailed, livepage.TooManySuggestionsActivity, nil)
		return true
	case err != nil:
		return failLocked(err, activityRefused)
	}
	done(added, page.OtherPages)
	return true
}

func delegationMessage(changes int, otherPages bool) string {
	var message string
	switch changes {
	case 0:
		message = "No changes: the agent left the page as it was."
	case 1:
		message = "One change to review."
	default:
		message = fmt.Sprintf("%d changes to review.", changes)
	}
	if otherPages {
		message += " Changes to other pages were left out."
	}
	return message
}

// discardResult drops the agent's saved result once its changes are suggestions or unwanted, so it
// does not wait for a review nobody will make. It is best effort.
func (h *Handler) discardResult(ctx context.Context, entry *delegationEntry) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), notebookWaitTimeout)
	defer cancel()
	_ = h.delegationResults(entry).Discard(ctx, entry.delegation.Notebook, entry.job)
}

// dropUnfinishedNotes removes the copy of notes in the database that a stopped agent worked on. Nobody can review it.
func (h *Handler) dropUnfinishedNotes(entry *delegationEntry) {
	if strings.HasPrefix(entry.pagePath, liveNotePrefix) {
		h.discardResult(context.Background(), entry)
	}
}

// seedDelegations gives a new page session the page's active delegations.
func (l *livePages) seedDelegations(live *liveSession) {
	l.delegations.mu.Lock()
	defer l.delegations.mu.Unlock()
	var active []livepage.Delegation
	for _, entry := range l.delegations.byID {
		if entry.delegation.Notebook == live.notebook && entry.pagePath == live.page && !livepage.DelegationFinished(entry.delegation.Status) {
			active = append(active, entry.delegation)
		}
	}
	slices.SortFunc(active, func(a, b livepage.Delegation) int {
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
	})
	live.session.SeedDelegations(active)
}
