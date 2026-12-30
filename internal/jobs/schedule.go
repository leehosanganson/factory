package restjobs

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

var (
	ErrScheduleConflict    = errors.New("schedule revision conflict")
	ErrScheduleIDConflict  = errors.New("schedule idempotency conflict")
	ErrScheduleTransition  = errors.New("invalid schedule transition")
	ErrInvalidScheduleCron = errors.New("invalid five-field cron expression")
	ErrInvalidScheduleZone = errors.New("unknown schedule time zone")
)

type ScheduleStatus string

const (
	ScheduleActive  ScheduleStatus = "active"
	SchedulePaused  ScheduleStatus = "paused"
	ScheduleRemoved ScheduleStatus = "removed"
)

type ScheduleAssignee struct {
	Kind  string `json:"kind"`
	Agent string `json:"agent,omitempty"`
	Owner string `json:"owner,omitempty"`
}

func (a ScheduleAssignee) Valid() bool {
	switch a.Kind {
	case "automatic":
		return a.Agent == "" && a.Owner == ""
	case "agent":
		return a.Agent != "" && a.Agent != AgentAutomatic && ValidAgentName(a.Agent) && a.Owner == ""
	case "person":
		id, err := normalizePrincipalID(a.Owner)
		return err == nil && id == a.Owner && a.Agent == ""
	}
	return false
}

// ScheduleDirectory is what a store needs from the server to create the ticket of a run.
type ScheduleDirectory struct {
	// Assignable reports whether a person can still own a ticket.
	Assignable func(principalID string) bool
	// Sessions marks tickets for HTTP Workers, which never claim work from Threads without it.
	Sessions bool
}

type scheduleDirectory struct {
	directory atomic.Pointer[ScheduleDirectory]
}

func (d *scheduleDirectory) SetScheduleDirectory(directory ScheduleDirectory) {
	d.directory.Store(&directory)
}

// resolve checks the person when an occurrence is due, not only when the schedule was saved.
func (d *scheduleDirectory) resolve(schedule Schedule) Schedule {
	directory := d.directory.Load()
	schedule.ticketSessions = directory != nil && directory.Sessions
	if schedule.Assignee.Kind != "person" && directory != nil && directory.Assignable != nil && directory.Assignable(schedule.Owner) {
		schedule.ticketOwner = schedule.Owner
	}
	if schedule.Assignee.Kind == "person" && (directory == nil || !directory.Assignable(schedule.Assignee.Owner)) {
		schedule.Assignee.Owner = ""
	}
	return schedule
}

type Schedule struct {
	Assignee            ScheduleAssignee            `json:"assignee"`
	ID                  string                      `json:"id"`
	Owner               string                      `json:"owner"`
	Cron                string                      `json:"cron"`
	TimeZone            string                      `json:"time_zone"` // The cron is read on this clock. Every stored time is UTC.
	Repository          string                      `json:"repository"`
	Task                string                      `json:"task"`
	Status              ScheduleStatus              `json:"status"`
	Revision            int64                       `json:"revision"`
	CreatedAt           time.Time                   `json:"created_at"`
	UpdatedAt           time.Time                   `json:"updated_at"` // Only the settings and the status count, never a run.
	UpdatedBy           string                      `json:"-"`          // Who made this revision: a person, or Factory for its own pause.
	Skipped             *SkippedScheduleOccurrences `json:"skipped_occurrences,omitempty"`
	PauseReason         SchedulePauseReason         `json:"-"`
	ticketSessions      bool
	ticketOwner         string
	startedBy           string // The person who pressed Run now, or empty for a run that came due.
	nextOccurrenceAt    time.Time
	pendingOccurrenceAt *time.Time
	skippedRevision     int64
	skippedFirstAt      *time.Time
	skippedLastAt       *time.Time
	skippedCount        int64
}

const (
	DefaultScheduleHistoryLimit = 50
	MaxScheduleHistoryLimit     = 100
)

