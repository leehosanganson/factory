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

// MaxSessionsPerPrincipal leaves room for all 100 setup accounts in the global limit.
const MaxSessionsPerPrincipal = 10

const dashboardSessionTimeout = 5 * time.Second

// DashboardSession is one signed-in browser. TokenHash is the SHA-256 of the
// cookie value, so a copy of the database cannot be used to sign in.
type DashboardSession struct {
	TokenHash   string
	Kind        string
	PrincipalID string
	Role        string
	Provider    string
	// Link fingerprints the link used at sign-in without storing the provider's subject.
	Link         string
	CreatedOrder int64
	// Username names the password account, if the sign-in used one.
	Username string
	// Credential fingerprints what the person signed in with. The session ends once it changes.
	Credential string
	ExpiresAt  time.Time
}

// MatchesProvider checks the service binding encoded in team session kinds.
func (s DashboardSession) MatchesProvider(fingerprint string) bool {
	return s.Provider != "oidc" || fingerprint != "" && s.Kind == "account:"+fingerprint
}

// DashboardSessionStore keeps sign-ins across a restart. Only the durable stores implement it.
type DashboardSessionStore interface {
	// SetDashboardLink changes the allowed link and ends sessions from the old one.
	// An empty username sets the provider fingerprint; an empty link denies sign-in.
	SetDashboardLink(ctx context.Context, provider, username, link string) error
	// CreateDashboardSession drops expired sessions and the principal's oldest at its cap, or returns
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
	if session.Provider != "" {
		var blocked bool
		var provider string
		err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM factory_dashboard_links WHERE provider=$1 AND
   ((username='' AND link='') OR (username=$2 AND link<>$3))),
   COALESCE((SELECT link FROM factory_dashboard_links WHERE provider=$1 AND username=''), '')`, session.Provider, session.Username, session.Link).Scan(&blocked, &provider)
		if err != nil || blocked || session.Link == "" || !session.MatchesProvider(provider) {
			return errDashboardSessionsUnavailable
		}
	}
	// Admission is serialized, so insertion order also breaks ties across Controllers with different clocks.
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_dashboard_sessions WHERE token_hash IN
		(SELECT token_hash FROM factory_dashboard_sessions WHERE principal_id=$1 ORDER BY created_order DESC LIMIT 1 OFFSET $2)`, session.PrincipalID, MaxSessionsPerPrincipal-1); err != nil {
		return errDashboardSessionsUnavailable
	}
	var live int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_dashboard_sessions`).Scan(&live); err != nil {
		return errDashboardSessionsUnavailable
	}
	if live >= limit {
		return ErrDashboardSessionsFull
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_dashboard_sessions(token_hash,kind,principal_id,role,username,credential,expires_at_ms,provider,created_order)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,(SELECT COALESCE(MAX(created_order),0)+1 FROM factory_dashboard_sessions))`,
		session.TokenHash, session.Kind, session.PrincipalID, session.Role, session.Username, session.Credential, session.ExpiresAt.UnixMilli(), session.Provider); err != nil {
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
	var provider string
	err := db.QueryRowContext(ctx, `SELECT kind,principal_id,role,username,credential,expires_at_ms,provider,created_order,
 COALESCE((SELECT link FROM factory_dashboard_links WHERE provider=s.provider AND username=''), '')
 FROM factory_dashboard_sessions s WHERE token_hash=$1 AND expires_at_ms>$2`, tokenHash, now.UnixMilli()).
		Scan(&session.Kind, &session.PrincipalID, &session.Role, &session.Username, &session.Credential, &expires, &session.Provider, &session.CreatedOrder, &provider)
	if errors.Is(err, sql.ErrNoRows) {
		return DashboardSession{}, ErrNotFound
	}
	if err != nil {
		return DashboardSession{}, errDashboardSessionsUnavailable
	}
	if !session.MatchesProvider(provider) {
		return DashboardSession{}, ErrNotFound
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

const lockDashboardSessions = `LOCK TABLE factory_dashboard_sessions IN SHARE ROW EXCLUSIVE MODE`

// Serialize revocation with admission, even when the provider has no sessions yet.
// SQLite takes its writer lock at the first write.
func setDashboardLink(ctx context.Context, db *sql.DB, provider, username, link string, postgres bool) error {
	ctx, cancel := context.WithTimeout(ctx, dashboardSessionTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errDashboardSessionsUnavailable
	}
	defer tx.Rollback()
	if postgres {
		if _, err := tx.ExecContext(ctx, lockDashboardSessions); err != nil {
			return errDashboardSessionsUnavailable
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_dashboard_sessions WHERE provider=$1 AND
 (username=$2 OR ($2='' AND ($3='' OR NOT EXISTS
 (SELECT 1 FROM factory_dashboard_links WHERE provider=$1 AND username='' AND link=$3))))`, provider, username, link); err != nil {
		return errDashboardSessionsUnavailable
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_dashboard_links(provider,username,link) VALUES($1,$2,$3)
		ON CONFLICT(provider,username) DO UPDATE SET link=excluded.link`, provider, username, link); err != nil {
		return errDashboardSessionsUnavailable
	}
	if tx.Commit() != nil {
		return errDashboardSessionsUnavailable
	}
	return nil
}

func (s *SQLiteStore) SetDashboardLink(ctx context.Context, provider, username, link string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return setDashboardLink(ctx, s.db, provider, username, link, false)
}

func (s *PostgresStore) SetDashboardLink(ctx context.Context, provider, username, link string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return setDashboardLink(ctx, s.db, provider, username, link, true)
}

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
	if _, err := tx.ExecContext(ctx, lockDashboardSessions); err != nil {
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
