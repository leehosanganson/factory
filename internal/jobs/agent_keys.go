package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// ErrAgentKeysFull means the person already has as many connected agents as they may have.
var ErrAgentKeysFull = errors.New("too many connected agents")

var errAgentKeysUnavailable = errors.New("agent keys are unavailable")

// MaxAgentKeysPerPrincipal is enough for one agent on each of a person's machines.
const MaxAgentKeysPerPrincipal = 10

const (
	agentKeyTimeout      = 5 * time.Second
	maxAgentKeyNameRunes = 40
)

// What a connected agent may do.
const (
	AgentKeyMemory = "memory"
	AgentKeyRead   = "read"
	AgentKeyWrite  = "write"
)

// AgentKey lets a person's own agent act for them. KeyHash is the SHA-256 of the key, so a copy of
// the database cannot be used to act as anyone. What the person may do is read from their account at
// each use and is never stored here.
type AgentKey struct {
	ID      string
	Name    string
	KeyHash string
	// Kind says how the person signed in when they made the key: with an account, or on a server without sign-in.
	Kind        string
	PrincipalID string
	Username    string
	// Credential is the password of an account in a password file as it was then, as a fingerprint. Empty otherwise.
	Credential string
	// Access is AgentKeyMemory, AgentKeyRead or AgentKeyWrite. A stored key can have another value, which allows nothing.
	Access string
	// Project is the ID of the one project the agent works in. Empty means all that the person may open.
	Project   string
	CreatedAt time.Time
	// LastUsedAt is zero until the key is used.
	LastUsedAt time.Time
}

// AgentKeyStore keeps the keys of connected agents. Only the durable stores implement it.
type AgentKeyStore interface {
	// CreateAgentKey returns ErrAgentKeysFull when the person already has MaxAgentKeysPerPrincipal keys.
	CreateAgentKey(ctx context.Context, key AgentKey) error
	// AgentKeys lists a person's keys, oldest first.
	AgentKeys(ctx context.Context, principalID string) ([]AgentKey, error)
	// AgentKey returns the key with that hash, or ErrNotFound.
	AgentKey(ctx context.Context, keyHash string) (AgentKey, error)
	// UseAgentKey records a use. An earlier time never replaces a later one.
	UseAgentKey(ctx context.Context, id string, at time.Time) error
	// RemoveAgentKey removes one of the person's keys, or returns ErrNotFound.
	RemoveAgentKey(ctx context.Context, principalID, id string) error
	// RemoveAgentKeys removes every key of an account.
	RemoveAgentKeys(ctx context.Context, username string) error
}

var (
	_ AgentKeyStore = (*SQLiteStore)(nil)
	_ AgentKeyStore = (*PostgresStore)(nil)
)

// ValidAgentKeyName reports whether name may stand beside a person's name on tickets, comments and
// in a notebook's history: one short line that shows something, without the marks that history lines use and without
// a comma, which stands before the person's name.
func ValidAgentKeyName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= maxAgentKeyNameRunes &&
		strings.TrimSpace(name) == name && !strings.ContainsAny(name, "@<>,") &&
		strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) || showsNothing(r) }) < 0 &&
		strings.IndexFunc(name, func(r rune) bool { return !unicode.IsMark(r) }) >= 0
}

// showsNothing reports the letters and symbols that take part in a name but look empty.
func showsNothing(r rune) bool {
	return r == '\u2800' || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r)
}

func (k AgentKey) valid() bool {
	return k.ID != "" && k.KeyHash != "" && k.Kind != "" && k.PrincipalID != "" && ValidAgentKeyName(k.Name) &&
		(k.Access == AgentKeyMemory || k.Access == AgentKeyRead || k.Access == AgentKeyWrite) && !k.CreatedAt.IsZero()
}

const agentKeyColumns = `id,name,key_hash,kind,principal_id,username,credential,access_mode,project_id,created_at_ms,last_used_at_ms`

func scanAgentKey(row interface{ Scan(...any) error }) (AgentKey, error) {
	var key AgentKey
	var created, used int64
	if err := row.Scan(&key.ID, &key.Name, &key.KeyHash, &key.Kind, &key.PrincipalID, &key.Username, &key.Credential, &key.Access, &key.Project, &created, &used); err != nil {
		return AgentKey{}, err
	}
	key.CreatedAt = time.UnixMilli(created).UTC()
	if used > 0 {
		key.LastUsedAt = time.UnixMilli(used).UTC()
	}
	return key, nil
}

