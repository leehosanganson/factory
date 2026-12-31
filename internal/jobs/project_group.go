package restjobs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxProjectGroupNameRunes is the most characters the name of a project may have.
const MaxProjectGroupNameRunes = 80

// ProjectPictures are the pictures a project can have. The dashboard draws them.
var ProjectPictures = []string{"house", "shop", "bread", "pot", "plant", "paw", "book", "camera", "music", "brush", "tool", "laptop", "case", "chart", "rocket", "globe", "plane"}

// ErrProjectGroupsUnsupported means this store cannot keep projects that hold several folders.
var ErrProjectGroupsUnsupported = errors.New("projects that hold folders need SQLite or PostgreSQL storage")

var errProjectGroupsUnavailable = errors.New("projects are unavailable")

// ProjectGroup is a project: a name for several folders. A folder is a notebook or a code project, named by its alias,
// and has at most one project. The store does not decide who may see a project; the API layer does.
type ProjectGroup struct {
	ID       string
	Name     string
	Picture  string // Picture is one of ProjectPictures, or empty.
	Revision int64  // Revision goes up with every change of the name, the picture or the main folder.
	// CreatedBy is empty once the maker may no longer manage the project, and then only the admin does.
	CreatedBy string
	// Main is the folder whose people may see the project. It is empty when there is none, and is also in Folders.
	Main    string
	Folders []string // Folders are sorted.
}

// ProjectGroupStore keeps projects. Its methods return everything there is, also what nobody may be shown, together
// with the project access of the same moment, so a caller never decides with an older one.
type ProjectGroupStore interface {
	StoredProjectGroups(ctx context.Context) (ProjectAccessState, []ProjectGroup, error)
	// StoredCanvas also returns one canvas. A canvas nobody has is empty.
	StoredCanvas(ctx context.Context, home CanvasHome) (ProjectAccessState, []ProjectGroup, Canvas, error)
	// ChangeProjectGroups runs change in one transaction, while no other change of a project or of its access can
	// run. An error from change is returned as it is, and nothing is stored. change must not use the store.
	ChangeProjectGroups(ctx context.Context, actor string, change func(context.Context, *ProjectGroupTx) error) error
}

var (
	_ ProjectGroupStore = (*LocalManager)(nil)
	_ ProjectGroupStore = (*SQLiteStore)(nil)
	_ ProjectGroupStore = (*PostgresStore)(nil)
)

// ParseProjectGroupName trims a name and refuses one that is empty, too long or has control characters.
func ParseProjectGroupName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if count := utf8.RuneCountInString(name); !utf8.ValidString(name) || count < 1 || count > MaxProjectGroupNameRunes || strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrInvalidInput
	}
	return name, nil
}

// CheckProjectPicture refuses a picture Factory does not draw. An empty one means none.
func CheckProjectPicture(picture string) error {
	if picture != "" && !slices.Contains(ProjectPictures, picture) {
		return ErrInvalidInput
	}
	return nil
}

// StoredProjectGroups is refused: a restart would forget the projects while their folders stay on disk.
func (m *LocalManager) StoredProjectGroups(context.Context) (ProjectAccessState, []ProjectGroup, error) {
	return ProjectAccessState{}, nil, ErrProjectGroupsUnsupported
}

func (m *LocalManager) ChangeProjectGroups(context.Context, string, func(context.Context, *ProjectGroupTx) error) error {
	return ErrProjectGroupsUnsupported
}

func (s *SQLiteStore) StoredProjectGroups(ctx context.Context) (ProjectAccessState, []ProjectGroup, error) {
	if err := s.checkOpen(); err != nil {
		return ProjectAccessState{}, nil, err
	}
	// Every read of a SQLite transaction is from the same moment.
	return readStoredProjectGroups(ctx, s.db, &sql.TxOptions{ReadOnly: true}, nil)
}

func (s *SQLiteStore) ChangeProjectGroups(ctx context.Context, actor string, change func(context.Context, *ProjectGroupTx) error) error {
	if err := s.checkAccepting(); err != nil {
		return err
	}
	return changeProjectGroups(ctx, s.db, sqliteProjectSQL, "", actor, change)
}

func (s *PostgresStore) StoredProjectGroups(ctx context.Context) (ProjectAccessState, []ProjectGroup, error) {
	if err := s.checkOpen(); err != nil {
		return ProjectAccessState{}, nil, err
	}
	return readStoredProjectGroups(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, nil)
}

