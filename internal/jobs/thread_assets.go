package restjobs

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

// Who put an asset on a ticket: a run that made it, a person, or a tool that an agent called.
const (
	ThreadAssetRun    = "run"
	ThreadAssetPerson = "person"
	ThreadAssetTool   = "tool"
)

// ThreadAsset is one asset on a ticket. Number is the one of its asset ID, so that a renamed asset stays.
type ThreadAsset struct {
	Number int64
	Origin string
	// AddedBy is a person, the agent of a run, or the key of a connected agent. AddedByKind is "person" or "agent".
	AddedBy, AddedByKind, AddedByName string
	JobID                             string
	AddedAt                           time.Time
}

type threadAssetRecord struct {
	ThreadAsset
	removed bool
}

var errThreadAssets = errors.New("the assets of the ticket are unavailable")

func sortThreadAssets(assets []ThreadAsset) {
	slices.SortFunc(assets, func(a, b ThreadAsset) int {
		return cmp.Or(b.AddedAt.Compare(a.AddedAt), cmp.Compare(b.Number, a.Number))
	})
}

func checkLinkedAsset(asset ThreadAsset) error {
	if asset.Number <= 0 || asset.Origin != ThreadAssetRun && asset.Origin != ThreadAssetTool ||
		asset.AddedByKind != "person" && asset.AddedByKind != "agent" {
		return ErrInvalidInput
	}
	return nil
}

// threadAssetNow has the precision that the databases keep.
func threadAssetNow() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func personsAsset(asset ThreadAsset, actorID string) ThreadAsset {
	asset.Origin, asset.AddedBy, asset.JobID, asset.AddedAt = ThreadAssetPerson, actorID, "", threadAssetNow()
	return asset
}

func (m *LocalManager) ThreadAssets(_ context.Context, id string) ([]ThreadAsset, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var assets []ThreadAsset
	if thread := m.threads[id]; thread != nil {
		for _, asset := range thread.assets {
			if !asset.removed {
				assets = append(assets, asset.ThreadAsset)
			}
		}
	}
	sortThreadAssets(assets)
	return assets, nil
}

func (m *LocalManager) setThreadAssetLocked(thread *threadRecord, asset threadAssetRecord) {
	if thread.assets == nil {
		thread.assets = make(map[int64]threadAssetRecord)
	}
	thread.assets[asset.Number] = asset
	m.touchThreadLocked(thread.id)
}

func (m *LocalManager) LinkThreadAsset(_ context.Context, id string, asset ThreadAsset) error {
	if err := checkLinkedAsset(asset); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	thread := m.threads[id]
	if thread == nil {
		return ErrNotFound
	}
	if prior, known := thread.assets[asset.Number]; !known || !prior.removed && asset.Origin == ThreadAssetRun && (prior.Origin != ThreadAssetRun || prior.JobID != asset.JobID) {
		asset.AddedAt = threadAssetNow()
		m.setThreadAssetLocked(thread, threadAssetRecord{ThreadAsset: asset})
	}
	return nil
}

func (m *LocalManager) AddThreadAssetAs(id, actorID string, operator bool, asset ThreadAsset) (ThreadAsset, error) {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return ThreadAsset{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	thread, err := m.changeThreadLocked(id, actorID, operator)
	if err != nil {
		return ThreadAsset{}, err
	}
	if there, known := thread.assets[asset.Number]; known && (!there.removed || there.Origin != ThreadAssetPerson) {
		// What the work changed stays its own when it comes back.
		if there.removed {
			there.removed = false
			m.setThreadAssetLocked(thread, there)
		}
		return there.ThreadAsset, nil
	}
	asset = personsAsset(asset, actorID)
	m.setThreadAssetLocked(thread, threadAssetRecord{ThreadAsset: asset})
	return asset, nil
}

func (m *LocalManager) RemoveThreadAssetAs(id, actorID string, operator bool, number int64) error {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	thread, err := m.changeThreadLocked(id, actorID, operator)
	if err != nil {
		return err
	}
	if there, known := thread.assets[number]; known && !there.removed {
		there.removed = true
		m.setThreadAssetLocked(thread, there)
	}
	return nil
}

const threadAssetColumns = `asset_number,origin,added_by,added_by_kind,added_by_name,COALESCE(job_id,''),added_at`

func scanThreadAsset(row interface{ Scan(...any) error }) (ThreadAsset, error) {
	var asset ThreadAsset
	var added int64
	err := row.Scan(&asset.Number, &asset.Origin, &asset.AddedBy, &asset.AddedByKind, &asset.AddedByName, &asset.JobID, &added)
	asset.AddedAt = time.UnixMicro(added).UTC()
	return asset, err
}

func (s sqlAssetIDs) ThreadAssets(ctx context.Context, id string) ([]ThreadAsset, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+threadAssetColumns+` FROM factory_thread_assets WHERE thread_id=$1 AND removed_at IS NULL`, id)
	if err != nil {
		return nil, errThreadAssets
	}
	defer rows.Close()
	var assets []ThreadAsset
	for rows.Next() {
		asset, err := scanThreadAsset(rows)
		if err != nil {
			return nil, errThreadAssets
		}
		assets = append(assets, asset)
	}
	if rows.Err() != nil {
		return nil, errThreadAssets
	}
	sortThreadAssets(assets)
	return assets, nil
}

