package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	_ EventStore = (*SQLiteStore)(nil)
	_ EventStore = (*PostgresStore)(nil)
)

const (
	eventColumns = `id,revision,title,all_day,start_at,end_at,time_zone,repeats,repeat_until,skipped,project,place,notes,created_by,create_key,create_hash`
	eventTimeout = 10 * time.Second
	// eventForever is the last day of an event that repeats without an end.
	eventForever = "9999-12-31"
)

// eventDB keeps events in either database.
type eventDB struct {
	db      *sql.DB
	project projectSQL
	// lockRow and lockCreator hold back other changes until the transaction ends, where the store does not do so itself.
	lockRow, lockCreator string
}

func (s *SQLiteStore) eventDB() eventDB { return eventDB{db: s.db, project: sqliteProjectSQL} }

func (s *PostgresStore) eventDB() eventDB {
	return eventDB{db: s.db, project: postgresProjectSQL, lockRow: ` FOR UPDATE`, lockCreator: `SELECT pg_advisory_xact_lock(hashtextextended('factory_events:' || $1::text, 0))`}
}

func scanEvent(row interface{ Scan(...any) error }) (CalendarEvent, error) {
	var event CalendarEvent
	var skipped string
	err := row.Scan(&event.ID, &event.Revision, &event.Title, &event.AllDay, &event.Start, &event.End, &event.TimeZone, &event.Repeat, &event.RepeatUntil,
		&skipped, &event.Repository, &event.Place, &event.Notes, &event.CreatedBy, &event.key, &event.hash)
	if errors.Is(err, sql.ErrNoRows) {
		return CalendarEvent{}, ErrNotFound
	}
	if err != nil {
		return CalendarEvent{}, errors.New("read event")
	}
	if skipped != "" {
		event.Skipped = strings.Split(skipped, ",")
	}
	return event, nil
}

// eventDays are the first and last day on which the event can take place, for the range query.
func eventDays(times eventTimes) (first, last string) {
	first, last = times.firstDay().Format(EventDayLayout), eventForever
	if day := times.lastDay(); !day.IsZero() {
		last = day.Format(EventDayLayout)
	}
	return first, last
}

func (d eventDB) change(change func(context.Context, *sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), eventTimeout)
	defer cancel()
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("begin event change")
	}
	defer tx.Rollback()
	if err := change(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errors.New("commit event change")
	}
	return nil
}

// insert saves a new event within its creator's limit. The caller holds back other events of the creator.
func (d eventDB) insert(ctx context.Context, tx *sql.Tx, event CalendarEvent, times eventTimes) error {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_events WHERE created_by=$1`, event.CreatedBy).Scan(&count); err != nil {
		return errors.New("count events")
	}
	if count >= MaxEventsPerCreator {
		return ErrEventLimit
	}
	first, last := eventDays(times)
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_events(`+eventColumns+`,first_day,last_day) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
		event.ID, event.Revision, event.Title, event.AllDay, event.Start, event.End, event.TimeZone, event.Repeat, event.RepeatUntil,
		strings.Join(event.Skipped, ","), event.Repository, event.Place, event.Notes, event.CreatedBy, event.key, event.hash, first, last); err != nil {
		return errors.New("save event")
	}
	return nil
}

func (d eventDB) lock(ctx context.Context, tx *sql.Tx, creator string) error {
	if d.lockCreator == "" {
		return nil
	}
	if _, err := tx.ExecContext(ctx, d.lockCreator, creator); err != nil {
		return errors.New("lock events")
	}
	return nil
}

func (d eventDB) create(event CalendarEvent, times eventTimes) (saved CalendarEvent, replayed bool, err error) {
	saved = event
	err = d.change(func(ctx context.Context, tx *sql.Tx) error {
		if err := d.lock(ctx, tx, event.CreatedBy); err != nil {
			return err
		}
		if event.key != "" {
			stored, err := scanEvent(tx.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM factory_events WHERE created_by=$1 AND create_key=$2`, event.CreatedBy, event.key))
			if err == nil {
				saved, replayed, err = stored.replayOf(event)
				return err
			}
			if !errors.Is(err, ErrNotFound) {
				return err
			}
		}
		return d.insert(ctx, tx, event, times)
	})
	if err != nil {
		return CalendarEvent{}, false, err
	}
	return saved, replayed, nil
}

