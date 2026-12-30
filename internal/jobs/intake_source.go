package restjobs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

const maxIntakeSourceErrorBytes = 64
const maxIntakeSourceRows = 200

// IntakeSource is the UI-managed setting for a GitHub repository and exact label. Owner is the operator who turned it on.
type IntakeSource struct {
	ID               string     `json:"id"`
	Tracker          string     `json:"tracker"`
	SourceRepository string     `json:"source"`
	TriggerLabel     string     `json:"label"`
	Owner            string     `json:"owner"`
	Enabled          bool       `json:"enabled"`
	CreatedAt        time.Time  `json:"created_at"`
	LastCheckedAt    *time.Time `json:"last_checked_at,omitempty"`
	LastError        string     `json:"last_error"`
}

// IntakeSourceStore persists UI-managed issue intake. Only PostgreSQL offers it.
type IntakeSourceStore interface {
	ListIntakeSources(ctx context.Context) ([]IntakeSource, error)
	GetIntakeSource(ctx context.Context, source, label string) (IntakeSource, error)
	SaveIntakeSource(ctx context.Context, source, label, owner string, enabled bool) (IntakeSource, error)
	RecordIntakeSourceCheck(ctx context.Context, source, label string, checkedAt time.Time, lastError string) error
}

var _ IntakeSourceStore = (*PostgresStore)(nil)

