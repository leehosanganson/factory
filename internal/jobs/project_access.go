package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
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

// Limited reports whether one of the projects is not open to everyone. Work that names no project is open.
func (s ProjectAccessState) Limited(aliases ...string) bool {
	return slices.ContainsFunc(aliases, func(alias string) bool {
		access, known := s.Projects[alias]
		return alias != "" && !s.AllOpen && (!known || access.Limited)
	})
}

// OpenToAllOf reports whether everyone who may open folder may also open notebook, so a run in folder may use what the
// notebook says: all of them can read its answer. The admin opens everything and is no member, so does not count.
func (s ProjectAccessState) OpenToAllOf(notebook, folder string) bool {
	if s.AllOpen {
		return true
	}
	access, known := s.Projects[notebook]
	if !known || !access.Limited {
		return known
	}
	readers, known := s.Projects[folder]
	return known && readers.Limited && !slices.ContainsFunc(readers.Members, func(personID string) bool {
		return !slices.Contains(access.Members, personID)
	})
}

// OpenProjects are the projects a list may show. Its zero value shows nothing.
type OpenProjects struct {
	// All is true when nothing is left out, and Aliases is then unused.
	All     bool
	Aliases []string
}

// OpenTo returns the projects a person who is not the admin may open. Its empty alias keeps work that names no project.
func (s ProjectAccessState) OpenTo(personID string) OpenProjects {
	if s.AllOpen {
		return OpenProjects{All: true}
	}
	open := OpenProjects{Aliases: []string{""}}
	for alias := range s.Projects {
		if s.CanOpen(alias, personID) {
			open.Aliases = append(open.Aliases, alias)
		}
	}
	return open
}

func (o OpenProjects) has(alias string) bool {
	return o.All || slices.Contains(o.Aliases, alias)
}

// param is the list parameter projectSQL reads.
func (o OpenProjects) param() (string, error) {
	encoded, err := json.Marshal(append([]string{}, o.Aliases...)) // Never null, which PostgreSQL cannot list.
	if err != nil {
		return "", ErrInvalidInput
	}
	return string(encoded), nil
}

// projectSQL is how one database reads the project of a run, and the projects of an OpenProjects parameter.
// run and list are formats that take a factory_jobs table name and a placeholder. newID is a new random ID in each row.
type projectSQL struct{ run, list, newID string }

var (
	sqliteProjectSQL   = projectSQL{run: `json_extract(%s.request_json,'$.repository')`, list: `(SELECT value FROM json_each(%s))`, newID: `lower(hex(randomblob(16)))`}
	postgresProjectSQL = projectSQL{run: `(%s.request_json::jsonb)->>'repository'`, list: `(SELECT jsonb_array_elements_text(%s::jsonb))`, newID: `gen_random_uuid()::text`}
)

func (p projectSQL) runProject(table string) string { return fmt.Sprintf(p.run, table) }

// runsOpen is true when every run of the Thread names an open project. thread is an ID expression, NULL for none.
func (p projectSQL) runsOpen(thread, placeholder string) string {
	return `NOT EXISTS (SELECT 1 FROM factory_thread_jobs run JOIN factory_jobs named ON named.id=run.job_id WHERE run.thread_id=` + thread +
		` AND ` + p.runProject("named") + ` NOT IN ` + fmt.Sprintf(p.list, placeholder) + `)`
}

// threadOpen is true for a factory_threads row t whose own project and runs are all open. A ticket that started with a run
// has the project of that run.
func (p projectSQL) threadOpen(placeholder string) string {
	return `COALESCE(NULLIF(t.repository,''),(SELECT ` + p.runProject("started") + ` FROM factory_jobs started WHERE started.id=t.initial_job_id),'') IN ` +
		fmt.Sprintf(p.list, placeholder) + ` AND ` + p.runsOpen("t.id", placeholder)
}

// threadIn is true for a factory_threads row t, with its first run j, that belongs to one of the projects. It returns args
// with those it added.
func (p projectSQL) threadIn(projects map[string]struct{}, args []any) (string, []any) {
	if len(projects) == 0 {
		return `1=0`, args
	}
	marks := make([]string, 0, len(projects))
	for alias := range projects {
		args = append(args, alias)
		marks = append(marks, "$"+fmt.Sprint(len(args)))
	}
	return `COALESCE(` + p.runProject("j") + `,NULLIF(t.repository,'')) IN (` + strings.Join(marks, ",") + `)`, args
}

// jobOpen is true for a factory_jobs row j whose project is open, and those of its Thread's other runs.
func (p projectSQL) jobOpen(placeholder string) string {
	return `COALESCE(` + p.runProject("j") + `,'') IN ` + fmt.Sprintf(p.list, placeholder) +
		` AND ` + p.runsOpen("(SELECT thread_id FROM factory_thread_jobs WHERE job_id=j.id)", placeholder)
}

// scheduleRunOpen is true for a row of scheduleRunsQuery whose run j and ticket t are open. Each can be NULL. An
// earlier run can name another project than its schedule does now.
func (p projectSQL) scheduleRunOpen(placeholder string) string {
	return `(j.id IS NULL OR ` + p.jobOpen(placeholder) + `) AND (t.id IS NULL OR ` + p.threadOpen(placeholder) + `)`
}

// projectAdmin is what a store needs from the server to ask who may open a project while no one makes a request.
// The memory store cannot limit a project. It only asks whether a person may still start work.
type projectAdmin struct {
	people atomic.Pointer[ProjectPeople]
}