func (d eventDB) get(id string) (CalendarEvent, error) {
	return scanEvent(d.db.QueryRow(`SELECT `+eventColumns+` FROM factory_events WHERE id=$1`, id))
}

// changeEvent runs change on a stored event while nothing else can change it.
func (d eventDB) changeEvent(id string, change func(context.Context, *sql.Tx, CalendarEvent) error) error {
	return d.change(func(ctx context.Context, tx *sql.Tx) error {
		event, err := scanEvent(tx.QueryRowContext(ctx, `SELECT `+eventColumns+` FROM factory_events WHERE id=$1`+d.lockRow, id))
		if err != nil {
			return err
		}
		return change(ctx, tx, event)
	})
}

func (d eventDB) update(id, actor string, operator bool, revision int64, input EventInput) (CalendarEvent, error) {
	var saved CalendarEvent
	err := d.changeEvent(id, func(ctx context.Context, tx *sql.Tx, event CalendarEvent) error {
		next, times, err := event.updated(actor, operator, revision, input)
		if err != nil {
			return err
		}
		first, last := eventDays(times)
		if _, err := tx.ExecContext(ctx, `UPDATE factory_events SET revision=$1,title=$2,all_day=$3,start_at=$4,end_at=$5,time_zone=$6,repeats=$7,repeat_until=$8,skipped=$9,project=$10,place=$11,notes=$12,first_day=$13,last_day=$14 WHERE id=$15`,
			next.Revision, next.Title, next.AllDay, next.Start, next.End, next.TimeZone, next.Repeat, next.RepeatUntil, strings.Join(next.Skipped, ","), next.Repository, next.Place, next.Notes, first, last, id); err != nil {
			return errors.New("save event")
		}
		saved = next
		return nil
	})
	return saved, err
}

func (d eventDB) delete(id, actor string, operator bool, revision int64) error {
	return d.changeEvent(id, func(ctx context.Context, tx *sql.Tx, event CalendarEvent) error {
		if err := event.mayChange(actor, operator, revision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_events WHERE id=$1`, id); err != nil {
			return errors.New("delete event")
		}
		return nil
	})
}

// skip leaves out one day, and runs then with the changed event in the same transaction.
func (d eventDB) skip(id, actor string, operator bool, revision int64, day string, then func(context.Context, *sql.Tx, CalendarEvent) error) error {
	return d.changeEvent(id, func(ctx context.Context, tx *sql.Tx, event CalendarEvent) error {
		event, err := event.without(actor, operator, revision, day)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_events SET revision=$1,skipped=$2 WHERE id=$3`, event.Revision, strings.Join(event.Skipped, ","), id); err != nil {
			return errors.New("save event")
		}
		if then == nil {
			return nil
		}
		return then(ctx, tx, event)
	})
}

func (d eventDB) replace(id, actor string, operator bool, revision int64, day string, input EventInput) (CalendarEvent, error) {
	var made CalendarEvent
	err := d.skip(id, actor, operator, revision, day, func(ctx context.Context, tx *sql.Tx, series CalendarEvent) error {
		event, times, err := replacing(series, input)
		if err != nil {
			return err
		}
		if err := d.lock(ctx, tx, event.CreatedBy); err != nil {
			return err
		}
		made = event
		return d.insert(ctx, tx, event, times)
	})
	if err != nil {
		return CalendarEvent{}, err
	}
	return made, nil
}

func (d eventDB) list(window CalendarRange, open OpenProjects) ([]Occurrence, bool, error) {
	// An event can be up to a day away from the range by the clock of another time zone.
	query := `SELECT ` + eventColumns + ` FROM factory_events WHERE first_day<=$1 AND last_day>=$2`
	args := []any{window.ToDay.Add(2 * eventDay).Format(EventDayLayout), window.FromDay.Add(-2 * eventDay).Format(EventDayLayout)}
	if !open.All {
		aliases, err := open.param()
		if err != nil {
			return nil, false, err
		}
		args = append(args, aliases)
		query += ` AND project IN ` + fmt.Sprintf(d.project.list, "$3")
	}
	ctx, cancel := context.WithTimeout(context.Background(), eventTimeout)
	defer cancel()
	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, errors.New("list events")
	}
	defer rows.Close()
	reader := newCalendarReader(window)
	for rows.Next() {
		event, err := scanEvent(rows)
		if err != nil {
			return nil, false, err
		}
		if err := reader.add(event); err != nil {
			return nil, false, err
		}
	}
	if rows.Err() != nil {
		return nil, false, errors.New("list events")
	}
	found, truncated := reader.result()
	return found, truncated, nil
}

