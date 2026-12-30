package restjobs

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Thread priorities, most pressing first. A Thread with no priority has an empty one.
const (
	ThreadPriorityUrgent = "urgent"
	ThreadPriorityHigh   = "high"
	ThreadPriorityMedium = "medium"
	ThreadPriorityLow    = "low"
)

const (
	MaxThreadLabels     = 5
	MaxThreadLabelRunes = 24
)

// threadPositionStep is the room, in positions, left beside a Thread placed at an end of the board and
// the room made when two neighbours have none left. Positions are microseconds, so it is one second.
const threadPositionStep = int64(time.Second / time.Microsecond)

// ParseThreadPriority accepts one of the four priorities. The empty string is not a priority and is refused here.
func ParseThreadPriority(value string) (string, error) {
	switch value {
	case ThreadPriorityUrgent, ThreadPriorityHigh, ThreadPriorityMedium, ThreadPriorityLow:
		return value, nil
	}
	return "", fmt.Errorf("%w: priority must be urgent, high, medium or low", ErrInvalidInput)
}

func normalizeThreadPriority(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	return ParseThreadPriority(value)
}

// ParseThreadLabels trims labels and checks them: at most MaxThreadLabels, each 1 to MaxThreadLabelRunes
// characters with no control characters, and no two the same without regard to case. The order is kept.
func ParseThreadLabels(labels []string) ([]string, error) {
	if len(labels) > MaxThreadLabels {
		return nil, fmt.Errorf("%w: a request takes at most %d labels", ErrInvalidInput, MaxThreadLabels)
	}
	result := make([]string, 0, len(labels))
	for _, label := range labels {
		if !utf8.ValidString(label) || strings.ContainsFunc(label, unicode.IsControl) {
			return nil, fmt.Errorf("%w: a label cannot hold control characters", ErrInvalidInput)
		}
		label = strings.TrimSpace(label)
		if length := utf8.RuneCountInString(label); length < 1 || length > MaxThreadLabelRunes {
			return nil, fmt.Errorf("%w: a label must be 1 to %d characters", ErrInvalidInput, MaxThreadLabelRunes)
		}
		if slices.ContainsFunc(result, func(other string) bool { return strings.EqualFold(other, label) }) {
			return nil, fmt.Errorf("%w: labels must be different", ErrInvalidInput)
		}
		result = append(result, label)
	}
	return result, nil
}

// threadLabelsColumn reads and writes labels as the JSON array both SQL stores keep.
type threadLabelsColumn []string

func (c *threadLabelsColumn) Scan(value any) error {
	var raw []byte
	switch value := value.(type) {
	case string:
		raw = []byte(value)
	case []byte:
		raw = value
	default:
		return errors.New("invalid persisted Thread labels")
	}
	*c = nil
	var labels []string
	if err := json.Unmarshal(raw, &labels); err != nil {
		return errors.New("invalid persisted Thread labels")
	}
	if len(labels) > 0 {
		*c = labels
	}
	return nil
}

func encodeThreadLabels(labels []string) (string, error) {
	encoded, err := json.Marshal(labels)
	if err != nil {
		return "", ErrInvalidInput
	}
	return string(encoded), nil
}

// validateThreadMove checks the shape of a move: only a lane change can omit both neighbours.
func validateThreadMove(id, above, below string, backlog *bool) error {
	if above == "" && below == "" && backlog != nil {
		return nil
	}
	if above == "" && below == "" || above == id || below == id || above == below {
		return ErrInvalidInput
	}
	return nil
}

// boardOrder is what placing a Thread needs from a store, inside one transaction. Every method leaves
// out the Thread being moved.
type boardOrder interface {
	// next returns the closest position above or below position, and false when there is none.
	next(position int64, above bool) (int64, bool, error)
	// packedEnd returns the lowest position reached from position by going down while the room between
	// neighbours is at most threadPositionStep.
	packedEnd(position int64) (int64, error)
	// lower moves every Thread from position low to position high down by threadPositionStep.
	lower(low, high int64) error
}

// placeOnBoard returns the position directly under above, or directly over below when above is nil.
// When both are given and are no longer beside each other, above decides, because the board changed
// since the person saw it. A Thread already in place keeps its position. When no whole number is left
// between the neighbours, the packed Threads underneath move down to make room; their order never changes.
func placeOnBoard(order boardOrder, current int64, above, below *int64) (int64, error) {
	if above == nil && below == nil {
		return current, nil
	}
	var high, low int64
	var found bool
	var err error
	if above != nil {
		high = *above
		if low, found, err = order.next(high, false); err != nil {
			return 0, err
		} else if !found {
			if current < high {
				return current, nil
			}
			return high - threadPositionStep, nil
		}
	} else {
		low = *below
		if high, found, err = order.next(low, true); err != nil {
			return 0, err
		} else if !found {
			if current > low {
				return current, nil
			}
			return low + threadPositionStep, nil
		}
	}
	if low < current && current < high {
		return current, nil
	}
	if high-low < 2 {
		end, err := order.packedEnd(low)
		if err != nil {
			return 0, err
		}
		if err := order.lower(end, low); err != nil {
			return 0, err
		}
		low -= threadPositionStep
	}
	return low + (high-low)/2, nil
}

