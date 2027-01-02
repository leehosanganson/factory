package restjobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

var ErrNotebookImport = errors.New("notebook is not at this step of the move")

func checkMoveList(list projectsfolder.MoveList) error {
	switch {
	case len(list.Waiting) > 0:
		return errors.New("Review the waiting changes first.")
	case len(list.Blockers) > 0:
		return errors.New(list.Blockers[0])
	case list.Pending || len(list.Unreadable) > 0 || len(list.Changed) > 0 || !projectsfolder.ValidVersionID(list.Head):
		return ErrNotebookImport
	case len(list.Items) > projectsfolder.MaxMoveItems:
		return errors.New(projectsfolder.MoveLarge)
	}
	return nil
}

func checkImportJobs(ctx context.Context, tx *sql.Tx, notebook string) error {
	var running, combine bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_jobs WHERE status='running' AND request_json::jsonb->>'repository'=$1),
 EXISTS(SELECT FROM factory_jobs WHERE status IN ('queued','running') AND request_json::jsonb->>'repository'=$1 AND request_json::jsonb->>'combine' IS NOT NULL)`, notebook).Scan(&running, &combine)
	if err != nil {
		return err
	}
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_live_delegations WHERE notebook=$1 AND status NOT IN ('done','failed','cancelled'))`, notebook).Scan(&active); err != nil {
		return err
	}
	if active {
		return errors.New(projectsfolder.MoveUnfinished)
	}
	if running {
		return errors.New("An agent is working in this notebook. Move it when the agent is done.")
	}
	if combine {
		return errors.New(projectsfolder.MoveUnfinished)
	}
	return nil
}

