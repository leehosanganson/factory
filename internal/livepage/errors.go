package livepage

import (
	"errors"
	"fmt"
	"time"
)

// Error codes from the contract's error table that the session returns.
const (
	CodeInvalidRequest      = "invalid_request"
	CodeInvalidChanges      = "invalid_changes"
	CodeReadOnly            = "read_only"
	CodeNotFound            = "not_found"
	CodeStaleRev            = "stale_rev"
	CodeEpochChanged        = "epoch_changed"
	CodeResyncRequired      = "resync_required"
	CodeIdempotencyConflict = "idempotency_conflict"
	CodeSuggestionOutdated  = "suggestion_outdated"
	CodeSuggestionResolved  = "suggestion_resolved"
	CodeStepTooLarge        = "step_too_large"
	CodePageTooLarge        = "page_too_large"
	CodeRateLimited         = "rate_limited"
	CodeStreamCapacity      = "stream_capacity"
	CodeTargetChanged       = "target_changed"
	CodeDelegationFinished  = "delegation_finished"
	CodeNotSupported        = "not_supported"
	// CodeForbidden refuses deleting another person's comment message.
	CodeForbidden = "forbidden"
	// CodeCommentLimit refuses a comment or reply past MaxOpenComments or MaxCommentMessages.
	CodeCommentLimit = "comment_limit"
	// CodeNotebookUnavailable also refuses a step the API store cannot keep.
	CodeNotebookUnavailable = "notebook_unavailable"
)

// Error is a refusal with one of the contract's error codes. StaleRev errors carry Epoch, Rev and
// the missed Steps; epoch_changed and resync_required carry Epoch and Rev; rate_limited carries
// RetryAfter.
type Error struct {
	Code       string
	Message    string
	Epoch      string
	Rev        *int
	Steps      []Step
	RetryAfter time.Duration
}

func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Response is the error's wire body.
func (e *Error) Response() ErrorResponse {
	return ErrorResponse{Error: ErrorBody{Code: e.Code, Message: e.Message}, Epoch: e.Epoch, Rev: e.Rev, Steps: e.Steps}
}

// ErrorCode returns the contract code of err, or "" when it is not a session Error.
func ErrorCode(err error) string {
	var sessionErr *Error
	if errors.As(err, &sessionErr) {
		return sessionErr.Code
	}
	return ""
}

// ErrTooManySuggestions refuses an agent result that would pass the open suggestion limit. It is
// not a wire error: the delegation fails with TooManySuggestionsActivity instead.
var ErrTooManySuggestions = errors.New("too many open suggestions")

// TooManySuggestionsActivity is the delegation activity text for ErrTooManySuggestions.
const TooManySuggestionsActivity = "Too many changes waiting — keep or drop some first"

func newError(code, message string) *Error { return &Error{Code: code, Message: message} }

func revError(code, message, epoch string, rev int) *Error {
	return &Error{Code: code, Message: message, Epoch: epoch, Rev: &rev}
}