// memoryBoard is boardOrder over the memory store's Threads.
type memoryBoard struct {
	threads map[string]*threadRecord
	moving  string
	// moved is called for each Thread lower moves.
	moved func(id string)
}

func (b memoryBoard) next(position int64, above bool) (int64, bool, error) {
	best, found := int64(0), false
	for id, thread := range b.threads {
		if id == b.moving || above && thread.position <= position || !above && thread.position >= position {
			continue
		}
		if !found || above && thread.position < best || !above && thread.position > best {
			best, found = thread.position, true
		}
	}
	return best, found, nil
}

func (b memoryBoard) packedEnd(position int64) (int64, error) {
	for {
		next, found, _ := b.next(position, false)
		if !found || position-next > threadPositionStep {
			return position, nil
		}
		position = next
	}
}

func (b memoryBoard) lower(low, high int64) error {
	for id, thread := range b.threads {
		if id != b.moving && thread.position >= low && thread.position <= high {
			thread.position -= threadPositionStep
			b.moved(id)
		}
	}
	return nil
}

// newThreadPositionLocked puts a new Thread at its creation time, and always over every other Thread.
func (m *LocalManager) newThreadPositionLocked(created time.Time) int64 {
	position := created.UnixMicro()
	for _, thread := range m.threads {
		position = max(position, thread.position+1)
	}
	return position
}

// changeThreadLocked finds a Thread the actor may change; see threadOwnerMayChange.
func (m *LocalManager) changeThreadLocked(id, actorID string, operator bool) (*threadRecord, error) {
	if m.closed {
		return nil, ErrManagerClosed
	}
	thread := m.threads[id]
	if thread == nil || !threadOwnerMayChange(actorID, operator, thread.submitter, thread.owner) {
		return nil, ErrNotFound
	}
	return thread, nil
}

// SetThreadPriorityAs sets a Thread's priority, or clears it when priority is empty. The actor rules are
// those of the owner label: the submitter, the current owner, or an operator; anyone else, or a missing
// Thread, gets ErrNotFound.
func (m *LocalManager) SetThreadPriorityAs(id, actorID string, operator bool, priority string) (ThreadSnapshot, error) {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if priority, err = normalizeThreadPriority(priority); err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	thread, err := m.changeThreadLocked(id, actorID, operator)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if thread.priority != priority {
		thread.priority = priority
		thread.mark(Changer{ChangerPerson, actorID})
		m.touchThreadLocked(id)
	}
	return m.threadSnapshotLocked(thread), nil
}

// SetThreadLabelsAs replaces a Thread's labels; an empty list clears them. The actor rules are those of
// SetThreadPriorityAs.
func (m *LocalManager) SetThreadLabelsAs(id, actorID string, operator bool, labels []string) (ThreadSnapshot, error) {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if labels, err = ParseThreadLabels(labels); err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	thread, err := m.changeThreadLocked(id, actorID, operator)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if !slices.Equal(thread.labels, labels) {
		thread.labels = labels
		thread.mark(Changer{ChangerPerson, actorID})
		m.touchThreadLocked(id)
	}
	return m.threadSnapshotLocked(thread), nil
}

// MoveThreadAs places a Thread directly under the Thread above, or directly over the Thread below when
// above is empty. The actor rules are those of SetThreadPriorityAs. A missing neighbour is ErrNotFound;
// the caller checks that the actor may see both neighbours. See placeOnBoard for the rest.
func (m *LocalManager) MoveThreadAs(id, actorID string, operator bool, above, below string, backlog *bool) (ThreadSnapshot, error) {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if err := validateThreadMove(id, above, below, backlog); err != nil {
		return ThreadSnapshot{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	thread, err := m.changeThreadLocked(id, actorID, operator)
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if backlog != nil {
		if err := checkWorking(thread.owner, actorID, thread.completedAt == nil && len(thread.jobIDs) == 0 && thread.startedAt == nil, true); err != nil {
			return ThreadSnapshot{}, err
		}
	}
	var neighbours [2]*int64
	for i, neighbour := range []string{above, below} {
		if neighbour == "" {
			continue
		}
		record := m.threads[neighbour]
		if record == nil {
			return ThreadSnapshot{}, ErrNotFound
		}
		position := record.position
		neighbours[i] = &position
	}
	position, err := placeOnBoard(memoryBoard{threads: m.threads, moving: id, moved: m.touchThreadLocked}, thread.position, neighbours[0], neighbours[1])
	if err != nil {
		return ThreadSnapshot{}, err
	}
	if thread.position != position || backlog != nil && thread.backlog != *backlog {
		if backlog != nil {
			thread.backlog = *backlog
		}
		thread.position = position
		m.touchThreadLocked(id)
	}
	return m.threadSnapshotLocked(thread), nil
}