func (s *PostgresStore) ChangeProjectGroups(ctx context.Context, actor string, change func(context.Context, *ProjectGroupTx) error) error {
	if err := s.checkAccepting(); err != nil {
		return err
	}
	return changeProjectGroups(ctx, s.db, postgresProjectSQL, lockProjectAccess, actor, change)
}

// readStoredProjectGroups reads the projects with their access. also reads more of the same moment, unless it is nil.
func readStoredProjectGroups(ctx context.Context, db *sql.DB, options *sql.TxOptions, also func(context.Context, *sql.Tx) error) (ProjectAccessState, []ProjectGroup, error) {
	ctx, cancel := context.WithTimeout(ctx, projectAccessTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, options)
	if err != nil {
		return ProjectAccessState{}, nil, errProjectGroupsUnavailable
	}
	defer tx.Rollback()
	access, err := readProjectAccess(ctx, tx)
	if err != nil {
		return ProjectAccessState{}, nil, err
	}
	groups, err := readProjectGroups(ctx, tx)
	if err != nil {
		return ProjectAccessState{}, nil, err
	}
	if also != nil {
		if err := also(ctx, tx); err != nil {
			return ProjectAccessState{}, nil, err
		}
	}
	return access, groups, nil
}

func changeProjectGroups(ctx context.Context, db *sql.DB, project projectSQL, lock, actor string, change func(context.Context, *ProjectGroupTx) error) error {
	actor, err := normalizeProjectPerson(actor)
	if err != nil {
		return err
	}
	return changeProjectAccess(ctx, db, lock, func(ctx context.Context, tx *sql.Tx) error {
		access, err := readProjectAccess(ctx, tx)
		if err != nil {
			return err
		}
		return change(ctx, &ProjectGroupTx{tx: tx, project: project, access: access, actor: actor})
	})
}

func readProjectGroups(ctx context.Context, db replyReader) ([]ProjectGroup, error) {
	rows, err := db.QueryContext(ctx, `SELECT g.id,g.name,g.picture,g.revision,g.created_by,f.alias,f.main
		FROM factory_project_groups g LEFT JOIN factory_project_group_folders f ON f.group_id=g.id ORDER BY g.id`)
	if err != nil {
		return nil, errProjectGroupsUnavailable
	}
	defer rows.Close()
	var groups []ProjectGroup
	for rows.Next() {
		var row ProjectGroup
		var alias sql.NullString
		var main sql.NullBool
		if err := rows.Scan(&row.ID, &row.Name, &row.Picture, &row.Revision, &row.CreatedBy, &alias, &main); err != nil {
			return nil, errProjectGroupsUnavailable
		}
		if len(groups) == 0 || groups[len(groups)-1].ID != row.ID {
			groups = append(groups, row)
		}
		group := &groups[len(groups)-1]
		if alias.Valid {
			group.Folders = append(group.Folders, alias.String)
		}
		if main.Bool {
			group.Main = alias.String
		}
	}
	if err := rows.Err(); err != nil {
		return nil, errProjectGroupsUnavailable
	}
	for _, group := range groups {
		// The database may sort in another order than Go.
		slices.Sort(group.Folders)
	}
	return groups, nil
}

// ProjectGroupTx changes projects inside ChangeProjectGroups. It checks no permission.
type ProjectGroupTx struct {
	tx      *sql.Tx
	project projectSQL
	access  ProjectAccessState
	actor   string
}

// Access is who may open each folder. It stays true until the change is stored.
func (t *ProjectGroupTx) Access() ProjectAccessState { return t.access }

// StoredProjectGroups returns every project, with the changes made so far.
func (t *ProjectGroupTx) StoredProjectGroups(ctx context.Context) ([]ProjectGroup, error) {
	return readProjectGroups(ctx, t.tx)
}

// Create stores a project without folders and returns its ID.
func (t *ProjectGroupTx) Create(ctx context.Context, name, picture string) (string, error) {
	name, err := parseProjectLabel(name, picture)
	if err != nil {
		return "", err
	}
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", errProjectGroupsUnavailable
	}
	id, now := hex.EncodeToString(value[:]), projectGroupTime()
	return id, t.write(ctx, `INSERT INTO factory_project_groups(id,name,picture,created_by,created_at,changed_by,changed_at) VALUES($1,$2,$3,$4,$5,$4,$5)`, id, name, picture, t.actor, now)
}