type ScheduleStore interface {
	CreateSchedule(owner, key string, input ScheduleInput) (Schedule, bool, error)
	GetSchedule(id string) (Schedule, error)
	ListSchedules(owner string) ([]Schedule, error)
	ListAllSchedules() ([]Schedule, error)
	ListRecentSchedules(limit int) ([]Schedule, error)
	ListScheduleHistory(id, actor string, operator bool, afterRevision int64, limit int) (ScheduleAuditPage, error)
	ListScheduleRuns(id, actor string, operator bool, open OpenProjects, beforeSequence uint64, limit int) (ScheduleRunPage, error)
	MutateSchedule(id, owner string, revision int64, mutation ScheduleMutation, input *ScheduleInput) (Schedule, error)
	MutateScheduleAs(id, actor string, operator bool, revision int64, mutation ScheduleMutation, input *ScheduleInput) (Schedule, error)
	RunScheduleNow(id, actor string, operator bool) (ScheduleRun, error)
	OpenScheduleTicket(ctx context.Context, schedule Schedule) (string, error)
}

type ScheduleAuditEvent struct {
	ScheduleID string         `json:"schedule_id"`
	Creator    string         `json:"creator"`
	Actor      string         `json:"actor"`
	Action     ScheduleAction `json:"action"`
	Revision   int64          `json:"revision"`
	At         time.Time      `json:"at"`
}

type ScheduleAuditPage struct {
	Events       []ScheduleAuditEvent
	HasMore      bool
	NextRevision int64
}

// ScheduleRun is one run of a schedule. ThreadID is its ticket; an agent's run from before runs had tickets has none.
// JobID is the first Job of an agent's run, and empty for a teammate's.
type ScheduleRun struct {
	ThreadID     string    `json:"thread_id,omitempty"`
	OccurrenceAt time.Time `json:"occurrence_at"`
	JobID        string    `json:"job_id,omitempty"`
	Status       Status    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	Sequence     uint64    `json:"-"`
}

type ScheduleRunPage struct {
	Runs       []ScheduleRun
	HasMore    bool
	NextBefore uint64
}

type ScheduleAction string

const (
	ScheduleCreated       ScheduleAction = "create"
	ScheduleUpdated       ScheduleAction = "update"
	SchedulePauseAction   ScheduleAction = "pause"
	ScheduleResumeAction  ScheduleAction = "resume"
	ScheduleRemovedAction ScheduleAction = "remove"
)

type ScheduleDispatcher interface {
	DispatchScheduleOccurrences(context.Context, time.Time, int) error
}

// ScheduleKindDispatcher dispatches only schedules with the given assignee kinds, so a teammate's
// ticket is created even while no agent can take work.
type ScheduleKindDispatcher interface {
	DispatchDueScheduleKinds(ctx context.Context, now time.Time, limit int, kinds []string) error
}

type ScheduleBatchDispatcher interface {
	DispatchDueScheduleOccurrences(context.Context, time.Time, int) error
}

type SkippedScheduleOccurrences struct {
	Revision int64     `json:"revision"`
	FirstAt  time.Time `json:"first_at"`
	LastAt   time.Time `json:"last_at"`
	Count    int64     `json:"count"`
}

func (s Schedule) NextOccurrence() time.Time { return s.nextOccurrenceAt }

// NextRunAt is when the schedule runs next, or nil when it is paused or removed. The stores keep a cursor for those
// too, but nothing runs from it.
func (s Schedule) NextRunAt() *time.Time {
	if s.Status != ScheduleActive || s.nextOccurrenceAt.IsZero() {
		return nil
	}
	value := s.nextOccurrenceAt
	return &value
}
func (s Schedule) PendingOccurrence() *time.Time {
	if s.pendingOccurrenceAt == nil {
		return nil
	}
	value := *s.pendingOccurrenceAt
	return &value
}
func (s Schedule) SkippedOccurrences() *SkippedScheduleOccurrences {
	if s.Skipped != nil {
		value := *s.Skipped
		return &value
	}
	if s.skippedCount == 0 || s.skippedFirstAt == nil || s.skippedLastAt == nil {
		return nil
	}
	return &SkippedScheduleOccurrences{Revision: s.skippedRevision, FirstAt: *s.skippedFirstAt, LastAt: *s.skippedLastAt, Count: s.skippedCount}
}

