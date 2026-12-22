package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrDashboardSessionsFull means no more people can be signed in until a session ends.
var ErrDashboardSessionsFull = errors.New("dashboard session capacity full")

var errDashboardSessionsUnavailable = errors.New("dashboard sessions are unavailable")

const dashboardSessionTimeout = 5 * time.Second

// DashboardSession is one signed-in browser. TokenHash is the SHA-256 of the
// cookie value, so a copy of the database cannot be used to sign in.
type DashboardSession struct {
	TokenHash   string
	Kind        string
	PrincipalID string
	Role        string
	// Username names the password account, if the sign-in used one.
	Username string
	// Credential fingerprints what the person signed in with. The session ends once it changes.
	Credential string
	ExpiresAt  time.Time
}

// DashboardSessionStore keeps sign-ins across a restart. Only the durable stores implement it.
type DashboardSessionStore interface {
	// CreateDashboardSession drops expired sessions and adds this one, or returns
	// ErrDashboardSessionsFull when limit sessions are already live.
	CreateDashboardSession(ctx context.Context, session DashboardSession, now time.Time, limit int) error
	// DashboardSession returns an unexpired session, or ErrNotFound.
	DashboardSession(ctx context.Context, tokenHash string, now time.Time) (DashboardSession, error)
	// MoveDashboardSession gives a session of username its account's new credential.
	MoveDashboardSession(ctx context.Context, tokenHash, username, credential string) error
	// EndDashboardSession ends one session. A non-empty credential ends it only while it still has that credential.
	EndDashboardSession(ctx context.Context, tokenHash, credential string) error
	// EndDashboardSessions ends every session of username.
	EndDashboardSessions(ctx context.Context, username string) error
}

var (
	_ DashboardSessionStore = (*SQLiteStore)(nil)
	_ DashboardSessionStore = (*PostgresStore)(nil)
)

func createDashboardSessionTx(ctx context.Context, tx *sql.Tx, session DashboardSession, now time.Time, limit int) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_dashboard_sessions WHERE expires_at_ms<=$1`, now.UnixMilli()); err != nil {
		return errDashboardSessionsUnavailable
	}
	var live int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_dashboard_sessions`).Scan(&live); err != nil {
		return errDashboardSessionsUnavailable
	}
	if live >= limit {
		return ErrDashboardSessionsFull
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_dashboard_sessions(token_hash,kind,principal_id,role,username,credential,expires_at_ms) VALUES($1,$2,$3,$4,$5,$6,$7)`,
		session.TokenHash, session.Kind, session.PrincipalID, session.Role, session.Username, session.Credential, session.ExpiresAt.UnixMilli()); err != nil {
		return errDashboardSessionsUnavailable
	}
	if err := tx.Commit(); err != nil {
		return errDashboardSessionsUnavailable
	}
	return nil
}

func readDashboardSession(ctx context.Context, db *sql.DB, tokenHash string, now time.Time) (DashboardSession, error) {
	ctx, cancel := context.WithTimeout(ctx, dashboardSessionTimeout)
	defer cancel()
	session := DashboardSession{TokenHash: tokenHash}
	var expires int64
	err := db.QueryRowContext(ctx, `SELECT kind,principal_id,role,username,credential,expires_at_ms FROM factory_dashboard_sessions WHERE token_hash=$1 AND expires_at_ms>$2`, tokenHash, now.UnixMilli()).
		Scan(&session.Kind, &session.PrincipalID, &session.Role, &session.Username, &session.Credential, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return DashboardSession{}, ErrNotFound
	}
	if err != nil {
		return DashboardSession{}, errDashboardSessionsUnavailable
	}
	session.ExpiresAt = time.UnixMilli(expires).UTC()
	return session, nil
}

func changeDashboardSessions(ctx context.Context, db *sql.DB, query string, args ...any) error {
	ctx, cancel := context.WithTimeout(ctx, dashboardSessionTimeout)
	defer cancel()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		return errDashboardSessionsUnavailable
	}
	return nil
}

const (
	moveDashboardSessionSQL = `UPDATE factory_dashboard_sessions SET credential=$1 WHERE token_hash=$2 AND username=$3`
	endDashboardSessionSQL  = `DELETE FROM factory_dashboard_sessions WHERE token_hash=$1 AND ($2='' OR credential=$2)`
	endDashboardSessionsSQL = `DELETE FROM factory_dashboard_sessions WHERE username=$1`
)

func (s *SQLiteStore) CreateDashboardSession(ctx context.Context, session DashboardSession, now time.Time, limit int) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, dashboardSessionTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errDashboardSessionsUnavailable
	}
	defer tx.Rollback()
	return createDashboardSessionTx(ctx, tx, session, now, limit)
}

func (s *SQLiteStore) DashboardSession(ctx context.Context, tokenHash string, now time.Time) (DashboardSession, error) {
	if err := s.checkOpen(); err != nil {
		return DashboardSession{}, err
	}
	return readDashboardSession(ctx, s.db, tokenHash, now)
}

func (s *SQLiteStore) MoveDashboardSession(ctx context.Context, tokenHash, username, credential string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return changeDashboardSessions(ctx, s.db, moveDashboardSessionSQL, credential, tokenHash, username)
}

func (s *SQLiteStore) EndDashboardSession(ctx context.Context, tokenHash, credential string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return changeDashboardSessions(ctx, s.db, endDashboardSessionSQL, tokenHash, credential)
}

func (s *SQLiteStore) EndDashboardSessions(ctx context.Context, username string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return changeDashboardSessions(ctx, s.db, endDashboardSessionsSQL, username)
}

func (s *PostgresStore) CreateDashboardSession(ctx context.Context, session DashboardSession, now time.Time, limit int) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, dashboardSessionTimeout)
	defer cancel()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errDashboardSessionsUnavailable
	}
	defer tx.Rollback()
	// Controllers sharing the database count and add one at a time. Readers do not wait.
	if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_dashboard_sessions IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return errDashboardSessionsUnavailable
	}
	return createDashboardSessionTx(ctx, tx, session, now, limit)
}

func (s *PostgresStore) DashboardSession(ctx context.Context, tokenHash string, now time.Time) (DashboardSession, error) {
	if err := s.checkOpen(); err != nil {
		return DashboardSession{}, err
	}
	return readDashboardSession(ctx, s.db, tokenHash, now)
}

func (s *PostgresStore) MoveDashboardSession(ctx context.Context, tokenHash, username, credential string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return changeDashboardSessions(ctx, s.db, moveDashboardSessionSQL, credential, tokenHash, username)
}

func (s *PostgresStore) EndDashboardSession(ctx context.Context, tokenHash, credential string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return changeDashboardSessions(ctx, s.db, endDashboardSessionSQL, tokenHash, credential)
}

func (s *PostgresStore) EndDashboardSessions(ctx context.Context, username string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return changeDashboardSessions(ctx, s.db, endDashboardSessionsSQL, username)
}
