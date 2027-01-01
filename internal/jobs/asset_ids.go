package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The kinds of asset that carry an ID. A decision or a research note is a page.
const (
	AssetTicket   = "ticket"
	AssetPage     = "page"
	AssetPicture  = "picture"
	AssetSchedule = "schedule"
	AssetCode     = "code"
)

// AssetRef is what an asset ID stands for: a thread ID, a schedule ID, a folder alias, or for a page or a picture its
// notebook's alias and its file with a slash between them.
type AssetRef struct{ Kind, Ref string }

// AssetIDStore keeps the one number sequence of all assets. A number is never changed or given twice, so nothing is
// ever deleted here.
type AssetIDStore interface {
	// AssetNumbers returns the number of each ref, and gives the next ones to refs that have none, in the order given.
	AssetNumbers(context.Context, []AssetRef) (map[AssetRef]int64, error)
	AssetsByNumber(context.Context, []int64) (map[int64]AssetDetails, error)
	// AssetByNumber returns ErrNotFound for a number not given yet.
	AssetByNumber(context.Context, int64) (AssetRef, error)
	// MoveAssets keeps the number with an asset whose ref changed. A number that an earlier asset left at the new ref
	// takes the old one, so the same moves the other way put everything back. All of them move, or none.
	MoveAssets(context.Context, []AssetMove) error
	// AssetNumbersLast reports whether the numbers stay after a restart. Without that, the next process gives the same
	// numbers to other assets.
	AssetNumbersLast() bool
}

// AssetMove is one asset that got another ref.
type AssetMove struct{ From, To AssetRef }

// hiddenPage is a page that is not in its notebook any more. Its number is kept under a ref that no page can have, and
// opens nothing.
func hiddenPage(ref AssetRef) bool { return ref.Kind == AssetPage && strings.HasPrefix(ref.Ref, "/") }

var errAssetNumbers = errors.New("the asset IDs are unavailable")

func (m *LocalManager) AssetNumbers(_ context.Context, refs []AssetRef) (map[AssetRef]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.assetNumbers == nil {
		m.assetNumbers = make(map[AssetRef]int64)
	}
	numbers := make(map[AssetRef]int64, len(refs))
	for _, ref := range refs {
		if m.assetNumbers[ref] == 0 {
			m.assetRefs = append(m.assetRefs, ref)
			m.assetNumbers[ref] = int64(len(m.assetRefs))
		}
		numbers[ref] = m.assetNumbers[ref]
	}
	return numbers, nil
}

func (m *LocalManager) AssetByNumber(_ context.Context, number int64) (AssetRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if number < 1 || number > int64(len(m.assetRefs)) {
		return AssetRef{}, ErrNotFound
	}
	if hiddenPage(m.assetRefs[number-1]) {
		return AssetRef{}, ErrNotFound
	}
	return m.assetRefs[number-1], nil
}

func (m *LocalManager) AssetNumbersLast() bool { return false }

func (s sqlAssetIDs) AssetNumbersLast() bool { return true }

func (m *LocalManager) MoveAssets(_ context.Context, moves []AssetMove) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, move := range moves {
		number, displaced := m.assetNumbers[move.From], m.assetNumbers[move.To]
		if number == 0 || move.From == move.To {
			continue
		}
		delete(m.assetNumbers, move.From)
		m.assetNumbers[move.To], m.assetRefs[number-1] = number, move.To
		if displaced != 0 {
			m.assetNumbers[move.From], m.assetRefs[displaced-1] = displaced, move.From
		}
	}
	return nil
}

type sqlAssetIDs struct {
	db       *sql.DB
	postgres bool
}

// AssetNumbers only reads when every ref has its number, which is the usual case.
func (s sqlAssetIDs) AssetNumbers(ctx context.Context, refs []AssetRef) (map[AssetRef]int64, error) {
	numbers := make(map[AssetRef]int64, len(refs))
	if err := readAssetNumbers(ctx, s.db, refs, numbers); err != nil {
		return nil, errAssetNumbers
	}
	if len(withoutNumber(refs, numbers)) == 0 {
		return numbers, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, errAssetNumbers
	}
	defer tx.Rollback()
	if err := s.lock(ctx, tx); err != nil {
		return nil, errAssetNumbers
	}
	// Another request may have numbered some of them since the first read.
	if err := readAssetNumbers(ctx, tx, withoutNumber(refs, numbers), numbers); err != nil {
		return nil, errAssetNumbers
	}
	var last int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number), 0) FROM factory_asset_ids`).Scan(&last); err != nil {
		return nil, errAssetNumbers
	}
	now := time.Now().UnixMicro()
	for batch := range slices.Chunk(withoutNumber(refs, numbers), assetBatch) {
		rows := make([]string, len(batch))
		args := make([]any, 0, 4*len(batch))
		for i, ref := range batch {
			last++
			numbers[ref] = last
			rows[i] = assetParams(len(args), 4)
			args = append(args, last, ref.Kind, ref.Ref, now)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_asset_ids(number,kind,ref,created_us) VALUES `+strings.Join(rows, ","), args...); err != nil {
			return nil, errAssetNumbers
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, errAssetNumbers
	}
	return numbers, nil
}