// changeEvents holds the store lock for change, as every write to SQLite does.
func (s *SQLiteStore) changeEvents(change func(eventDB) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.dbClosed {
		return ErrManagerClosed
	}
	return change(s.eventDB())
}

func (s *SQLiteStore) CreateEvent(actor, key string, input EventInput) (saved CalendarEvent, replayed bool, err error) {
	event, times, err := createEvent(actor, key, input)
	if err != nil {
		return CalendarEvent{}, false, err
	}
	err = s.changeEvents(func(d eventDB) (err error) {
		saved, replayed, err = d.create(event, times)
		return err
	})
	return saved, replayed, err
}

func (s *SQLiteStore) GetEvent(id string) (CalendarEvent, error) {
	if err := s.checkOpen(); err != nil {
		return CalendarEvent{}, err
	}
	return s.eventDB().get(id)
}

func (s *SQLiteStore) UpdateEvent(id, actor string, operator bool, revision int64, input EventInput) (saved CalendarEvent, err error) {
	err = s.changeEvents(func(d eventDB) (err error) {
		saved, err = d.update(id, actor, operator, revision, input)
		return err
	})
	return saved, err
}

func (s *SQLiteStore) DeleteEvent(id, actor string, operator bool, revision int64) error {
	return s.changeEvents(func(d eventDB) error { return d.delete(id, actor, operator, revision) })
}

func (s *SQLiteStore) SkipOccurrence(id, actor string, operator bool, revision int64, day string) error {
	return s.changeEvents(func(d eventDB) error { return d.skip(id, actor, operator, revision, day, nil) })
}

func (s *SQLiteStore) ReplaceOccurrence(id, actor string, operator bool, revision int64, day string, input EventInput) (made CalendarEvent, err error) {
	err = s.changeEvents(func(d eventDB) (err error) {
		made, err = d.replace(id, actor, operator, revision, day, input)
		return err
	})
	return made, err
}

func (s *SQLiteStore) ListCalendar(window CalendarRange, open OpenProjects) ([]Occurrence, bool, error) {
	if err := s.checkOpen(); err != nil {
		return nil, false, err
	}
	return s.eventDB().list(window, open)
}

func (s *PostgresStore) CreateEvent(actor, key string, input EventInput) (CalendarEvent, bool, error) {
	event, times, err := createEvent(actor, key, input)
	if err != nil {
		return CalendarEvent{}, false, err
	}
	if err := s.checkAccepting(); err != nil {
		return CalendarEvent{}, false, err
	}
	return s.eventDB().create(event, times)
}

func (s *PostgresStore) GetEvent(id string) (CalendarEvent, error) {
	if err := s.checkOpen(); err != nil {
		return CalendarEvent{}, err
	}
	return s.eventDB().get(id)
}

func (s *PostgresStore) UpdateEvent(id, actor string, operator bool, revision int64, input EventInput) (CalendarEvent, error) {
	if err := s.checkAccepting(); err != nil {
		return CalendarEvent{}, err
	}
	return s.eventDB().update(id, actor, operator, revision, input)
}

func (s *PostgresStore) DeleteEvent(id, actor string, operator bool, revision int64) error {
	if err := s.checkAccepting(); err != nil {
		return err
	}
	return s.eventDB().delete(id, actor, operator, revision)
}

func (s *PostgresStore) SkipOccurrence(id, actor string, operator bool, revision int64, day string) error {
	if err := s.checkAccepting(); err != nil {
		return err
	}
	return s.eventDB().skip(id, actor, operator, revision, day, nil)
}

func (s *PostgresStore) ReplaceOccurrence(id, actor string, operator bool, revision int64, day string, input EventInput) (CalendarEvent, error) {
	if err := s.checkAccepting(); err != nil {
		return CalendarEvent{}, err
	}
	return s.eventDB().replace(id, actor, operator, revision, day, input)
}

func (s *PostgresStore) ListCalendar(window CalendarRange, open OpenProjects) ([]Occurrence, bool, error) {
	if err := s.checkOpen(); err != nil {
		return nil, false, err
	}
	return s.eventDB().list(window, open)
}