// The Worker alone knows about open uploads and unreviewed folder results. Check its
// report both here and after the caller drains queued folder writes with a fresh list.
func (s *PostgresStore) BeginNotebookImport(ctx context.Context, notebook, title string, check projectsfolder.MoveList) error {
	if err := s.checkNewNotebook(notebook, title); err != nil {
		return err
	}
	if err := checkMoveList(check); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO factory_notebook_homes(notebook,title,home,state,changed_us) VALUES($1,$2,'worker','copying',$3) ON CONFLICT DO NOTHING`, notebook, title, time.Now().UnixMicro())
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotebookExists
	}
	if err := checkImportJobs(ctx, tx, notebook); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) importTx(ctx context.Context, notebook, step string, change func(*sql.Tx) error) error {
	if err := s.checkLiveOpen(); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Take the write lock before the row lock: claims and old live writes take SHARE first.
	if step != "copying" {
		if _, err := tx.ExecContext(ctx, `LOCK TABLE factory_notebook_homes IN ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
	}
	var home, state string
	var undoable bool
	err = tx.QueryRowContext(ctx, `SELECT home,state,import_undoable FROM factory_notebook_homes WHERE notebook=$1 FOR UPDATE`, notebook).Scan(&home, &state, &undoable)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotebookImport
	}
	if err != nil {
		return err
	}
	if step == "undo" {
		if home != "database" || !undoable {
			return ErrNotebookImport
		}
	} else if home != "worker" || step != "abort" && state != step {
		return ErrNotebookImport
	}
	if err := change(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func importFile(notebook, key string, item projectsfolder.MoveItem) (NoteFile, error) {
	file := NoteFile{Notebook: notebook, Key: key, Size: int64(item.Size), SHA256: item.SHA256}
	switch {
	case projectsfolder.ValidPicturePath(item.Path):
		file.Kind, file.Name = NotePicture, strings.TrimPrefix(item.Path, "pages/")
		file.MediaType = projectsfolder.PictureContentType(file.Name)
	case strings.HasPrefix(item.Path, "sources/"):
		file.Kind, file.Name = NoteSource, strings.TrimPrefix(item.Path, "sources/")
	default:
		return NoteFile{}, ErrInvalidInput
	}
	if item.Removed || item.Skipped || len(file.SHA256) != 64 {
		return NoteFile{}, ErrInvalidInput
	}
	return file, file.check()
}

// Reserve a fresh object key before writing bytes, so even a failed upload can be cleaned up.
func (s *PostgresStore) ReserveImportFile(ctx context.Context, notebook, key string, item projectsfolder.MoveItem) error {
	file, err := importFile(notebook, key, item)
	if err != nil {
		return err
	}
	return s.importTx(ctx, notebook, "copying", func(tx *sql.Tx) error {
		return beginNoteFile(ctx, tx, file)
	})
}

// ImportNotebookBatch takes the list through the end of this batch. Earlier entries
// need only metadata. The caller supplies the reserved keys by absolute list index
// after verifying the bytes written to storage. Version numbers are per path, not per batch.
func (s *PostgresStore) ImportNotebookBatch(ctx context.Context, notebook string, list projectsfolder.MoveList, start int, keys map[int]string) error {
	if err := checkMoveList(list); err != nil {
		return err
	}
	if start < 0 || start > len(list.Items) {
		return ErrInvalidInput
	}
	return s.importTx(ctx, notebook, "copying", func(tx *sql.Tx) error {
		versions := map[string]int{}
		for i, item := range list.Items {
			if item.Skipped {
				continue
			}
			versions[item.Path]++
			if i < start {
				continue
			}
			if projectsfolder.ValidPagePath(item.Path) {
				if err := importVersion(ctx, tx, notebook, item, versions[item.Path]); err != nil {
					return fmt.Errorf("%s: %w", item.Path, err)
				}
			} else if !item.Removed {
				file, err := importFile(notebook, keys[i], item)
				if err != nil {
					return err
				}
				err = changedOneFile(tx.ExecContext(ctx, `UPDATE factory_note_files SET state='deleted' WHERE notebook=$1 AND object_key=$2 AND kind=$3 AND name=$4 AND size_bytes=$5 AND sha256=$6`, notebook, file.Key, file.Kind, file.Name, file.Size, file.SHA256))
				if err != nil {
					return fmt.Errorf("%s: %w", item.Path, err)
				}
			}
		}
		return nil
	})
}

func importVersion(ctx context.Context, tx *sql.Tx, notebook string, item projectsfolder.MoveItem, number int) error {
	change := NoteChange{Actor: projectsfolder.ActorYou, Summary: "Edited outside Factory"}
	when := time.Now()
	if v := item.Version; v != nil && !v.Time.IsZero() {
		when = v.Time
	}
	if item.Commit != "" {
		v := item.Version
		if v == nil || v.Time.IsZero() {
			return errors.New("missing version metadata")
		}
		change.Credits, change.Summary = v.Credits, v.Description
		if v.Who == "Factory" {
			change.Actor = projectsfolder.ActorFactory
		}
		if err := change.check(); err != nil {
			return err
		}
	}
	var id string
	var current int
	err := tx.QueryRowContext(ctx, `SELECT id,version FROM factory_notes WHERE notebook=$1 AND path=$2`, notebook, item.Path).Scan(&id, &current)
	if errors.Is(err, sql.ErrNoRows) {
		id = newNoteID()
	} else if err != nil {
		return err
	}
	if number <= current {
		return nil
	}
	if number != current+1 {
		return errors.New("missing earlier version")
	}
	text := string(item.Data)
	kind := "import"
	var deleted *int64
	if item.Removed {
		kind = "remove"
		stamp := when.UnixMicro()
		deleted = &stamp
		if current > 0 {
			if err := tx.QueryRowContext(ctx, `SELECT b.body FROM factory_note_versions v`+versionText+` WHERE v.note_id=$1 AND v.version=$2`, id, current).Scan(&text); err != nil {
				return err
			}
		}
	}
	if err := checkNoteText(text); err != nil {
		return err
	}
	p := projectsfolder.DescribePage(item.Path, text, when)
	if !item.Removed && (p.Hash != item.SHA256 || len(text) != item.Size) {
		return errors.New("version checksum or size differs")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO factory_notes(id,notebook,path,title,type,version,deleted_us) VALUES($1,$2,$3,$4,$5,$6,$7)
 ON CONFLICT(id) DO UPDATE SET title=excluded.title,type=excluded.type,version=excluded.version,deleted_us=excluded.deleted_us`, id, notebook, item.Path, p.Title, p.Type, number, deleted); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_note_versions(note_id,version,path,body,body_version,sha256,kind,actor,credits,run_id,summary,restored_from,created_us)
 VALUES($1,$2,$3,$4,$2,$5,$6,$7,$8,'',$9,0,$10)`, id, number, item.Path, text, p.Hash, kind, change.Actor, change.Credits, change.Summary, when.UnixMicro())
	return err
}

func (s *PostgresStore) FreezeNotebookImport(ctx context.Context, notebook string) error {
	return s.importTx(ctx, notebook, "copying", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE factory_notebook_homes SET state='frozen' WHERE notebook=$1`, notebook)
		return err
	})
}
