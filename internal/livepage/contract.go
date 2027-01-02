// Package livepage holds the wire types of the live page editing and delegation contract in
// docs/reference/live-editing.md and docs/reference/live-editing-api.md, the ChangeSet operations, and the in-memory Session that
// applies the contract's server rules to one page. It is a target contract: no route serves these
// types yet.
package livepage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf16"
)

// User kinds.
const (
	KindPerson = "person"
	KindAgent  = "agent"
	KindDisk   = "disk"
)

// Suggestion statuses.
const (
	SuggestionOpen     = "open"
	SuggestionOutdated = "outdated"
	SuggestionKept     = "kept"
	SuggestionDropped  = "dropped"
)

// Delegation target kinds, results and statuses.
const (
	TargetSelection = "selection"
	TargetSection   = "section"
	TargetCard      = "card"

	ResultSuggestions = "suggestions"
	ResultPR          = "pr"

	DelegationQueued    = "queued"
	DelegationWorking   = "working"
	DelegationDone      = "done"
	DelegationFailed    = "failed"
	DelegationCancelled = "cancelled"
)

// Stream event types.
const (
	EventSteps             = "steps"
	EventPresence          = "presence"
	EventParticipantJoin   = "participant.join"
	EventParticipantLeave  = "participant.leave"
	EventSuggestionCreate  = "suggestion.create"
	EventSuggestionUpdate  = "suggestion.update"
	EventSuggestionResolve = "suggestion.resolve"
	EventComment           = "comment"
	EventCommentRemoved    = "comment_removed"
	EventSaved             = "saved"
	EventDelegationStatus  = "delegation.status"
	EventDelegationDone    = "delegation.done"
	EventResync            = "resync"
	EventError             = "error"
	EventPing              = "ping"
)

// User is a person, an agent, or the disk (for changes imported from the file).
type User struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// Cursor is a selection at a revision, in UTF-16 code units.
type Cursor struct {
	Anchor int `json:"anchor"`
	Head   int `json:"head"`
	Rev    int `json:"rev"`
}

// Participant is one client (one tab) on the page.
type Participant struct {
	ClientID string  `json:"client_id"`
	User     User    `json:"user"`
	Color    string  `json:"color"`
	CanEdit  bool    `json:"can_edit"`
	Cursor   *Cursor `json:"cursor"`
}

// You names the caller's own client in a snapshot.
type You struct {
	ClientID string `json:"client_id"`
	User     User   `json:"user"`
	CanEdit  bool   `json:"can_edit"`
}

// Limits repeats the limits a client needs.
type Limits struct {
	MaxStepBytes          int `json:"max_step_bytes"`
	MaxPageBytes          int `json:"max_page_bytes"`
	StepsPerSecond        int `json:"steps_per_second"`
	PresenceIntervalMS    int `json:"presence_interval_ms"`
	StreamLifetimeSeconds int `json:"stream_lifetime_seconds"`
}

// Snapshot answers GET P.
type Snapshot struct {
	// AssetID is the lasting ID of the page, such as A-142. The server adds it; a session does not know it.
	AssetID string `json:"asset_id,omitempty"`
	// Identity says which page this is: the same page has the same one under every name, and no other page ever has it.
	// It is opaque, and the server adds it too.
	Identity     string        `json:"identity,omitempty"`
	Epoch        string        `json:"epoch"`
	Rev          int           `json:"rev"`
	Seq          int           `json:"seq"`
	Text         string        `json:"text"`
	Hash         string        `json:"hash"`
	SavedRev     int           `json:"saved_rev"`
	Participants []Participant `json:"participants"`
	Suggestions  []Suggestion  `json:"suggestions"`
	Delegations  []Delegation  `json:"delegations"`
	Comments     []PageComment `json:"comments"`
	You          You           `json:"you"`
	Limits       Limits        `json:"limits"`
}

// Step is one accepted change. Rev is the revision after it.
type Step struct {
	Rev          int       `json:"rev"`
	ClientID     string    `json:"client_id"`
	StepID       string    `json:"step_id"`
	Author       User      `json:"author"`
	Changes      ChangeSet `json:"changes"`
	SuggestionID string    `json:"suggestion_id,omitempty"`
	At           string    `json:"at"`
}