func createAgentKey(ctx context.Context, db *sql.DB, key AgentKey, postgres bool) error {
	if !key.valid() {
		return ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(ctx, agentKeyTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errAgentKeysUnavailable
	}
	defer tx.Rollback()
	// Controllers sharing the database count and add one at a time. SQLite takes its writer lock at the insert,
	// so the count runs after it there.
	if postgres {
		if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_agent_keys IN SHARE ROW EXCLUSIVE MODE`); err != nil {
			return errAgentKeysUnavailable
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_agent_keys(`+agentKeyColumns+`) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,0)`,
		key.ID, key.Name, key.KeyHash, key.Kind, key.PrincipalID, key.Username, key.Credential, key.Access, key.Project, key.CreatedAt.UnixMilli()); err != nil {
		return errAgentKeysUnavailable
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM factory_agent_keys WHERE principal_id=$1`, key.PrincipalID).Scan(&count); err != nil {
		return errAgentKeysUnavailable
	}
	if count > MaxAgentKeysPerPrincipal {
		return ErrAgentKeysFull
	}
	if tx.Commit() != nil {
		return errAgentKeysUnavailable
	}
	return nil
}

func listAgentKeys(ctx context.Context, db *sql.DB, principalID string) ([]AgentKey, error) {
	ctx, cancel := context.WithTimeout(ctx, agentKeyTimeout)
	defer cancel()
	rows, err := db.QueryContext(ctx, `SELECT `+agentKeyColumns+` FROM factory_agent_keys WHERE principal_id=$1 ORDER BY created_at_ms,id`, principalID)
	if err != nil {
		return nil, errAgentKeysUnavailable
	}
	defer rows.Close()
	keys := []AgentKey{}
	for rows.Next() {
		key, err := scanAgentKey(rows)
		if err != nil {
			return nil, errAgentKeysUnavailable
		}
		keys = append(keys, key)
	}
	if rows.Err() != nil {
		return nil, errAgentKeysUnavailable
	}
	return keys, nil
}

func readAgentKey(ctx context.Context, db *sql.DB, keyHash string) (AgentKey, error) {
	ctx, cancel := context.WithTimeout(ctx, agentKeyTimeout)
	defer cancel()
	key, err := scanAgentKey(db.QueryRowContext(ctx, `SELECT `+agentKeyColumns+` FROM factory_agent_keys WHERE key_hash=$1`, keyHash))
	if errors.Is(err, sql.ErrNoRows) {
		return AgentKey{}, ErrNotFound
	}
	if err != nil {
		return AgentKey{}, errAgentKeysUnavailable
	}
	return key, nil
}

func changeAgentKeys(ctx context.Context, db *sql.DB, query string, args ...any) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, agentKeyTimeout)
	defer cancel()
	result, err := db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, errAgentKeysUnavailable
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return 0, errAgentKeysUnavailable
	}
	return changed, nil
}

func useAgentKey(ctx context.Context, db *sql.DB, id string, at time.Time) error {
	_, err := changeAgentKeys(ctx, db, `UPDATE factory_agent_keys SET last_used_at_ms=$1 WHERE id=$2 AND last_used_at_ms<$1`, at.UnixMilli(), id)
	return err
}

func removeAgentKey(ctx context.Context, db *sql.DB, principalID, id string) error {
	changed, err := changeAgentKeys(ctx, db, `DELETE FROM factory_agent_keys WHERE principal_id=$1 AND id=$2`, principalID, id)
	if err == nil && changed == 0 {
		return ErrNotFound
	}
	return err
}

func removeAgentKeys(ctx context.Context, db *sql.DB, username string) error {
	if username == "" {
		return ErrInvalidInput
	}
	_, err := changeAgentKeys(ctx, db, `DELETE FROM factory_agent_keys WHERE username=$1`, username)
	return err
}

func (s *SQLiteStore) CreateAgentKey(ctx context.Context, key AgentKey) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return createAgentKey(ctx, s.db, key, false)
}

func (s *SQLiteStore) AgentKeys(ctx context.Context, principalID string) ([]AgentKey, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	return listAgentKeys(ctx, s.db, principalID)
}

func (s *SQLiteStore) AgentKey(ctx context.Context, keyHash string) (AgentKey, error) {
	if err := s.checkOpen(); err != nil {
		return AgentKey{}, err
	}
	return readAgentKey(ctx, s.db, keyHash)
}

func (s *SQLiteStore) UseAgentKey(ctx context.Context, id string, at time.Time) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return useAgentKey(ctx, s.db, id, at)
}

func (s *SQLiteStore) RemoveAgentKey(ctx context.Context, principalID, id string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return removeAgentKey(ctx, s.db, principalID, id)
}

func (s *SQLiteStore) RemoveAgentKeys(ctx context.Context, username string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return removeAgentKeys(ctx, s.db, username)
}

func (s *PostgresStore) CreateAgentKey(ctx context.Context, key AgentKey) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return createAgentKey(ctx, s.db, key, true)
}

func (s *PostgresStore) AgentKeys(ctx context.Context, principalID string) ([]AgentKey, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	return listAgentKeys(ctx, s.db, principalID)
}

func (s *PostgresStore) AgentKey(ctx context.Context, keyHash string) (AgentKey, error) {
	if err := s.checkOpen(); err != nil {
		return AgentKey{}, err
	}
	return readAgentKey(ctx, s.db, keyHash)
}

func (s *PostgresStore) UseAgentKey(ctx context.Context, id string, at time.Time) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return useAgentKey(ctx, s.db, id, at)
}

func (s *PostgresStore) RemoveAgentKey(ctx context.Context, principalID, id string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return removeAgentKey(ctx, s.db, principalID, id)
}

func (s *PostgresStore) RemoveAgentKeys(ctx context.Context, username string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return removeAgentKeys(ctx, s.db, username)
}
