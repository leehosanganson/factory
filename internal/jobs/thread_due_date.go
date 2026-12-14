package restjobs

import (
	"fmt"
	"time"
)

// dueDateLayout is the only accepted due date form: a calendar day with no time or time zone.
const dueDateLayout = "2006-01-02"

// ParseThreadDueDate checks that value is a real calendar date written as YYYY-MM-DD.
// It returns the same text on success; the empty string is not a date and is refused here.
func ParseThreadDueDate(value string) (string, error) {
	parsed, err := time.Parse(dueDateLayout, value)
	if err != nil || parsed.Format(dueDateLayout) != value {
		return "", fmt.Errorf("%w: due date must be a real calendar date in YYYY-MM-DD form", ErrInvalidInput)
	}
	return value, nil
}

// normalizeThreadDueDate accepts an empty value, which clears the due date, or a valid YYYY-MM-DD day.
func normalizeThreadDueDate(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	return ParseThreadDueDate(value)
}