const (
	maxScheduleCronLength   = 128
	defaultScheduleTimeZone = "UTC"
)

type ScheduleInput struct {
	Cron, Repository, Task string
	Assignee               *ScheduleAssignee `json:",omitempty"`
	TimeZone               string            `json:",omitempty"` // Empty is UTC for a new schedule, and no change for an edit.
}

func (input ScheduleInput) initialTimeZone() string {
	return cmp.Or(input.TimeZone, defaultScheduleTimeZone)
}

func (input ScheduleInput) initialAssignee() ScheduleAssignee {
	if input.Assignee != nil {
		return *input.Assignee
	}
	return ScheduleAssignee{Kind: "automatic"}
}

type ScheduleMutation string

const (
	SchedulePause  ScheduleMutation = "pause"
	ScheduleResume ScheduleMutation = "resume"
	ScheduleEdit   ScheduleMutation = "edit"
	ScheduleRemove ScheduleMutation = "remove"
)

func scanScheduleRun(occurrence, id string, status Status, created, updated string, sequence uint64) (ScheduleRun, error) {
	occurrenceAt, err := time.Parse(time.RFC3339Nano, occurrence)
	if err != nil {
		return ScheduleRun{}, ErrInvalidInput
	}
	createdAt, err := time.Parse(time.RFC3339Nano, created)
	if err != nil {
		return ScheduleRun{}, ErrInvalidInput
	}
	updatedAt, err := time.Parse(time.RFC3339Nano, updated)
	if err != nil {
		return ScheduleRun{}, ErrInvalidInput
	}
	return ScheduleRun{OccurrenceAt: occurrenceAt.UTC(), JobID: id, Status: status, CreatedAt: createdAt.UTC(), UpdatedAt: updatedAt.UTC(), Sequence: sequence}, nil
}

func scheduleAuditAction(mutation ScheduleMutation) ScheduleAction {
	switch mutation {
	case SchedulePause:
		return SchedulePauseAction
	case ScheduleResume:
		return ScheduleResumeAction
	case ScheduleEdit:
		return ScheduleUpdated
	case ScheduleRemove:
		return ScheduleRemovedAction
	default:
		return ""
	}
}

// ValidateScheduleZone reports whether name is a time zone a schedule can use, such as Europe/London.
func ValidateScheduleZone(name string) error {
	if _, err := loadCalendarZone(name); err != nil {
		return ErrInvalidScheduleZone
	}
	return nil
}

func ValidateScheduleCron(expression string) error {
	if _, err := parseScheduleCron(expression); err != nil {
		return ErrInvalidScheduleCron
	}
	_, err := NextScheduleOccurrence(expression, time.UTC, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return ErrInvalidScheduleCron
	}
	return nil
}

type cronField struct {
	values   map[int]bool
	wildcard bool
}
type scheduleCron struct{ minute, hour, dom, month, dow cronField }

func parseScheduleCron(expression string) (scheduleCron, error) {
	if utf8.RuneCountInString(expression) > maxScheduleCronLength {
		return scheduleCron{}, ErrInvalidInput
	}
	parts := strings.Fields(expression)
	if len(parts) != 5 {
		return scheduleCron{}, ErrInvalidInput
	}
	bounds := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	fields := make([]cronField, 5)
	for i, part := range parts {
		field, err := parseCronField(part, bounds[i][0], bounds[i][1])
		if err != nil {
			return scheduleCron{}, ErrInvalidInput
		}
		if i == 4 && field.values[7] {
			field.values[0] = true
			delete(field.values, 7)
		}
		fields[i] = field
	}
	return scheduleCron{fields[0], fields[1], fields[2], fields[3], fields[4]}, nil
}
func parseCronField(text string, min, max int) (cronField, error) {
	field := cronField{values: make(map[int]bool)}
	for _, item := range strings.Split(text, ",") {
		if item == "" {
			return cronField{}, ErrInvalidInput
		}
		base, stepText, hasStep := strings.Cut(item, "/")
		if base == "*" {
			field.wildcard = true
		}
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepText)
			if err != nil || n < 1 || n > max-min+1 {
				return cronField{}, ErrInvalidInput
			}
			step = n
		}
		lo, hi := min, max
		switch {
		case base == "*":
		case strings.Contains(base, "-"):
			a, b, ok := strings.Cut(base, "-")
			if !ok {
				return cronField{}, ErrInvalidInput
			}
			var err error
			lo, err = strconv.Atoi(a)
			if err != nil {
				return cronField{}, ErrInvalidInput
			}
			hi, err = strconv.Atoi(b)
			if err != nil || lo < min || hi > max || lo > hi {
				return cronField{}, ErrInvalidInput
			}
		default:
			value, err := strconv.Atoi(base)
			if err != nil || value < min || value > max {
				return cronField{}, ErrInvalidInput
			}
			lo, hi = value, value
			if hasStep {
				return cronField{}, ErrInvalidInput
			}
		}
		for value := lo; value <= hi; value += step {
			field.values[value] = true
		}
	}
	if len(field.values) == 0 {
		return cronField{}, ErrInvalidInput
	}
	return field, nil
}

