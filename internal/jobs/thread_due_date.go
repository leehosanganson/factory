package restjobs

import (
	"cmp"
	"fmt"
	"time"
)

// dueDateLayout is the only accepted due date form: a calendar day with no time or time zone.
const dueDateLayout = "2006-01-02"

// ErrStartAfterDue refuses a Thread whose start date is later than its due date.
var ErrStartAfterDue = fmt.Errorf("%w: the start date must not be after the due date", ErrInvalidInput)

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

// normalizeThreadDates checks the days of AssignThreadDatesAs before the Thread is read.
func normalizeThreadDates(dueDate string, startDate *string) error {
	_, dueErr := normalizeThreadDueDate(dueDate)
	if startDate == nil {
		return dueErr
	}
	_, startErr := normalizeThreadDueDate(*startDate)
	return cmp.Or(dueErr, startErr)
}

// newStartDate is the start date a Thread has once it is due on dueDate. The stored one stays while startDate is nil.
func newStartDate(dueDate string, startDate *string, stored string) (string, error) {
	start := stored
	if startDate != nil {
		start = *startDate
	}
	if dueDate != "" && start > dueDate {
		return "", ErrStartAfterDue
	}
	return start, nil
}