// lock lets one change of the numbers run at a time. SQLite serializes writers.
func (s sqlAssetIDs) lock(ctx context.Context, tx *sql.Tx) error {
	if !s.postgres {
		return nil
	}
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('factory_asset_ids', 0))`)
	return err
}

func (s sqlAssetIDs) MoveAssets(ctx context.Context, moves []AssetMove) error {
	if len(moves) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return errAssetNumbers
	}
	defer tx.Rollback()
	if err := s.lock(ctx, tx); err != nil {
		return errAssetNumbers
	}
	set := func(number int64, ref AssetRef) error {
		_, err := tx.ExecContext(ctx, `UPDATE factory_asset_ids SET kind=$1,ref=$2 WHERE number=$3`, ref.Kind, ref.Ref, number)
		return err
	}
	for _, move := range moves {
		numbers := make(map[AssetRef]int64, 2)
		if err := readAssetNumbers(ctx, tx, []AssetRef{move.From, move.To}, numbers); err != nil {
			return errAssetNumbers
		}
		number, displaced := numbers[move.From], numbers[move.To]
		if number == 0 || move.From == move.To {
			continue
		}
		if displaced != 0 {
			// Two rows cannot hold one ref, so this one waits at a ref that no asset has.
			if err := set(displaced, AssetRef{Kind: move.To.Kind, Ref: "/"}); err != nil {
				return errAssetNumbers
			}
		}
		if err := set(number, move.To); err != nil {
			return errAssetNumbers
		}
		if displaced != 0 {
			if err := set(displaced, move.From); err != nil {
				return errAssetNumbers
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return errAssetNumbers
	}
	return nil
}

func (s sqlAssetIDs) AssetByNumber(ctx context.Context, number int64) (AssetRef, error) {
	var ref AssetRef
	err := s.db.QueryRowContext(ctx, `SELECT kind,ref FROM factory_asset_ids WHERE number=$1 AND NOT (kind='page' AND ref LIKE '/%')`, number).Scan(&ref.Kind, &ref.Ref)
	if errors.Is(err, sql.ErrNoRows) {
		return AssetRef{}, ErrNotFound
	}
	if err != nil {
		return AssetRef{}, errAssetNumbers
	}
	return ref, nil
}

// assetBatch keeps one statement well under the number of parameters a database accepts.
const assetBatch = 200

// assetParams writes ($n+1,…) with count parameters.
func assetParams(after, count int) string {
	params := make([]string, count)
	for i := range params {
		params[i] = "$" + strconv.Itoa(after+i+1)
	}
	return "(" + strings.Join(params, ",") + ")"
}

// withoutNumber returns each ref that has no number yet, once.
func withoutNumber(refs []AssetRef, numbers map[AssetRef]int64) []AssetRef {
	var missing []AssetRef
	seen := make(map[AssetRef]bool)
	for _, ref := range refs {
		if numbers[ref] == 0 && !seen[ref] {
			seen[ref] = true
			missing = append(missing, ref)
		}
	}
	return missing
}

func readAssetNumbers(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, refs []AssetRef, numbers map[AssetRef]int64) error {
	for batch := range slices.Chunk(refs, assetBatch) {
		if err := func() error {
			pairs := make([]string, len(batch))
			args := make([]any, 0, 2*len(batch))
			for i, ref := range batch {
				pairs[i] = assetParams(len(args), 2)
				args = append(args, ref.Kind, ref.Ref)
			}
			rows, err := db.QueryContext(ctx, `SELECT number,kind,ref FROM factory_asset_ids WHERE (kind,ref) IN (VALUES `+strings.Join(pairs, ",")+`)`, args...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var number int64
				var ref AssetRef
				if err := rows.Scan(&number, &ref.Kind, &ref.Ref); err != nil {
					return err
				}
				numbers[ref] = number
			}
			return rows.Err()
		}(); err != nil {
			return err
		}
	}
	return nil
}