// StepsRequest is the body of POST P/steps.
type StepsRequest struct {
	Epoch    string    `json:"epoch"`
	BaseRev  int       `json:"base_rev"`
	ClientID string    `json:"client_id"`
	StepID   string    `json:"step_id"`
	Changes  ChangeSet `json:"changes"`
}

// StepsResponse answers an accepted step.
type StepsResponse struct {
	Rev int `json:"rev"`
	Seq int `json:"seq"`
}

// PresenceRequest is the body of POST P/presence. Cursor is null when the page has no focus.
type PresenceRequest struct {
	Epoch    string  `json:"epoch"`
	ClientID string  `json:"client_id"`
	Cursor   *Cursor `json:"cursor"`
}

// Suggestion is an agent's tracked change: replace From..To with Insert.
type Suggestion struct {
	ID           string `json:"id"`
	Author       User   `json:"author"`
	DelegationID string `json:"delegation_id,omitempty"`
	From         int    `json:"from"`
	To           int    `json:"to"`
	Insert       string `json:"insert"`
	Deleted      string `json:"deleted"`
	Status       string `json:"status"`
	CreatedRev   int    `json:"created_rev"`
	CreatedAt    string `json:"created_at"`
	DecidedBy    *User  `json:"decided_by,omitempty"`
	DecidedAt    string `json:"decided_at,omitempty"`
}

// SuggestionDecisionRequest is the body of a single keep or drop.
type SuggestionDecisionRequest struct {
	Epoch string `json:"epoch"`
}

// SuggestionBatchRequest is the body of keep-all or drop-all.
type SuggestionBatchRequest struct {
	Epoch string   `json:"epoch"`
	IDs   []string `json:"ids"`
}

// SuggestionDecisionResponse answers every keep or drop.
type SuggestionDecisionResponse struct {
	Rev         int          `json:"rev"`
	Seq         int          `json:"seq"`
	Suggestions []Suggestion `json:"suggestions"`
}

// PageComment is a comment thread on a passage of the page. From and To are positions at the rev of the
// snapshot or event that carries them; a detached comment has none.
type PageComment struct {
	ID             string           `json:"id"`
	From           *int             `json:"from,omitempty"`
	To             *int             `json:"to,omitempty"`
	Quote          string           `json:"quote"`
	Detached       bool             `json:"detached"`
	Resolved       bool             `json:"resolved"`
	ResolvedByName string           `json:"resolved_by_name,omitempty"`
	CreatedAt      string           `json:"created_at"`
	Messages       []CommentMessage `json:"messages"`
}

// CommentMessage is one message of a comment thread. Mine is true for the person who receives it when
// they wrote it.
type CommentMessage struct {
	ID         string `json:"id"`
	Author     string `json:"author"`
	AuthorName string `json:"author_name"`
	Body       string `json:"body"`
	CreatedAt  string `json:"created_at"`
	EditedAt   string `json:"edited_at,omitempty"`
	Mine       bool   `json:"mine"`
}

// CommentRequest is the body of POST P/comments.
type CommentRequest struct {
	Epoch string `json:"epoch"`
	Rev   int    `json:"rev"`
	From  int    `json:"from"`
	To    int    `json:"to"`
	Body  string `json:"body"`
}

// CommentReplyRequest is the body of POST P/comments/{id}/replies.
type CommentReplyRequest struct {
	Body string `json:"body"`
}

// SaveRequest is the body of POST P/save.
type SaveRequest struct {
	Epoch string `json:"epoch"`
}

// SaveResponse answers a save checkpoint.
type SaveResponse struct {
	Rev       int    `json:"rev"`
	Hash      string `json:"hash"`
	Committed bool   `json:"committed"`
	Commit    string `json:"commit,omitempty"`
}

// Target is what a delegation works on. Kind selects which other fields apply:
// selection uses From, To, Rev and Quote; section uses HeadingPath; card uses CardID.
type Target struct {
	Kind        string   `json:"kind"`
	From        *int     `json:"from,omitempty"`
	To          *int     `json:"to,omitempty"`
	Rev         *int     `json:"rev,omitempty"`
	Quote       string   `json:"quote,omitempty"`
	HeadingPath []string `json:"heading_path,omitempty"`
	CardID      string   `json:"card_id,omitempty"`
}

