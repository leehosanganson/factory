package restjobs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// LockNotebookMoves lets one server at a time move notebooks or clean up after a move, so none takes the copy of another
// server for one that was left behind. The transaction only holds the lock: PostgreSQL frees it also when the server dies.
func (s *PostgresStore) LockNotebookMoves(ctx context.Context) (func(), bool, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, false, err
	}
	// Once taken, the lock outlives ctx: a move that ran out of time still cleans up after itself.
	held, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, cancel)
	tx, err := s.db.BeginTx(held, nil)
	if err != nil {
		stop()
		cancel()
		return nil, false, err
	}
	var mine bool
	// A server setting that ends idle transactions would free the lock in the middle of a copy.
	_, err = tx.ExecContext(ctx, `SET LOCAL idle_in_transaction_session_timeout = 0`)
	if err == nil {
		err = tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('factory_notebook_moves:'||current_schema(), 0))`).Scan(&mine)
	}
	release := func() { _ = tx.Rollback(); cancel() }
	if stopped := stop(); err != nil || !mine || !stopped {
		release()
		return nil, false, errors.Join(err, ctx.Err())
	}
	return release, true, nil
}

// ImportOrigin names the folder a notebook of the database came from. It waits for a switch that is still being saved, so
// a caller whose answer was lost learns what really happened.
func (s *PostgresStore) ImportOrigin(ctx context.Context, notebook string) (string, error) {
	var home, origin string
	err := s.db.QueryRowContext(ctx, `SELECT home,worker_head FROM factory_notebook_homes WHERE notebook=$1 FOR SHARE`, notebook).Scan(&home, &origin)
	if err == sql.ErrNoRows || err == nil && home != "database" {
		return "", nil
	}
	return origin, err
}

func (s *PostgresStore) SwitchNotebookImport(ctx context.Context, notebook string, list projectsfolder.MoveList, keys map[int]string) error {
	if err := checkMoveList(list); err != nil {
		return err
	}
	if list.More {
		return ErrNotebookImport
	}
	return s.importTx(ctx, notebook, "frozen", func(tx *sql.Tx) error {
		if err := checkImportJobs(ctx, tx, notebook); err != nil {
			return err
		}
		if err := compareImport(ctx, tx, notebook, list.Items, keys); err != nil {
			return err
		}
		origin := list.Head
		if list.Fingerprint != "" {
			origin += ":" + list.Fingerprint
		}
		if _, err := tx.ExecContext(ctx, `UPDATE factory_notebook_homes SET home='database',state='ready',worker_head=$2,changed_us=(extract(epoch FROM clock_timestamp())*1000000)::bigint WHERE notebook=$1`, notebook, origin); err != nil {
			return err
		}
		return moveJournals(ctx, tx, notebook)
	})
}

func compareImport(ctx context.Context, tx *sql.Tx, notebook string, items []projectsfolder.MoveItem, keys map[int]string) error {
	pages := map[string][]int{}
	pictures := map[string][]int{}
	files := map[string]int{}
	last := map[string]int{}
	end := map[string]int{}
	versions := 0
	for i, item := range items {
		if item.Skipped {
			continue
		}
		end[item.Commit] = i
		if projectsfolder.ValidPagePath(item.Path) {
			pages[item.Path] = append(pages[item.Path], i)
			versions++
			continue
		}
		last[item.Path] = i
		if projectsfolder.ValidPicturePath(item.Path) {
			name := strings.TrimPrefix(item.Path, "pages/")
			pictures[name] = append(pictures[name], i)
		}
		if item.Removed {
			continue
		}
		if _, exists := files[keys[i]]; exists {
			return fmt.Errorf("%s: duplicate file key", item.Path)
		}
		files[keys[i]] = i
	}
	stored, err := queryNoteFiles(ctx, tx, `notebook=$1 AND state='deleted'`, notebook)
	if err != nil {
		return err
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM factory_note_files WHERE notebook=$1`, notebook).Scan(&count); err != nil {
		return err
	}
	if count != len(files) || len(stored) != count {
		return fmt.Errorf("file count differs: %d stored, %d complete, want %d", count, len(stored), len(files))
	}
	var ready []string
	for _, f := range stored {
		i, ok := files[f.Key]
		if !ok {
			return fmt.Errorf("unexpected file %s", f.Name)
		}
		item := items[i]
		want, err := importFile(notebook, f.Key, item)
		if err != nil || want.Name != f.Name || want.Kind != f.Kind || want.Size != f.Size || want.SHA256 != f.SHA256 {
			return fmt.Errorf("%s: file name, size or checksum differs", item.Path)
		}
		if last[item.Path] == i {
			ready = append(ready, f.Key)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE factory_note_files SET state='ready' WHERE notebook=$1 AND object_key=ANY($2)`, notebook, ready); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM factory_notes WHERE notebook=$1`, notebook).Scan(&count); err != nil {
		return err
	}
	if count != len(pages) {
		return fmt.Errorf("note count differs: %d stored, want %d", count, len(pages))
	}
	rows, err := tx.QueryContext(ctx, `SELECT n.id,n.path,n.version,n.deleted_us IS NOT NULL,v.version,v.path,v.kind,v.sha256,b.body
 FROM factory_notes n JOIN factory_note_versions v ON v.note_id=n.id`+versionText+` WHERE n.notebook=$1 ORDER BY n.id,v.version`, notebook)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids, objects []string
	var numbers []int64
	count = 0
	for rows.Next() {
		var id, path, vpath, kind, hash, body string
		var current, number int
		var removed bool
		if err := rows.Scan(&id, &path, &current, &removed, &number, &vpath, &kind, &hash, &body); err != nil {
			return err
		}
		indices := pages[path]
		if number > len(indices) || current != len(indices) || path != vpath || removed != items[indices[current-1]].Removed {
			return fmt.Errorf("%s: version count, name or removal differs", path)
		}
		i := indices[number-1]
		item := items[i]
		if fmt.Sprintf("%x", sha256.Sum256([]byte(body))) != hash || item.Removed != (kind == "remove") || !item.Removed && (kind != "import" || hash != item.SHA256 || len(body) != item.Size) {
			return fmt.Errorf("%s version %d: checksum or kind differs", path, number)
		}
		count++
		// A picture can sort after the page in the same commit. Use the tree at the end of that commit.
		for _, name := range projectsfolder.PagePictures(body) {
			history := pictures[name]
			j := sort.Search(len(history), func(j int) bool { return history[j] > end[item.Commit] })
			if j > 0 && !items[history[j-1]].Removed {
				key := keys[history[j-1]]
				if key != "" {
					ids = append(ids, id)
					numbers = append(numbers, int64(number))
					objects = append(objects, key)
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if count != versions {
		return fmt.Errorf("version count differs: %d stored, want %d", count, versions)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO factory_note_version_files(note_id,version,object_key) SELECT * FROM unnest($1::text[],$2::bigint[],$3::text[])`, ids, numbers, objects)
	return err
}

// Moving all journals in the switch transaction leaves no crash window between
// choosing a home and making even unopened pages available under their new keys.
func moveJournals(ctx context.Context, tx *sql.Tx, notebook string) error {
	rows, err := tx.QueryContext(ctx, `SELECT path,'notes/'||id FROM factory_notes n WHERE notebook=$1 AND (
 EXISTS(SELECT FROM factory_live_pages WHERE notebook=$1 AND page=n.path) OR
 EXISTS(SELECT FROM factory_live_page_comments WHERE notebook=$1 AND page=n.path))`, notebook)
	if err != nil {
		return err
	}
	defer rows.Close()
	var pairs [][2]string
	for rows.Next() {
		var pair [2]string
		if err := rows.Scan(&pair[0], &pair[1]); err != nil {
			return err
		}
		pairs = append(pairs, pair)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, pair := range pairs {
		if err := moveLivePage(ctx, tx, notebook, pair[0], pair[1]); err != nil {
			return err
		}
	}
	return nil
}

// UnfinishedNotebookImports lists the copies that stopped halfway and those whose files are still to be deleted. Only
// under LockNotebookMoves is none of them another server's copy at work. An older server could still take back a notebook it
// moved; from here on none can.
func (s *PostgresStore) UnfinishedNotebookImports(ctx context.Context) ([]string, error) {
	if err := s.checkLiveOpen(); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE factory_notebook_homes SET import_undoable=false WHERE import_undoable`); err != nil {
		return nil, err
	}
	return queryNames(ctx, s.db, `SELECT notebook FROM factory_notebook_homes WHERE home='worker' ORDER BY notebook`)
}

// AbortNotebookImport throws an unfinished copy away. The notebook in the folder can then be changed again.
func (s *PostgresStore) AbortNotebookImport(ctx context.Context, notebook string) ([]string, error) {
	var keys []string
	err := s.importTx(ctx, notebook, "abort", func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM factory_note_snapshots WHERE notebook=$1`,
			`DELETE FROM factory_note_version_files WHERE note_id IN (SELECT id FROM factory_notes WHERE notebook=$1)`,
			`DELETE FROM factory_note_versions WHERE note_id IN (SELECT id FROM factory_notes WHERE notebook=$1)`,
			`DELETE FROM factory_notes WHERE notebook=$1`,
			`UPDATE factory_notebook_homes SET state='ready' WHERE notebook=$1`,
		} {
			if _, err := tx.ExecContext(ctx, q, notebook); err != nil {
				return err
			}
		}
		var err error
		keys, err = queryNames(ctx, tx, `SELECT object_key FROM factory_note_files WHERE notebook=$1 ORDER BY object_key`, notebook)
		if err == nil && len(keys) == 0 {
			_, err = tx.ExecContext(ctx, `DELETE FROM factory_notebook_homes WHERE notebook=$1`, notebook)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// Call only after all returned objects are gone. Until then abort returns the
// same keys on restart and worker/ready permits normal folder use.
func (s *PostgresStore) FinishImportCleanup(ctx context.Context, notebook string) error {
	return s.importTx(ctx, notebook, "ready", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM factory_note_files WHERE notebook=$1`, notebook); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM factory_notebook_homes WHERE notebook=$1`, notebook)
		return err
	})
}