// NextAfter is when the schedule runs next after a moment, in UTC, whether or not it is paused.
func (s Schedule) NextAfter(after time.Time) (time.Time, error) {
	zone, err := loadCalendarZone(s.TimeZone)
	if err != nil {
		return time.Time{}, ErrInvalidScheduleZone
	}
	return NextScheduleOccurrence(s.Cron, zone, after)
}

func (s Schedule) occurrences(after, through time.Time) (first, last time.Time, count int64, err error) {
	zone, err := loadCalendarZone(s.TimeZone)
	if err != nil {
		return time.Time{}, time.Time{}, 0, ErrInvalidScheduleZone
	}
	return countScheduleOccurrences(s.Cron, zone, after, through)
}

// scheduleMoment is the moment, in UTC, at which a schedule runs for wall, a time written in UTC. A time the clock
// skips runs at the next moment that exists, and a time the clock shows twice runs the first time. A later wall never
// gives an earlier moment.
func scheduleMoment(wall time.Time, zone *time.Location) time.Time {
	at := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), 0, 0, zone)
	start, end := at.ZoneBounds()
	switch shown := onClock(at); {
	case shown.Before(wall):
		at = end
	case shown.After(wall):
		at = start
	case !start.IsZero():
		_, offset := at.Zone()
		_, before := start.Add(-time.Second).Zone()
		if earlier := at.Add(time.Duration(offset-before) * time.Second); earlier.Before(start) {
			at = earlier
		}
	}
	return at.UTC()
}

// NextScheduleOccurrence returns the next matching minute strictly after after, in UTC.
// The clock of zone decides which minutes match; DOM and DOW use cron's OR rule when both are
// restricted. Five fields guarantee no occurrence can be closer than a minute.
func NextScheduleOccurrence(expression string, zone *time.Location, after time.Time) (time.Time, error) {
	cron, err := parseScheduleCron(expression)
	if err != nil {
		return time.Time{}, err
	}
	startDay := dayOf(onClock(after.In(zone)))
	for day := startDay; day.Before(startDay.AddDate(8, 0, 0)); day = day.Add(eventDay) {
		if !scheduleCronDayMatches(cron, day) || !scheduleMoment(day.Add(eventDay-time.Minute), zone).After(after) {
			continue
		}
		for hour := range 24 {
			if !cron.hour.values[hour] {
				continue
			}
			for minute := range 60 {
				if !cron.minute.values[minute] {
					continue
				}
				candidate := scheduleMoment(day.Add(time.Duration(hour)*time.Hour+time.Duration(minute)*time.Minute), zone)
				if candidate.After(after) {
					return candidate, nil
				}
			}
		}
	}
	return time.Time{}, fmt.Errorf("cron expression has no occurrence in eight years: %w", ErrInvalidInput)
}

func newScheduleID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	encoded := hex.EncodeToString(value[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", encoded[:8], encoded[8:12], encoded[12:16], encoded[16:20], encoded[20:]), nil
}