// ProjectPeople is what the server knows about people and the store does not. Both run inside a transaction, so they
// must not use the store.
type ProjectPeople struct {
	IsAdmin func(personID string) bool
	// IsEnabled is false for someone who was removed or switched off. A limited project still lists them as a member.
	IsEnabled func(personID string) bool
}

// SetProjectPeople tells the store who the admin is and who still has an account.
func (p *projectAdmin) SetProjectPeople(people ProjectPeople) { p.people.Store(&people) }

// mayStart reports whether a person can still start work they asked for earlier. A nil receiver knows nobody, so it
// turns nobody away for their account and lets nobody in as the admin.
func (p *ProjectPeople) mayStart(personID, submitter, owner string) bool {
	admin := p != nil && p.IsAdmin(personID)
	return (p == nil || admin || p.IsEnabled(personID)) && threadOwnerMayChange(personID, admin, submitter, owner)
}

// projectRule is who may open which project, as of one read.
type projectRule struct {
	access ProjectAccessState
	people *ProjectPeople // nil where the server did not say, and then nobody is the admin.
}

// readProjectRule reads the rule for one piece of background work, in the transaction that does it. The work goes ahead
// only for the people it lets in, and an error means trying again later.
func (p *projectAdmin) readProjectRule(ctx context.Context, tx *sql.Tx) (projectRule, error) {
	access, err := readProjectAccess(ctx, tx)
	if err != nil {
		return projectRule{}, err
	}
	return projectRule{access: access, people: p.people.Load()}, nil
}

// mayOpen reports whether a person may open every one of the projects.
func (r projectRule) mayOpen(personID string, aliases ...string) bool {
	if !r.access.Limited(aliases...) || r.people != nil && r.people.IsAdmin(personID) {
		return true
	}
	closed := func(alias string) bool { return alias != "" && !r.access.CanOpen(alias, personID) }
	return !slices.ContainsFunc(aliases, closed) && (r.people == nil || r.people.IsEnabled(personID))
}

// threadReader returns who may open a Thread at this moment: its own project and those of all its Jobs.
func (p *projectAdmin) threadReader(ctx context.Context, tx *sql.Tx, threadID string, postgres bool) (projectRule, func(personID string) bool, error) {
	rule, err := p.readProjectRule(ctx, tx)
	if err != nil || rule.access.AllOpen {
		return rule, func(string) bool { return err == nil }, err
	}
	aliases, err := threadProjects(ctx, tx, threadID, postgres)
	return rule, func(personID string) bool { return err == nil && rule.mayOpen(personID, aliases...) }, err
}

// threadProjects are the projects a person needs for a Thread: its own and those of all its Jobs. One can be empty.
func threadProjects(ctx context.Context, tx *sql.Tx, threadID string, postgres bool) ([]string, error) {
	project := sqliteProjectSQL
	if postgres {
		project = postgresProjectSQL
	}
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(repository,'') FROM factory_threads WHERE id=$1
		UNION SELECT COALESCE(`+project.runProject("j")+`,'') FROM factory_thread_jobs m JOIN factory_jobs j ON j.id=m.job_id WHERE m.thread_id=$1`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var aliases []string
	for rows.Next() {
		var alias string
		if err := rows.Scan(&alias); err != nil {
			return nil, err
		}
		aliases = append(aliases, alias)
	}
	return aliases, rows.Err()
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
	// RemoveProjectAccess is for a project removed from Factory. It closes the project to all but the
	// admin, so another project that later reuses the alias is not open to the people of the old one.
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

// lockProjectAccess makes Controllers sharing the database change access one at a time. Readers do not wait, except the
// release of a waiting start. The order of locks is always admission, ticket row, access. A change of access takes none
// of the others, so nothing can wait in a circle. A SQLite writer holds the whole database instead.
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
		if _, err := tx.ExecContext(ctx, invalidateCopies, alias, nil); err != nil {
			return err
		}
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
func readProjectAccess(ctx context.Context, db replyReader) (ProjectAccessState, error) {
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
		UNION SELECT project FROM factory_events
		UNION SELECT project FROM factory_request_templates
		UNION SELECT repository FROM factory_schedules
		UNION SELECT notebook FROM factory_live_pages
		UNION SELECT notebook FROM factory_live_delegations
		UNION SELECT notebook FROM factory_live_page_comments
		UNION SELECT alias FROM factory_project_check_presets
		UNION SELECT alias FROM factory_project_group_folders) stored WHERE alias<>''`)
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

// removeProjectAccessTx keeps the row, so its revision never starts again and an old page cannot overwrite a newer choice.
// It also takes the alias out of its project and forgets its canvas, so a new folder of that name does not appear there
// and does not show the pages of the old one.
func removeProjectAccessTx(ctx context.Context, tx *sql.Tx, alias, actor string) error {
	access, err := readProjectAccess(ctx, tx) // Before the members go: who could open the folder decides who keeps the project.
	if err != nil {
		return err
	}
	if err := leaveProjectGroupTx(ctx, tx, access, alias); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE factory_returned_files SET deleted=1 WHERE project=$1", alias); err != nil {
		return errProjectAccessUnavailable
	}
	if err := clearCanvasTx(ctx, tx, FolderCanvas(alias)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_project_members WHERE alias=$1`, alias); err != nil {
		return errProjectAccessUnavailable
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_project_access SET limited=$1,revision=revision+1,changed_by=$2,changed_at=$3 WHERE alias=$4`, true, actor, time.Now().UTC().Format(time.RFC3339Nano), alias); err != nil {
		return errProjectAccessUnavailable
	}
	return nil
}
