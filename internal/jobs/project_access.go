package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

var (
	// ErrProjectAccessConflict means the project's access changed after the person saw it. Nothing was written.
	ErrProjectAccessConflict = errors.New("project access changed since it was read")
	// ErrProjectAccessUnsupported means this store cannot limit projects.
	ErrProjectAccessUnsupported = errors.New("limiting a project needs SQLite or PostgreSQL storage")
)

var errProjectAccessUnavailable = errors.New("project access is unavailable")

const projectAccessTimeout = 5 * time.Second

// ProjectAccess says who may open one project. Members holds person IDs, sorted, and is empty for an
// open project. The store does not know roles: the admin is never kept as a member, and the caller
// always lets the admin in.
type ProjectAccess struct {
	Alias     string
	Limited   bool
	Members   []string
	Revision  int64
	ChangedBy string
	ChangedAt time.Time
}

// ProjectAccessState is the access of every project, read in one call. Its zero value closes every
// project, so an ignored read error never opens one.
type ProjectAccessState struct {
	// AllOpen is true until the first project is limited.
	AllOpen bool
	// Projects is keyed by alias. Once AllOpen is false, a project missing here is closed.
	Projects map[string]ProjectAccess
}

// CanOpen reports whether a person who is not the admin may open a project.
func (s ProjectAccessState) CanOpen(alias, personID string) bool {
	if s.AllOpen {
		return true
	}
	access, ok := s.Projects[alias]
	return ok && (!access.Limited || slices.Contains(access.Members, personID))
}

// ProjectAccessChange replaces the access of one project.
type ProjectAccessChange struct {
	Alias   string
	Limited bool
	// Members are the only people let in while the project is limited, besides the admin. An open project has none.
	Members []string
	// Revision is the one the person saw, or 0 when the state they saw had no entry for the project.
	Revision int64
	// KnownAliases are all projects the caller knows. The first limit keeps them open, with those named
	// by stored work.
	KnownAliases []string
	ChangedBy    string
}

// ProjectAccessStore persists who may open each project. Permission checks happen in the API layer.
type ProjectAccessStore interface {
	// ProjectAccess returns an error, never an open state, when access cannot be read.
	ProjectAccess(ctx context.Context) (ProjectAccessState, error)
	// SetProjectAccess returns ErrProjectAccessConflict when change.Revision is out of date. Opening a
	// project before any is limited changes nothing.
	SetProjectAccess(ctx context.Context, change ProjectAccessChange) (ProjectAccess, error)
	// RemoveProjectAccess is for a project removed from Factory. A project that later reuses the alias
	// does not start open: a limited project keeps its access, and an open one loses its row.
	RemoveProjectAccess(ctx context.Context, alias, actor string) error
}

var (
	_ ProjectAccessStore = (*LocalManager)(nil)
	_ ProjectAccessStore = (*SQLiteStore)(nil)
	_ ProjectAccessStore = (*PostgresStore)(nil)
)

func normalizeProjectAccessChange(change ProjectAccessChange) (ProjectAccessChange, error) {
	if change.Revision < 0 || !change.Limited && len(change.Members) > 0 {
		return ProjectAccessChange{}, ErrInvalidInput
	}
	for _, alias := range append([]string{change.Alias}, change.KnownAliases...) {
		if !validText(alias, 1, maxAliasBytes, false) {
			return ProjectAccessChange{}, ErrInvalidInput
		}
	}
	var err error
	if change.ChangedBy, err = normalizeProjectPerson(change.ChangedBy); err != nil {
		return ProjectAccessChange{}, err
	}
	members := make([]string, 0, len(change.Members))
	for _, member := range change.Members {
		if member, err = normalizeProjectPerson(member); err != nil {
			return ProjectAccessChange{}, err
		}
		members = append(members, member)
	}
	slices.Sort(members)
	change.Members = slices.Compact(members)
	return change, nil
}

func normalizeProjectPerson(id string) (string, error) {
	id, err := normalizePrincipalID(id)
	if err != nil || id == legacySharedPrincipalID {
		return "", ErrInvalidInput
	}
	return id, nil
}

// ProjectAccess always finds every project open, because the memory store cannot limit one.
func (m *LocalManager) ProjectAccess(context.Context) (ProjectAccessState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ProjectAccessState{}, ErrManagerClosed
	}
	return ProjectAccessState{AllOpen: true}, nil
}

// SetProjectAccess is refused: a restart would forget the members while the projects stay on disk.
func (m *LocalManager) SetProjectAccess(context.Context, ProjectAccessChange) (ProjectAccess, error) {
	return ProjectAccess{}, ErrProjectAccessUnsupported
}

// RemoveProjectAccess has nothing to remove.
func (m *LocalManager) RemoveProjectAccess(context.Context, string, string) error {
	return nil
}

