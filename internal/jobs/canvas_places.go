package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	// MaxCanvasChange is the most cards one change may name.
	MaxCanvasChange = 2000
	// MaxCanvasCoordinate is how far from the middle of a canvas a card may stand, each way.
	MaxCanvasCoordinate = 1_000_000

	maxCanvasItemBytes = 512
	// maxCanvasFolderPlaces is the most places kept for one folder on one canvas. It counts one folder only, so it tells
	// nothing about the others. It leaves out requests, which not everyone who opens the folder can read. A request has
	// one place at most, so they need no limit.
	maxCanvasFolderPlaces = 5000
)

var canvasItemPrefixes = []string{"page:", "picture:", canvasRequestPrefix}

// CanvasHome names a canvas. A project has one, and so has a folder that stands alone.
type CanvasHome string

func ProjectCanvas(id string) CanvasHome   { return CanvasHome("project:" + id) }
func FolderCanvas(alias string) CanvasHome { return CanvasHome("folder:" + alias) }

// CanvasPlace is where a card stands: its top left corner.
type CanvasPlace struct {
	Folder string `json:"folder"`
	// Item is a page, picture or request of the folder, or empty for the folder itself.
	Item string `json:"item"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
}

func (p CanvasPlace) card() [2]string { return [2]string{p.Folder, p.Item} }

const canvasRequestPrefix = "request:"

// Request is the ticket the card shows, if it shows one.
func (p CanvasPlace) Request() (id string, ok bool) {
	return strings.CutPrefix(p.Item, canvasRequestPrefix)
}

// Canvas is what is stored of a canvas.
type Canvas struct {
	Places []CanvasPlace // Places are sorted by folder and item.
	// Requests say who may read the tickets among the cards, by ID. A ticket that does not exist is not in it.
	Requests map[string]ThreadReaders
}

// CanvasRequests are the IDs of the tickets among these cards.
func CanvasRequests(cards []CanvasPlace) []string {
	ids := []string{}
	for _, card := range cards {
		if id, ok := card.Request(); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

// CheckCanvasPlaces refuses a change that is empty, too large, names a card twice or has a place of the wrong form. It
// does not know whether a card exists.
func CheckCanvasPlaces(places []CanvasPlace) error {
	if len(places) == 0 || len(places) > MaxCanvasChange {
		return ErrInvalidInput
	}
	seen := make(map[[2]string]bool, len(places))
	for _, place := range places {
		if seen[place.card()] || !validText(place.Folder, 1, maxAliasBytes, false) || !validCanvasItem(place.Item) ||
			max(place.X, place.Y) > MaxCanvasCoordinate || min(place.X, place.Y) < -MaxCanvasCoordinate {
			return ErrInvalidInput
		}
		seen[place.card()] = true
	}
	return nil
}

func validCanvasItem(item string) bool {
	return item == "" || validText(item, 1, maxCanvasItemBytes, false) && slices.ContainsFunc(canvasItemPrefixes, func(prefix string) bool {
		return len(item) > len(prefix) && strings.HasPrefix(item, prefix)
	})
}

func (m *LocalManager) StoredCanvas(context.Context, CanvasHome) (ProjectAccessState, []ProjectGroup, Canvas, error) {
	return ProjectAccessState{}, nil, Canvas{}, ErrProjectGroupsUnsupported
}

func (s *SQLiteStore) StoredCanvas(ctx context.Context, home CanvasHome) (ProjectAccessState, []ProjectGroup, Canvas, error) {
	if err := s.checkOpen(); err != nil {
		return ProjectAccessState{}, nil, Canvas{}, err
	}
	return readStoredCanvas(ctx, s.db, &sql.TxOptions{ReadOnly: true}, sqliteProjectSQL, home)
}

func (s *PostgresStore) StoredCanvas(ctx context.Context, home CanvasHome) (ProjectAccessState, []ProjectGroup, Canvas, error) {
	if err := s.checkOpen(); err != nil {
		return ProjectAccessState{}, nil, Canvas{}, err
	}
	return readStoredCanvas(ctx, s.db, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, postgresProjectSQL, home)
}

func readStoredCanvas(ctx context.Context, db *sql.DB, options *sql.TxOptions, project projectSQL, home CanvasHome) (ProjectAccessState, []ProjectGroup, Canvas, error) {
	var canvas Canvas
	access, groups, err := readStoredProjectGroups(ctx, db, options, func(ctx context.Context, tx *sql.Tx) (err error) {
		canvas, err = readCanvas(ctx, tx, project, home)
		return err
	})
	if err != nil {
		return ProjectAccessState{}, nil, Canvas{}, err
	}
	return access, groups, canvas, nil
}

func readCanvas(ctx context.Context, tx *sql.Tx, project projectSQL, home CanvasHome) (Canvas, error) {
	places, err := readCanvasPlaces(ctx, tx, `SELECT folder,item,x,y FROM factory_canvas_places WHERE home=$1`, string(home))
	if err != nil {
		return Canvas{}, err
	}
	// The database may sort in another order than Go.
	slices.SortFunc(places, func(a, b CanvasPlace) int {
		return cmp.Or(cmp.Compare(a.Folder, b.Folder), cmp.Compare(a.Item, b.Item))
	})
	canvas := Canvas{Places: places}
	if ids := CanvasRequests(places); len(ids) > 0 {
		if canvas.Requests, err = threadReaders(ctx, tx, project, ids); err != nil {
			return Canvas{}, errProjectGroupsUnavailable
		}
	}
	return canvas, nil
}

// ThreadReaders says who may read these tickets. One that does not exist is not in it.
func (t *ProjectGroupTx) ThreadReaders(ctx context.Context, ids []string) (map[string]ThreadReaders, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	readers, err := threadReaders(ctx, t.tx, t.project, ids)
	if err != nil {
		return nil, errProjectGroupsUnavailable
	}
	return readers, nil
}

// Canvas reads a canvas, with the changes made so far.
func (t *ProjectGroupTx) Canvas(ctx context.Context, home CanvasHome) (Canvas, error) {
	return readCanvas(ctx, t.tx, t.project, home)
}

// PlaceCards stores where cards stand. A card in moved goes there. A card in rest does so only when it has no place yet.
// It returns the cards that got a place.
func (t *ProjectGroupTx) PlaceCards(ctx context.Context, home CanvasHome, moved, rest []CanvasPlace) ([]CanvasPlace, error) {
	cards := slices.Concat(moved, rest)
	if err := CheckCanvasPlaces(cards); err != nil {
		return nil, err
	}
	placed, err := t.placeCards(ctx, home, moved, `DO UPDATE SET x=excluded.x,y=excluded.y,moved_by=excluded.moved_by,moved_at_us=excluded.moved_at_us`)
	if err != nil {
		return nil, err
	}
	frozen, err := t.placeCards(ctx, home, rest, `DO NOTHING`)
	if err != nil {
		return nil, err
	}
	placed = append(placed, frozen...)
	folders := map[string]bool{}
	for _, place := range placed {
		if !folders[place.Folder] {
			folders[place.Folder] = true
			if err := t.dropOldPlaces(ctx, home, place.Folder, cards); err != nil {
				return nil, err
			}
		}
	}
	return placed, nil
}

// canvasRows is how many cards one statement stores. SQLite looks each value of a statement up in a list of all of them,
// so one statement for a full change is many times slower than several.
const canvasRows = 200

// placeCards stores the places and returns those it stored.
func (t *ProjectGroupTx) placeCards(ctx context.Context, home CanvasHome, places []CanvasPlace, conflict string) ([]CanvasPlace, error) {
	var placed []CanvasPlace
	now := time.Now().UnixMicro()
	for chunk := range slices.Chunk(places, canvasRows) {
		args := []any{string(home), t.actor, now}
		rows := make([]string, len(chunk))
		for i, place := range chunk {
			n := len(args)
			rows[i] = fmt.Sprintf(`($1,$2,$3,$%d,$%d,$%d,$%d)`, n+1, n+2, n+3, n+4)
			args = append(args, place.Folder, place.Item, place.X, place.Y)
		}
		stored, err := readCanvasPlaces(ctx, t.tx, `INSERT INTO factory_canvas_places(home,moved_by,moved_at_us,folder,item,x,y) VALUES `+strings.Join(rows, ",")+
			` ON CONFLICT(home,folder,item) `+conflict+` RETURNING folder,item,x,y`, args...)
		if err != nil {
			return nil, err
		}
		placed = append(placed, stored...)
	}
	return placed, nil
}

// dropOldPlaces keeps a folder within its limit. The cards moved longest ago lose their place, never one of cards or a
// request.
func (t *ProjectGroupTx) dropOldPlaces(ctx context.Context, home CanvasHome, folder string, cards []CanvasPlace) error {
	const limited = ` FROM factory_canvas_places WHERE home=$1 AND folder=$2 AND item NOT LIKE '` + canvasRequestPrefix + `%'`
	var count int
	if err := t.tx.QueryRowContext(ctx, `SELECT COUNT(*)`+limited, string(home), folder).Scan(&count); err != nil {
		return errProjectGroupsUnavailable
	}
	if count <= maxCanvasFolderPlaces {
		return nil
	}
	old, err := readCanvasPlaces(ctx, t.tx, `SELECT folder,item,x,y`+limited+` ORDER BY moved_at_us,item`, string(home), folder)
	if err != nil {
		return err
	}
	keep := make(map[[2]string]bool, len(cards))
	for _, place := range cards {
		keep[place.card()] = true
	}
	old = slices.DeleteFunc(old, func(place CanvasPlace) bool { return keep[place.card()] })
	return t.ClearCards(ctx, home, old[:count-maxCanvasFolderPlaces])
}

// ClearCards forgets where these cards stand on a canvas.
func (t *ProjectGroupTx) ClearCards(ctx context.Context, home CanvasHome, cards []CanvasPlace) error {
	items := map[string][]string{}
	for _, card := range cards {
		items[card.Folder] = append(items[card.Folder], card.Item)
	}
	for folder, items := range items {
		list, err := json.Marshal(items)
		if err != nil {
			return ErrInvalidInput
		}
		if err := t.write(ctx, `DELETE FROM factory_canvas_places WHERE home=$1 AND folder=$2 AND item IN `+fmt.Sprintf(t.project.list, "$3"), string(home), folder, string(list)); err != nil {
			return err
		}
	}
	return nil
}

// ForgetFolderCanvas forgets the canvas a folder had while it stood alone.
func (t *ProjectGroupTx) ForgetFolderCanvas(ctx context.Context, alias string) error {
	return clearCanvasTx(ctx, t.tx, FolderCanvas(alias))
}

func readCanvasPlaces(ctx context.Context, db replyReader, statement string, args ...any) ([]CanvasPlace, error) {
	rows, err := db.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, errProjectGroupsUnavailable
	}
	defer rows.Close()
	var places []CanvasPlace
	for rows.Next() {
		var place CanvasPlace
		if err := rows.Scan(&place.Folder, &place.Item, &place.X, &place.Y); err != nil {
			return nil, errProjectGroupsUnavailable
		}
		places = append(places, place)
	}
	if rows.Err() != nil {
		return nil, errProjectGroupsUnavailable
	}
	return places, nil
}

func clearCanvasTx(ctx context.Context, tx *sql.Tx, home CanvasHome) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_canvas_places WHERE home=$1`, string(home)); err != nil {
		return errProjectGroupsUnavailable
	}
	return nil
}
