package restjobs

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrGoalForbidden       = errors.New("goal change is not allowed")
	ErrGoalLimit           = errors.New("goal limit reached")
	ErrGoalClosed          = errors.New("goal is closed")
	ErrGoalProjectMismatch = errors.New("request and goal belong to different projects")
)

// MaxGoalNameRunes bounds a Goal name in characters.
const MaxGoalNameRunes = 80

// MaxGoalDescriptionRunes bounds what done looks like for a Goal.
const MaxGoalDescriptionRunes = 1000

// MaxGoals bounds how many Goals one server keeps.
const MaxGoals = 500

// MaxGoalRequests bounds how many requests one Goal holds.
const MaxGoalRequests = 200

// Goal is a named outcome that groups requests in one project. A Goal is open
// until ClosedAt is set; reopening clears it.
type Goal struct {
	ID          string     `json:"id"`
	Repository  string     `json:"project"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Owner       string     `json:"owner"`
	DueDate     string     `json:"due_date"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ClosedAt    *time.Time `json:"closed_at,omitempty"`
}

// GoalInput holds the fields chosen when a Goal is created. The project is fixed.
type GoalInput struct {
	Repository  string
	Name        string
	Description string
	Owner       string
	DueDate     string
}

// GoalUpdate holds the editable fields of a Goal. The project is fixed.
type GoalUpdate struct {
	// Nil keeps the stored value, so two people changing different fields do not undo each other.
	Name        *string
	Description *string
	Closed      *bool
	// An empty string clears the owner or due date.
	Owner   *string
	DueDate *string
}

// GoalStore persists Goals and the requests attached to them. Each request
// belongs to at most one Goal. Permission checks take the acting principal and
// whether it is an operator, so they are atomic with the write.
type GoalStore interface {
	CreateGoal(actor string, input GoalInput) (Goal, error)
	GetGoal(id string) (Goal, error)
	ListGoals(repository string) ([]Goal, error)
	UpdateGoal(id, actor string, operator bool, update GoalUpdate) (Goal, error)
	DeleteGoal(id, actor string, operator bool) error
	ListGoalThreadIDs(goalID string) ([]string, error)
	OpenPlan(goalID string) (string, error)
	PlanningGoal(thread string) (string, error)
	ThreadGoalID(threadID string) (string, error)
	// SetThreadGoal attaches a Thread to a Goal, or detaches it when goalID is
	// empty. repository is the Thread's project; an attached Goal must be open
	// and in that project.
	SetThreadGoal(actor, threadID, goalID, repository string, operator bool) error
}

var _ GoalStore = (*LocalManager)(nil)

func normalizeGoalInput(input GoalInput) (GoalInput, error) {
	input.Repository = strings.TrimSpace(input.Repository)
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	if !validText(input.Repository, 1, maxAliasBytes, false) ||
		input.Name == "" || utf8.RuneCountInString(input.Name) > MaxGoalNameRunes || !validText(input.Name, 1, 4*MaxGoalNameRunes, false) ||
		utf8.RuneCountInString(input.Description) > MaxGoalDescriptionRunes || !validText(input.Description, 0, 4*MaxGoalDescriptionRunes, true) {
		return GoalInput{}, ErrInvalidInput
	}
	if input.Owner != "" {
		owner, err := normalizePrincipalID(input.Owner)
		if err != nil {
			return GoalInput{}, err
		}
		input.Owner = owner
	}
	if _, err := normalizeThreadDueDate(input.DueDate); err != nil {
		return GoalInput{}, err
	}
	return input, nil
}

func (g Goal) CanDelete(actor string, operator bool) bool {
	return operator || g.CreatedBy == actor
}

func (g Goal) CanEdit(actor string, operator bool) bool {
	return g.CanDelete(actor, operator) || g.Owner != "" && g.Owner == actor
}

// applyUpdate checks the current owner while the store holds the write lock.
func (g Goal) applyUpdate(actor string, operator bool, update GoalUpdate) (GoalInput, error) {
	if !g.CanEdit(actor, operator) {
		return GoalInput{}, ErrGoalForbidden
	}
	input := GoalInput{Repository: g.Repository, Name: g.Name, Description: g.Description, Owner: g.Owner, DueDate: g.DueDate}
	if update.Name != nil {
		input.Name = *update.Name
	}
	if update.Description != nil {
		input.Description = *update.Description
	}
	if update.Owner != nil {
		input.Owner = *update.Owner
	}
	if update.DueDate != nil {
		input.DueDate = *update.DueDate
	}
	return normalizeGoalInput(input)
}

// closedAfter is when the Goal counts as closed once update is applied; nil means open. Closing again keeps the first time.
func (g Goal) closedAfter(update GoalUpdate, now time.Time) *time.Time {
	switch {
	case update.Closed == nil || *update.Closed && g.ClosedAt != nil:
		return g.ClosedAt
	case *update.Closed:
		return &now
	}
	return nil
}

func newGoalID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("create goal identity: %w", err)
	}
	return "goal_" + hex.EncodeToString(value[:]), nil
}

func sortGoals(goals []Goal) {
	sort.SliceStable(goals, func(i, j int) bool {
		if !goals[i].CreatedAt.Equal(goals[j].CreatedAt) {
			return goals[i].CreatedAt.Before(goals[j].CreatedAt)
		}
		return goals[i].ID < goals[j].ID
	})
}