func (s *SQLiteStore) ProjectAccess(ctx context.Context) (ProjectAccessState, error) {
	if err := s.checkOpen(); err != nil {
		return ProjectAccessState{}, err
	}
	return readProjectAccess(ctx, s.db)
}

func (s *SQLiteStore) SetProjectAccess(ctx context.Context, change ProjectAccessChange) (ProjectAccess, error) {
	change, err := normalizeProjectAccessChange(change)
	if err != nil {
		return ProjectAccess{}, err
	}
	if err := s.checkAccepting(); err != nil {
		return ProjectAccess{}, err
	}
	var saved ProjectAccess
	// SQLite transactions take the write lock when they begin, so changes run one at a time.
	err = changeProjectAccess(ctx, s.db, "", func(ctx context.Context, tx *sql.Tx) error {
		saved, err = setProjectAccessTx(ctx, tx, change, `json_extract(request_json,'$.repository')`)
		return err
	})
	if err != nil {
		return ProjectAccess{}, err
	}
	return saved, nil
}

func (s *SQLiteStore) RemoveProjectAccess(ctx context.Context, alias, actor string) error {
	actor, err := normalizeProjectPerson(actor)
	if err != nil {
		return err
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	return changeProjectAccess(ctx, s.db, "", func(ctx context.Context, tx *sql.Tx) error {
		return removeProjectAccessTx(ctx, tx, alias, actor)
	})
}

// lockProjectAccess makes Controllers sharing the database change access one at a time. Readers do not wait.
const lockProjectAccess = `SELECT pg_advisory_xact_lock(hashtextextended('factory_project_access', 0))`

func (s *PostgresStore) ProjectAccess(ctx context.Context) (ProjectAccessState, error) {
	if err := s.checkOpen(); err != nil {
		return ProjectAccessState{}, err
	}
	return readProjectAccess(ctx, s.db)
}

func (s *PostgresStore) SetProjectAccess(ctx context.Context, change ProjectAccessChange) (ProjectAccess, error) {
	change, err := normalizeProjectAccessChange(change)
	if err != nil {
		return ProjectAccess{}, err
	}
	if err := s.checkAccepting(); err != nil {
		return ProjectAccess{}, err
	}
	var saved ProjectAccess
	err = changeProjectAccess(ctx, s.db, lockProjectAccess, func(ctx context.Context, tx *sql.Tx) error {
		saved, err = setProjectAccessTx(ctx, tx, change, `request_json::jsonb->>'repository'`)
		return err
	})
	if err != nil {
		return ProjectAccess{}, err
	}
	return saved, nil
}

func (s *PostgresStore) RemoveProjectAccess(ctx context.Context, alias, actor string) error {
	actor, err := normalizeProjectPerson(actor)
	if err != nil {
		return err
	}
	if err := s.checkAccepting(); err != nil {
		return err
	}
	return changeProjectAccess(ctx, s.db, lockProjectAccess, func(ctx context.Context, tx *sql.Tx) error {
		return removeProjectAccessTx(ctx, tx, alias, actor)
	})
}

// changeProjectAccess runs change in one transaction, after lock when the database needs one.
func changeProjectAccess(ctx context.Context, db *sql.DB, lock string, change func(context.Context, *sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, projectAccessTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errProjectAccessUnavailable
	}
	defer tx.Rollback()
	if lock != "" {
		if _, err := tx.ExecContext(ctx, lock); err != nil {
			return errProjectAccessUnavailable
		}
	}
	if err := change(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return errProjectAccessUnavailable
	}
	return nil
}

// readProjectAccess uses one statement, so the projects and members are from the same moment.
func readProjectAccess(ctx context.Context, db *sql.DB) (ProjectAccessState, error) {
	ctx, cancel := context.WithTimeout(ctx, projectAccessTimeout)
	defer cancel()
	rows, err := db.QueryContext(ctx, `SELECT a.alias,a.limited,a.revision,a.changed_by,a.changed_at,m.person_id
		FROM factory_project_access a LEFT JOIN factory_project_members m ON m.alias=a.alias ORDER BY a.alias,m.person_id`)
	if err != nil {
		return ProjectAccessState{}, errProjectAccessUnavailable
	}
	defer rows.Close()
	projects := map[string]ProjectAccess{}
	for rows.Next() {
		var row ProjectAccess
		var changedAt string
		var member sql.NullString
		if err := rows.Scan(&row.Alias, &row.Limited, &row.Revision, &row.ChangedBy, &changedAt, &member); err != nil {
			return ProjectAccessState{}, errProjectAccessUnavailable
		}
		access, seen := projects[row.Alias]
		if !seen {
			access = row
			if access.ChangedAt, err = time.Parse(time.RFC3339Nano, changedAt); err != nil {
				return ProjectAccessState{}, errProjectAccessUnavailable
			}
			access.ChangedAt = access.ChangedAt.UTC()
		}
		if member.Valid {
			access.Members = append(access.Members, member.String)
		}
		projects[row.Alias] = access
	}
	if err := rows.Err(); err != nil {
		return ProjectAccessState{}, errProjectAccessUnavailable
	}
	for alias, access := range projects {
		// The database may sort in another order than Go.
		slices.Sort(access.Members)
		projects[alias] = access
	}
	return ProjectAccessState{AllOpen: len(projects) == 0, Projects: projects}, nil
}

// setProjectAccessTx runs while no other change can. jobAlias is the SQL that reads a Job's project.
func setProjectAccessTx(ctx context.Context, tx *sql.Tx, change ProjectAccessChange, jobAlias string) (ProjectAccess, error) {
	var started bool
	var revision int64
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_project_access),COALESCE((SELECT revision FROM factory_project_access WHERE alias=$1),0)`, change.Alias).Scan(&started, &revision); err != nil {
		return ProjectAccess{}, errProjectAccessUnavailable
	}
	if revision != change.Revision {
		return ProjectAccess{}, ErrProjectAccessConflict
	}
	if !started && !change.Limited {
		// A single open row would close every other project.
		return ProjectAccess{Alias: change.Alias}, nil
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	changedAt := now.Format(time.RFC3339Nano)
	if !started {
		aliases, err := storedProjectAliases(ctx, tx, jobAlias)
		if err != nil {
			return ProjectAccess{}, err
		}
		for _, alias := range append(aliases, change.KnownAliases...) {
			if alias == change.Alias {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO factory_project_access(alias,limited,revision,changed_by,changed_at) VALUES($1,$2,1,$3,$4) ON CONFLICT(alias) DO NOTHING`, alias, false, change.ChangedBy, changedAt); err != nil {
				return ProjectAccess{}, errProjectAccessUnavailable
			}
		}
	}
	revision++
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_project_access(alias,limited,revision,changed_by,changed_at) VALUES($1,$2,$3,$4,$5)
		ON CONFLICT(alias) DO UPDATE SET limited=excluded.limited,revision=excluded.revision,changed_by=excluded.changed_by,changed_at=excluded.changed_at`, change.Alias, change.Limited, revision, change.ChangedBy, changedAt); err != nil {
		return ProjectAccess{}, errProjectAccessUnavailable
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_project_members WHERE alias=$1`, change.Alias); err != nil {
		return ProjectAccess{}, errProjectAccessUnavailable
	}
	for _, member := range change.Members {
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_project_members(alias,person_id) VALUES($1,$2)`, change.Alias, member); err != nil {
			return ProjectAccess{}, errProjectAccessUnavailable
		}
	}
	return ProjectAccess{Alias: change.Alias, Limited: change.Limited, Members: change.Members, Revision: revision, ChangedBy: change.ChangedBy, ChangedAt: now}, nil
}

// storedProjectAliases lists every project named by stored work, including ones that are offline now.
func storedProjectAliases(ctx context.Context, tx *sql.Tx, jobAlias string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT alias FROM (
		SELECT repository AS alias FROM factory_threads
		UNION SELECT `+jobAlias+` FROM factory_jobs
		UNION SELECT project FROM factory_goals
		UNION SELECT project FROM factory_request_templates
		UNION SELECT repository FROM factory_schedules) stored WHERE alias<>''`)
	if err != nil {
		return nil, errProjectAccessUnavailable
	}
	defer rows.Close()
	var aliases []string
	for rows.Next() {
		var alias string
		if err := rows.Scan(&alias); err != nil {
			return nil, errProjectAccessUnavailable
		}
		aliases = append(aliases, alias)
	}
	if err := rows.Err(); err != nil {
		return nil, errProjectAccessUnavailable
	}
	return aliases, nil
}

func removeProjectAccessTx(ctx context.Context, tx *sql.Tx, alias, actor string) error {
	var limited bool
	var projects int
	err := tx.QueryRowContext(ctx, `SELECT limited,(SELECT COUNT(*) FROM factory_project_access) FROM factory_project_access WHERE alias=$1`, alias).Scan(&limited, &projects)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return errProjectAccessUnavailable
	}
	if limited {
		return nil
	}
	if projects == 1 {
		// An empty table would open every project again, so the last row stays, closed to all but the admin.
		_, err = tx.ExecContext(ctx, `UPDATE factory_project_access SET limited=$1,revision=revision+1,changed_by=$2,changed_at=$3 WHERE alias=$4`, true, actor, time.Now().UTC().Format(time.RFC3339Nano), alias)
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM factory_project_access WHERE alias=$1`, alias)
	}
	if err != nil {
		return errProjectAccessUnavailable
	}
	return nil
}