// DelegationRequest is the body of POST /v1/folder/notebooks/{nb}/delegations.
type DelegationRequest struct {
	Page        string `json:"page,omitempty"`
	Target      Target `json:"target"`
	Agent       string `json:"agent"`
	Instruction string `json:"instruction"`
	Result      string `json:"result"`
	ParentID    string `json:"parent_id,omitempty"`
}

// Outcome is what a finished delegation produced.
type Outcome struct {
	SuggestionIDs  []string `json:"suggestion_ids,omitempty"`
	PullRequestURL string   `json:"pull_request_url,omitempty"`
	Message        string   `json:"message,omitempty"`
}

// Delegation is one piece of work handed to an agent.
type Delegation struct {
	ID          string   `json:"id"`
	Notebook    string   `json:"notebook"`
	Page        string   `json:"page,omitempty"`
	Target      Target   `json:"target"`
	Agent       User     `json:"agent"`
	Instruction string   `json:"instruction"`
	Result      string   `json:"result"`
	Status      string   `json:"status"`
	Activity    string   `json:"activity,omitempty"`
	ParentID    string   `json:"parent_id,omitempty"`
	RequestedBy User     `json:"requested_by"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
	Outcome     *Outcome `json:"outcome,omitempty"`
}

// ErrorBody is the API's usual error object.
type ErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ErrorResponse is every error answer. stale_rev adds Epoch, Rev and Steps; epoch_changed and
// resync_required add Epoch and Rev.
type ErrorResponse struct {
	Error ErrorBody `json:"error"`
	Epoch string    `json:"epoch,omitempty"`
	Rev   *int      `json:"rev,omitempty"`
	Steps []Step    `json:"steps,omitempty"`
}

// StepsEvent is the data of a steps event.
type StepsEvent struct {
	Epoch string `json:"epoch"`
	Seq   int    `json:"seq"`
	Steps []Step `json:"steps"`
}

// PresenceEvent is the data of a presence event.
type PresenceEvent struct {
	ClientID string  `json:"client_id"`
	Cursor   *Cursor `json:"cursor"`
}

// ParticipantJoinEvent is the data of a participant.join event.
type ParticipantJoinEvent struct {
	Participant Participant `json:"participant"`
}

// ParticipantLeaveEvent is the data of a participant.leave event.
type ParticipantLeaveEvent struct {
	ClientID string `json:"client_id"`
}

// SuggestionEvent is the data of suggestion.create, suggestion.update and suggestion.resolve.
type SuggestionEvent struct {
	Seq        int        `json:"seq"`
	Rev        int        `json:"rev"`
	Suggestion Suggestion `json:"suggestion"`
}

// SavedEvent is the data of a saved event.
type SavedEvent struct {
	Seq       int    `json:"seq"`
	Rev       int    `json:"rev"`
	Hash      string `json:"hash"`
	Committed bool   `json:"committed"`
	Commit    string `json:"commit,omitempty"`
	At        string `json:"at"`
}

// DelegationEvent is the data of delegation.status and delegation.done.
type DelegationEvent struct {
	Seq        int        `json:"seq"`
	Delegation Delegation `json:"delegation"`
}

// CommentEvent is the data of a comment event, sent when a comment is written, resolved or reopened,
// when it detaches, and when a step moves it somewhere the step's changes alone do not say.
type CommentEvent struct {
	Rev     int         `json:"rev"`
	Comment PageComment `json:"comment"`
}

// CommentRemovedEvent is the data of a comment_removed event.
type CommentRemovedEvent struct {
	ID string `json:"id"`
}

// ResyncEvent is the data of a resync event; the server closes the stream after it.
type ResyncEvent struct {
	Reason string `json:"reason"`
	Epoch  string `json:"epoch"`
}

// ErrorEvent is the data of an error event; the server closes the stream after it.
type ErrorEvent struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// PingEvent is the data of a ping event.
type PingEvent struct {
	At string `json:"at"`
}

// ChangeSection is one section of a ChangeSet: Keep units unchanged, or delete Delete units
// and insert Insert joined with "\n". Exactly one of the two forms is set.
type ChangeSection struct {
	Keep   int
	Delete int
	Insert []string
	// Replace marks the [delete, ...lines] form, which may delete and insert nothing at all.
	Replace bool
}

// ChangeSet is the JSON of @codemirror/state ChangeSet.toJSON(): sections covering the whole
// document, each a number (keep) or an array [delete, ...inserted lines]. Lengths are UTF-16
// code units.
type ChangeSet []ChangeSection

// ErrInvalidChanges reports a ChangeSet that does not fit the text it is applied to.
var ErrInvalidChanges = errors.New("invalid changes")

// MarshalJSON writes the CodeMirror form.
func (c ChangeSet) MarshalJSON() ([]byte, error) {
	parts := make([]any, 0, len(c))
	for _, section := range c {
		if !section.Replace {
			parts = append(parts, section.Keep)
			continue
		}
		part := []any{section.Delete}
		for _, line := range section.Insert {
			part = append(part, line)
		}
		parts = append(parts, part)
	}
	return json.Marshal(parts)
}

// UnmarshalJSON reads the CodeMirror form and refuses anything else.
func (c *ChangeSet) UnmarshalJSON(data []byte) error {
	var parts []json.RawMessage
	if err := json.Unmarshal(data, &parts); err != nil || parts == nil {
		return fmt.Errorf("%w: not an array", ErrInvalidChanges)
	}
	out := make(ChangeSet, 0, len(parts))
	for _, part := range parts {
		part = bytes.TrimSpace(part)
		if len(part) > 0 && part[0] == '[' {
			var items []json.RawMessage
			if err := json.Unmarshal(part, &items); err != nil || len(items) == 0 {
				return fmt.Errorf("%w: bad section", ErrInvalidChanges)
			}
			length, err := decodeLength(items[0])
			if err != nil {
				return err
			}
			section := ChangeSection{Delete: length, Replace: true}
			for _, item := range items[1:] {
				var line string
				if err := json.Unmarshal(item, &line); err != nil {
					return fmt.Errorf("%w: inserted line is not a string", ErrInvalidChanges)
				}
				section.Insert = append(section.Insert, line)
			}
			out = append(out, section)
			continue
		}
		length, err := decodeLength(part)
		if err != nil {
			return err
		}
		out = append(out, ChangeSection{Keep: length})
	}
	*c = out
	return nil
}

func decodeLength(raw json.RawMessage) (int, error) {
	var length int
	if err := json.Unmarshal(raw, &length); err != nil || length < 0 {
		return 0, fmt.Errorf("%w: bad length", ErrInvalidChanges)
	}
	return length, nil
}

// Apply returns text with changes applied, counting in UTF-16 code units as CodeMirror does.
// The kept and deleted lengths must add up to the text's length, and no boundary may split a
// surrogate pair.
func (c ChangeSet) Apply(text string) (string, error) {
	doc := utf16.Encode([]rune(text))
	out := make([]uint16, 0, len(doc))
	pos := 0
	for _, section := range c {
		length := section.Keep
		if section.Replace {
			length = section.Delete
		}
		if length > len(doc)-pos {
			return "", fmt.Errorf("%w: changes are longer than the text", ErrInvalidChanges)
		}
		if section.Keep > 0 {
			out = append(out, doc[pos:pos+length]...)
		}
		pos += length
		if splitsPair(doc, pos) {
			return "", fmt.Errorf("%w: boundary splits a surrogate pair", ErrInvalidChanges)
		}
		for i, line := range section.Insert {
			if i > 0 {
				out = append(out, '\n')
			}
			out = append(out, utf16.Encode([]rune(line))...)
		}
	}
	if pos != len(doc) {
		return "", fmt.Errorf("%w: changes are shorter than the text", ErrInvalidChanges)
	}
	return string(utf16.Decode(out)), nil
}

func splitsPair(doc []uint16, pos int) bool {
	if pos == 0 || pos >= len(doc) {
		return false
	}
	high, low := doc[pos-1], doc[pos]
	return high >= 0xD800 && high < 0xDC00 && low >= 0xDC00 && low < 0xE000
}