func parseProjectLabel(name, picture string) (string, error) {
	if err := CheckProjectPicture(picture); err != nil {
		return "", err
	}
	return ParseProjectGroupName(name)
}

// Relabel gives a project a name, a picture and a new revision.
func (t *ProjectGroupTx) Relabel(ctx context.Context, id, name, picture string) error {
	name, err := parseProjectLabel(name, picture)
	if err != nil {
		return err
	}
	return t.write(ctx, `UPDATE factory_project_groups SET name=$2,picture=$3,revision=revision+1,changed_by=$4,changed_at=$5 WHERE id=$1`, id, name, picture, t.actor, projectGroupTime())
}

// Delete removes a project and its canvas. Its folders stand alone again.
func (t *ProjectGroupTx) Delete(ctx context.Context, id string) error {
	if t.project == postgresProjectSQL {
		if _, err := t.tx.ExecContext(ctx, `DELETE FROM factory_note_snapshots WHERE notebook IN (SELECT alias FROM factory_project_group_folders WHERE group_id=$1)`, id); err != nil {
			return err
		}
	}
	if err := clearCanvasTx(ctx, t.tx, ProjectCanvas(id)); err != nil {
		return err
	}
	return t.write(ctx, `DELETE FROM factory_project_groups WHERE id=$1`, id)
}

// PlaceFolder moves a folder out of the project it is in, if any, and into another. An empty id leaves it alone.
func (t *ProjectGroupTx) PlaceFolder(ctx context.Context, alias, id string, main bool) error {
	if !validText(alias, 1, maxAliasBytes, false) {
		return ErrInvalidInput
	}
	if err := leaveProjectGroupTx(ctx, t.tx, t.access, alias); err != nil || id == "" {
		return err
	}
	return t.write(ctx, `INSERT INTO factory_project_group_folders(alias,group_id,main,added_by,added_at) VALUES($1,$2,$3,$4,$5)`, alias, id, main, t.actor, projectGroupTime())
}

// ChooseMain makes one folder of a project its main folder, in place of the one before. The project gets a new revision,
// so a page that has not seen this choice cannot put an older one over it.
func (t *ProjectGroupTx) ChooseMain(ctx context.Context, id, alias string) error {
	if err := t.write(ctx, `UPDATE factory_project_group_folders SET main=$2 WHERE group_id=$1`, id, false); err != nil {
		return err
	}
	if err := t.write(ctx, `UPDATE factory_project_group_folders SET main=$3 WHERE group_id=$1 AND alias=$2`, id, alias, true); err != nil {
		return err
	}
	return t.write(ctx, `UPDATE factory_project_groups SET revision=revision+1,changed_by=$2,changed_at=$3 WHERE id=$1`, id, t.actor, projectGroupTime())
}

func (t *ProjectGroupTx) write(ctx context.Context, statement string, args ...any) error {
	if _, err := t.tx.ExecContext(ctx, statement, args...); err != nil {
		return errProjectGroupsUnavailable
	}
	return nil
}

func projectGroupTime() string { return time.Now().UTC().Format(time.RFC3339Nano) }

// leaveProjectGroupTx takes a folder out of its project, and its cards off that canvas. A project without a main folder
// is seen by its maker. So when the main folder leaves and the maker cannot open it, the project loses its maker too: the
// name may have changed since they last saw it. A main folder that leaves gives the project a new revision; any other one
// does not, because the number would tell of folders a person cannot open.
func leaveProjectGroupTx(ctx context.Context, tx *sql.Tx, access ProjectAccessState, alias string) error {
	var id, maker string
	var main bool
	err := tx.QueryRowContext(ctx, `SELECT g.id,g.created_by,f.main FROM factory_project_group_folders f JOIN factory_project_groups g ON g.id=f.group_id WHERE f.alias=$1`, alias).Scan(&id, &maker, &main)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return errProjectGroupsUnavailable
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_project_group_folders WHERE alias=$1`, alias); err != nil {
		return errProjectGroupsUnavailable
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_canvas_places WHERE home=$1 AND folder=$2`, string(ProjectCanvas(id)), alias); err != nil {
		return errProjectGroupsUnavailable
	}
	if !main {
		return nil
	}
	if !access.CanOpen(alias, maker) {
		maker = ""
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_project_groups SET created_by=$2,revision=revision+1 WHERE id=$1`, id, maker); err != nil {
		return errProjectGroupsUnavailable
	}
	return nil
}