// CreateGoal saves an open Goal for the actor. The legacy shared token has no
// identity of its own, so it may not create Goals.
func (m *LocalManager) CreateGoal(actor string, input GoalInput) (Goal, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil || actor == legacySharedPrincipalID {
		return Goal{}, ErrInvalidInput
	}
	input, err = normalizeGoalInput(input)
	if err != nil {
		return Goal{}, err
	}
	id, err := newGoalID()
	if err != nil {
		return Goal{}, err
	}
	now := time.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Goal{}, ErrManagerClosed
	}
	if len(m.goals) >= MaxGoals {
		return Goal{}, ErrGoalLimit
	}
	goal := Goal{ID: id, Repository: input.Repository, Name: input.Name, Description: input.Description, Owner: input.Owner, DueDate: input.DueDate, CreatedBy: actor, CreatedAt: now, UpdatedAt: now}
	m.goals[id] = goal
	return goal, nil
}

// GetGoal returns one Goal, or ErrNotFound.
func (m *LocalManager) GetGoal(id string) (Goal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	goal, ok := m.goals[id]
	if !ok {
		return Goal{}, ErrNotFound
	}
	return goal, nil
}

// ListGoals returns Goals for one project, or all of them when repository is empty.
func (m *LocalManager) ListGoals(repository string) ([]Goal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	goals := []Goal{}
	for _, goal := range m.goals {
		if repository == "" || goal.Repository == repository {
			goals = append(goals, goal)
		}
	}
	sortGoals(goals)
	return goals, nil
}

// UpdateGoal changes the editable fields of a Goal. The project cannot change.
func (m *LocalManager) UpdateGoal(id, actor string, operator bool, update GoalUpdate) (Goal, error) {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return Goal{}, ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return Goal{}, ErrManagerClosed
	}
	goal, ok := m.goals[id]
	if !ok {
		return Goal{}, ErrNotFound
	}
	input, err := goal.applyUpdate(actor, operator, update)
	if err != nil {
		return Goal{}, err
	}
	now := time.Now().UTC()
	goal.Owner, goal.DueDate = input.Owner, input.DueDate
	goal.Name, goal.Description, goal.UpdatedAt = input.Name, input.Description, now
	goal.ClosedAt = goal.closedAfter(update, now)
	m.goals[id] = goal
	return goal, nil
}

// DeleteGoal removes a Goal for its creator or an operator. Its requests are detached, not deleted.
func (m *LocalManager) DeleteGoal(id, actor string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil {
		return ErrNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	goal, ok := m.goals[id]
	if !ok {
		return ErrNotFound
	}
	if !goal.CanDelete(actor, operator) {
		return ErrGoalForbidden
	}
	for threadID, goalID := range m.goalThreads {
		if goalID == id {
			delete(m.goalThreads, threadID)
			m.touchThreadLocked(threadID)
		}
	}
	delete(m.goals, id)
	return nil
}

// ListGoalThreadIDs returns the requests attached to a Goal, sorted by request ID.
func (m *LocalManager) ListGoalThreadIDs(goalID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.goals[goalID]; !ok {
		return nil, ErrNotFound
	}
	ids := []string{}
	for threadID, id := range m.goalThreads {
		if id == goalID && !m.isPlanLocked(threadID) {
			ids = append(ids, threadID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// ThreadGoalID returns the Goal a request belongs to, or "" when it has none.
func (m *LocalManager) ThreadGoalID(threadID string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.goalThreads[threadID], nil
}

// SetThreadGoal attaches or detaches a request. Attaching checks, under the lock
// that guards the write, that the Goal is open, in the same project and not full.
func (m *LocalManager) SetThreadGoal(actor, threadID, goalID, repository string, operator bool) error {
	actor, err := normalizePrincipalID(actor)
	if err != nil || actor == legacySharedPrincipalID {
		return ErrInvalidInput
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	if thread := m.threads[threadID]; thread == nil || !threadOwnerMayChange(actor, operator, thread.submitter, thread.owner) {
		return ErrNotFound
	}
	if m.isPlanLocked(threadID) && m.threads[threadID].ticket.PlanGoal != goalID {
		return ErrPlanGoal
	}
	if goalID == "" {
		if _, ok := m.goalThreads[threadID]; ok {
			m.threads[threadID].mark(Changer{ChangerPerson, actor})
			m.touchThreadLocked(threadID)
		}
		delete(m.goalThreads, threadID)
		return nil
	}
	goal, ok := m.goals[goalID]
	if !ok {
		return ErrNotFound
	}
	if goal.Repository != repository {
		return ErrGoalProjectMismatch
	}
	if goal.ClosedAt != nil {
		return ErrGoalClosed
	}
	members := 0
	for id, current := range m.goalThreads {
		if current == goalID && id != threadID && !m.isPlanLocked(id) {
			members++
		}
	}
	if members >= MaxGoalRequests {
		return ErrGoalLimit
	}
	if m.goalThreads[threadID] != goalID {
		m.threads[threadID].mark(Changer{ChangerPerson, actor})
	}
	m.goalThreads[threadID] = goalID
	m.touchThreadLocked(threadID)
	return nil
}