func (s sqlAssetIDs) LinkThreadAsset(ctx context.Context, id string, asset ThreadAsset) error {
	if err := checkLinkedAsset(asset); err != nil {
		return err
	}
	thread := `SELECT id,$2,$3,$4,$5,$6,NULLIF($7,''),$8 FROM factory_threads WHERE id=$1`
	if s.postgres {
		// Take the ticket before the new row, as changeThreadAs does. The other way round, the two wait for each other.
		thread = `SELECT id,$2::bigint,$3,$4,$5,$6,NULLIF($7,''),$8::bigint FROM factory_threads WHERE id=$1 FOR KEY SHARE`
	}
	result, err := s.db.ExecContext(ctx, `INSERT INTO factory_thread_assets(thread_id,asset_number,origin,added_by,added_by_kind,added_by_name,job_id,added_at)
		`+thread+` ON CONFLICT(thread_id,asset_number) DO UPDATE SET origin=excluded.origin,added_by=excluded.added_by,
		added_by_kind=excluded.added_by_kind,added_by_name=excluded.added_by_name,job_id=excluded.job_id,added_at=excluded.added_at
		WHERE factory_thread_assets.removed_at IS NULL AND excluded.origin='run' AND
		(factory_thread_assets.origin<>'run' OR COALESCE(factory_thread_assets.job_id,'')<>COALESCE(excluded.job_id,''))`,
		id, asset.Number, asset.Origin, asset.AddedBy, asset.AddedByKind, asset.AddedByName, asset.JobID, threadAssetNow().UnixMicro())
	if err != nil {
		return errThreadAssets
	}
	if count, _ := result.RowsAffected(); count > 0 {
		return nil
	}
	var there bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM factory_threads WHERE id=$1)`, id).Scan(&there); err != nil {
		return errThreadAssets
	}
	if !there {
		return ErrNotFound
	}
	return nil
}

func addThreadAsset(asset *ThreadAsset, actorID string) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		own := personsAsset(*asset, actorID)
		// What the work changed stays its own when it comes back.
		if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_assets SET removed_at=NULL,removed_by=NULL
			WHERE thread_id=$1 AND asset_number=$2 AND removed_at IS NOT NULL AND origin<>'person'`, id, own.Number); err != nil {
			return errThreadAssets
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO factory_thread_assets(thread_id,asset_number,origin,added_by,added_by_kind,added_by_name,added_at)
			VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(thread_id,asset_number) DO UPDATE SET origin=excluded.origin,added_by=excluded.added_by,
			added_by_kind=excluded.added_by_kind,added_by_name=excluded.added_by_name,job_id=NULL,added_at=excluded.added_at,removed_at=NULL,removed_by=NULL
			WHERE factory_thread_assets.removed_at IS NOT NULL`,
			id, own.Number, own.Origin, own.AddedBy, own.AddedByKind, own.AddedByName, own.AddedAt.UnixMicro()); err != nil {
			return errThreadAssets
		}
		there, err := scanThreadAsset(tx.QueryRowContext(ctx, `SELECT `+threadAssetColumns+` FROM factory_thread_assets WHERE thread_id=$1 AND asset_number=$2`, id, own.Number))
		if err != nil {
			return errThreadAssets
		}
		*asset = there
		return nil
	}
}

func removeThreadAsset(actorID string, number int64) func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, id string) error {
		if _, err := tx.ExecContext(ctx, `UPDATE factory_thread_assets SET removed_at=$1,removed_by=$2 WHERE thread_id=$3 AND asset_number=$4 AND removed_at IS NULL`,
			threadAssetNow().UnixMicro(), actorID, id, number); err != nil {
			return errThreadAssets
		}
		return nil
	}
}

func (s *SQLiteStore) AddThreadAssetAs(id, actorID string, operator bool, asset ThreadAsset) (ThreadAsset, error) {
	if _, err := s.changeThreadAs(id, actorID, operator, addThreadAsset(&asset, actorID)); err != nil {
		return ThreadAsset{}, err
	}
	return asset, nil
}

func (s *SQLiteStore) RemoveThreadAssetAs(id, actorID string, operator bool, number int64) error {
	_, err := s.changeThreadAs(id, actorID, operator, removeThreadAsset(actorID, number))
	return err
}

func (s *PostgresStore) AddThreadAssetAs(id, actorID string, operator bool, asset ThreadAsset) (ThreadAsset, error) {
	if _, err := s.changeThreadAs(id, actorID, operator, false, addThreadAsset(&asset, actorID)); err != nil {
		return ThreadAsset{}, err
	}
	return asset, nil
}

func (s *PostgresStore) RemoveThreadAssetAs(id, actorID string, operator bool, number int64) error {
	_, err := s.changeThreadAs(id, actorID, operator, false, removeThreadAsset(actorID, number))
	return err
}