// ListIntakeSources returns the most recently created intake settings, bounded.
func (s *PostgresStore) ListIntakeSources(ctx context.Context) ([]IntakeSource, error) {
	if ctx == nil || s == nil || s.db == nil {
		return nil, ErrInvalidInput
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,tracker,source,label,owner,enabled,created_at,last_checked_at,last_error FROM factory_intake_sources ORDER BY created_at,source,label LIMIT $1`, maxIntakeSourceRows)
	if err != nil {
		return nil, errors.New("read PostgreSQL issue intake settings")
	}
	defer rows.Close()
	var sources []IntakeSource
	for rows.Next() {
		source, err := scanIntakeSource(rows)
		if err != nil {
			return nil, err
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("read PostgreSQL issue intake settings")
	}
	return sources, nil
}

// GetIntakeSource reads one exact source/label setting, or ErrNotFound.
func (s *PostgresStore) GetIntakeSource(ctx context.Context, source, label string) (IntakeSource, error) {
	if ctx == nil || s == nil || s.db == nil || validateIntakeOwner(source, label, IntakeOwnerPoller, 1) != nil {
		return IntakeSource{}, ErrInvalidInput
	}
	row := s.db.QueryRowContext(ctx, `SELECT id,tracker,source,label,owner,enabled,created_at,last_checked_at,last_error FROM factory_intake_sources WHERE tracker='github' AND lower(source)=lower($1) AND label=$2`, source, label)
	item, err := scanIntakeSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return IntakeSource{}, ErrNotFound
	}
	return item, err
}

// SaveIntakeSource creates or updates the setting. It does not register the
// intake owner; callers register the poller owner through RegisterIntakeOwner first.
func (s *PostgresStore) SaveIntakeSource(ctx context.Context, source, label, owner string, enabled bool) (IntakeSource, error) {
	if ctx == nil || s == nil || s.db == nil || validateIntakeOwner(source, label, IntakeOwnerPoller, 1) != nil {
		return IntakeSource{}, ErrInvalidInput
	}
	principal, err := normalizePrincipalID(owner)
	if err != nil || principal == "" {
		return IntakeSource{}, ErrInvalidInput
	}
	id, err := newIntakeSourceID()
	if err != nil {
		return IntakeSource{}, errors.New("create issue intake setting identity")
	}
	if prior, err := s.GetIntakeSource(ctx, source, label); err == nil {
		source = prior.SourceRepository
	} else if !errors.Is(err, ErrNotFound) {
		return IntakeSource{}, err
	}
	row := s.db.QueryRowContext(ctx, `INSERT INTO factory_intake_sources(id,tracker,source,label,owner,enabled,created_at) VALUES($1,'github',$2,$3,$4,$5,clock_timestamp())
ON CONFLICT (tracker,source,label) DO UPDATE SET owner=EXCLUDED.owner, enabled=EXCLUDED.enabled
RETURNING id,tracker,source,label,owner,enabled,created_at,last_checked_at,last_error`, id, source, label, principal, enabled)
	item, err := scanIntakeSource(row)
	if err != nil {
		return IntakeSource{}, errors.New("save PostgreSQL issue intake setting")
	}
	return item, nil
}

// EnablePollerIntakeSource turns one exact source/label on for the in-process
// poller in a single transaction. It registers the poller owner when the pair is
// new, or requires an existing poller owner that already has a dashboard row, then
// turns off the repository's other labels and saves the enabled row. Any failure
// rolls back every part, so an owner is never left without its setting.
func (s *PostgresStore) EnablePollerIntakeSource(ctx context.Context, source, label, owner string) (IntakeSource, error) {
	if ctx == nil || s == nil || s.db == nil || validateIntakeOwner(source, label, IntakeOwnerPoller, 1) != nil {
		return IntakeSource{}, ErrInvalidInput
	}
	principal, err := normalizePrincipalID(owner)
	if err != nil || principal == "" {
		return IntakeSource{}, ErrInvalidInput
	}
	id, err := newIntakeSourceID()
	if err != nil {
		return IntakeSource{}, errors.New("create issue intake setting identity")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return IntakeSource{}, errors.New("begin PostgreSQL issue intake change")
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended(lower($1) || chr(31) || $2, 0))`, source, label); err != nil {
		return IntakeSource{}, errors.New("lock PostgreSQL intake-owner pair")
	}
	var kind IntakeOwnerKind
	registered := false
	err = tx.QueryRowContext(ctx, `SELECT source_repository,owner_kind FROM factory_intake_owners WHERE lower(source_repository)=lower($1) AND trigger_label=$2 FOR UPDATE`, source, label).Scan(&source, &kind)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		registered = true
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_intake_owners(source_repository,trigger_label,owner_kind,generation) VALUES($1,$2,$3,1)`, source, label, IntakeOwnerPoller); err != nil {
			return IntakeSource{}, errors.New("register PostgreSQL intake owner")
		}
		if err := insertIntakeOwnerAudit(ctx, tx, IntakeOwnerAudit{IntakeOwner: IntakeOwner{SourceRepository: source, TriggerLabel: label, Kind: IntakeOwnerPoller, Generation: 1}, Operation: "registered"}); err != nil {
			return IntakeSource{}, err
		}
	case err != nil:
		return IntakeSource{}, errors.New("read PostgreSQL intake owner")
	case kind != IntakeOwnerPoller:
		return IntakeSource{}, ErrIntakeOwnerConflict
	}
	if !registered {
		var managed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_intake_sources WHERE tracker='github' AND lower(source)=lower($1) AND label=$2)`, source, label).Scan(&managed); err != nil {
			return IntakeSource{}, errors.New("read PostgreSQL issue intake setting")
		}
		if !managed {
			return IntakeSource{}, ErrIntakeOwnerConflict
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_intake_sources SET enabled=false WHERE tracker='github' AND lower(source)=lower($1) AND label<>$2 AND enabled`, source, label); err != nil {
		return IntakeSource{}, errors.New("save PostgreSQL issue intake setting")
	}
	row := tx.QueryRowContext(ctx, `INSERT INTO factory_intake_sources(id,tracker,source,label,owner,enabled,created_at) VALUES($1,'github',$2,$3,$4,true,clock_timestamp())
ON CONFLICT (tracker,source,label) DO UPDATE SET owner=EXCLUDED.owner, enabled=true
RETURNING id,tracker,source,label,owner,enabled,created_at,last_checked_at,last_error`, id, source, label, principal)
	item, err := scanIntakeSource(row)
	if err != nil {
		return IntakeSource{}, errors.New("save PostgreSQL issue intake setting")
	}
	if err := tx.Commit(); err != nil {
		return IntakeSource{}, errors.New("commit PostgreSQL issue intake change")
	}
	return item, nil
}

// RecordIntakeSourceCheck stores when an enabled setting was last polled and a bounded error code.
func (s *PostgresStore) RecordIntakeSourceCheck(ctx context.Context, source, label string, checkedAt time.Time, lastError string) error {
	if ctx == nil || s == nil || s.db == nil || validateIntakeOwner(source, label, IntakeOwnerPoller, 1) != nil || checkedAt.IsZero() || len(lastError) > maxIntakeSourceErrorBytes {
		return ErrInvalidInput
	}
	result, err := s.db.ExecContext(ctx, `UPDATE factory_intake_sources SET last_checked_at=$3,last_error=$4 WHERE tracker='github' AND lower(source)=lower($1) AND label=$2`, source, label, checkedAt.UTC(), lastError)
	if err != nil {
		return errors.New("record PostgreSQL issue intake check")
	}
	if affected, err := result.RowsAffected(); err != nil || affected != 1 {
		return ErrNotFound
	}
	return nil
}

// ClearIntakeTokenErrors forgets token-class check errors on GitHub settings after a new token is connected, so the next check decides again.
func (s *PostgresStore) ClearIntakeTokenErrors(ctx context.Context) error {
	if ctx == nil || s == nil || s.db == nil {
		return ErrInvalidInput
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE factory_intake_sources SET last_error='' WHERE tracker='github' AND last_error IN ('token_rejected','issues_forbidden')`); err != nil {
		return errors.New("clear PostgreSQL issue intake token errors")
	}
	return nil
}

type intakeSourceScanner interface {
	Scan(dest ...any) error
}

func scanIntakeSource(row intakeSourceScanner) (IntakeSource, error) {
	var item IntakeSource
	var checked sql.NullTime
	if err := row.Scan(&item.ID, &item.Tracker, &item.SourceRepository, &item.TriggerLabel, &item.Owner, &item.Enabled, &item.CreatedAt, &checked, &item.LastError); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return IntakeSource{}, err
		}
		return IntakeSource{}, errors.New("read PostgreSQL issue intake setting")
	}
	if checked.Valid {
		at := checked.Time.UTC()
		item.LastCheckedAt = &at
	}
	item.CreatedAt = item.CreatedAt.UTC()
	return item, nil
}

func newIntakeSourceID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "intake-" + hex.EncodeToString(raw[:]), nil
}
