package restjobs

import (
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
)

// LivePageKeptSteps is how many steps before a page's kept state are kept, so a client that sent a
// step against an older revision can still rebase after an API restart. It matches the live
// session's step log.
const LivePageKeptSteps = 1000

// LivePageStore keeps the live state of notebook pages beside the jobs, so an API restart resumes
// it: each page's last kept state, the steps accepted after it, and the delegations handed to agents.
// The live session owns the JSON; the store keys and bounds it.
type LivePageStore interface {
	// LoadLivePage returns a page's kept state and steps, or false when nothing is kept.
	LoadLivePage(notebook, page string) (LivePage, bool, error)
	// SaveLivePageState replaces a page's state, kept at rev. Steps after rev, and steps
	// LivePageKeptSteps or more before it, are deleted.
	SaveLivePageState(notebook, page string, rev int, state json.RawMessage) error
	// AppendLivePageStep keeps the step that made revision rev, replacing one kept at rev.
	AppendLivePageStep(notebook, page string, rev int, step json.RawMessage) error
	// DeleteLivePage forgets a page's state and steps.
	DeleteLivePage(notebook, page string) error
	// ListLivePageComments returns a page's comments, by id. They are kept apart from the page's
	// state: DeleteLivePage leaves them.
	ListLivePageComments(notebook, page string) ([]json.RawMessage, error)
	// SaveLivePageComment keeps a comment, replacing the page's comment with its id.
	SaveLivePageComment(notebook, page, id string, comment json.RawMessage) error
	DeleteLivePageComment(notebook, page, id string) error
	// SaveLiveDelegation keeps a delegation, replacing the one with its id.
	SaveLiveDelegation(delegation LiveDelegation) error
	DeleteLiveDelegation(id string) error
	// ListLiveDelegations returns every kept delegation, by id.
	ListLiveDelegations() ([]LiveDelegation, error)
}

// LivePage is a page's kept state at Rev and its kept steps in revision order.
type LivePage struct {
	Rev   int
	State json.RawMessage
	Steps []json.RawMessage
}

// LiveDelegation is a delegation as kept: the page path and job it belongs to, its status, and the
// delegation's own JSON.
type LiveDelegation struct {
	ID         string
	Notebook   string
	Page       string
	JobID      string
	Status     string
	Delegation json.RawMessage
}

var _ LivePageStore = (*LocalManager)(nil)

func validLivePageKey(notebook, page string) bool {
	return strings.TrimSpace(notebook) != "" && strings.TrimSpace(page) != ""
}

func validLivePageComment(notebook, page, id string, comment json.RawMessage) bool {
	return validLivePageKey(notebook, page) && id != "" && json.Valid(comment)
}

func validLiveDelegation(delegation LiveDelegation) bool {
	return delegation.ID != "" && validLivePageKey(delegation.Notebook, delegation.Page) && delegation.JobID != "" && delegation.Status != "" && json.Valid(delegation.Delegation)
}

// keepLivePageStep reports whether a step at stepRev stays beside a state kept at rev.
func keepLivePageStep(stepRev, rev int) bool {
	return stepRev <= rev && stepRev > rev-LivePageKeptSteps
}

type livePageKey struct{ notebook, page string }

type memoryLivePage struct {
	rev   int
	state json.RawMessage
	steps map[int]json.RawMessage
}

// LoadLivePage returns a page's kept state from memory.
func (m *LocalManager) LoadLivePage(notebook, page string) (LivePage, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.livePages[livePageKey{notebook, page}]
	if kept == nil {
		return LivePage{}, false, nil
	}
	out := LivePage{Rev: kept.rev, State: slices.Clone(kept.state)}
	revs := make([]int, 0, len(kept.steps))
	for rev := range kept.steps {
		revs = append(revs, rev)
	}
	sort.Ints(revs)
	for _, rev := range revs {
		out.Steps = append(out.Steps, slices.Clone(kept.steps[rev]))
	}
	return out, true, nil
}

func (m *LocalManager) SaveLivePageState(notebook, page string, rev int, state json.RawMessage) error {
	if !validLivePageKey(notebook, page) || rev < 0 || !json.Valid(state) {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := livePageKey{notebook, page}
	kept := m.livePages[key]
	if kept == nil {
		kept = &memoryLivePage{steps: map[int]json.RawMessage{}}
		m.livePages[key] = kept
	}
	kept.rev, kept.state = rev, slices.Clone(state)
	for stepRev := range kept.steps {
		if !keepLivePageStep(stepRev, rev) {
			delete(kept.steps, stepRev)
		}
	}
	return nil
}

func (m *LocalManager) AppendLivePageStep(notebook, page string, rev int, step json.RawMessage) error {
	if !validLivePageKey(notebook, page) || rev < 1 || !json.Valid(step) {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.livePages[livePageKey{notebook, page}]
	if kept == nil {
		return ErrNotFound
	}
	kept.steps[rev] = slices.Clone(step)
	return nil
}

func (m *LocalManager) DeleteLivePage(notebook, page string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.livePages, livePageKey{notebook, page})
	return nil
}

func (m *LocalManager) ListLivePageComments(notebook, page string) ([]json.RawMessage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.livePageComments[livePageKey{notebook, page}]
	out := make([]json.RawMessage, 0, len(kept))
	for _, id := range slices.Sorted(maps.Keys(kept)) {
		out = append(out, slices.Clone(kept[id]))
	}
	return out, nil
}

func (m *LocalManager) SaveLivePageComment(notebook, page, id string, comment json.RawMessage) error {
	if !validLivePageComment(notebook, page, id, comment) {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := livePageKey{notebook, page}
	if m.livePageComments[key] == nil {
		m.livePageComments[key] = map[string]json.RawMessage{}
	}
	m.livePageComments[key][id] = slices.Clone(comment)
	return nil
}

func (m *LocalManager) DeleteLivePageComment(notebook, page, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := livePageKey{notebook, page}
	delete(m.livePageComments[key], id)
	if len(m.livePageComments[key]) == 0 {
		delete(m.livePageComments, key)
	}
	return nil
}

func (m *LocalManager) SaveLiveDelegation(delegation LiveDelegation) error {
	if !validLiveDelegation(delegation) {
		return ErrInvalidInput
	}
	delegation.Delegation = slices.Clone(delegation.Delegation)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.liveDelegations[delegation.ID] = delegation
	return nil
}

func (m *LocalManager) DeleteLiveDelegation(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.liveDelegations, id)
	return nil
}

func (m *LocalManager) ListLiveDelegations() ([]LiveDelegation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]LiveDelegation, 0, len(m.liveDelegations))
	for _, delegation := range m.liveDelegations {
		delegation.Delegation = slices.Clone(delegation.Delegation)
		out = append(out, delegation)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
