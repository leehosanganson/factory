package restjobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

// Keep only the attempt key when a project is removed. The ticket and home can outlive it.
const invalidateCopies = `WITH removed AS (
 DELETE FROM factory_note_snapshots WHERE notebook=$1 OR notebook IN
 (SELECT alias FROM factory_project_group_folders WHERE group_id=$2) RETURNING job_id,generation,thread_id)
 INSERT INTO factory_removed_note_copies SELECT job_id,generation,thread_id FROM removed`

func (s *PostgresStore) workingNotes(ctx context.Context, a AttemptHandle, do func(*sql.Tx, string) error) error {
	return s.lockWorkingNotes(ctx, a, `SHARE`, do)
}

// beginAttempt locks the job and ownership, serializing even the first copy and concurrent final calls.
// A change to the notebook itself takes the home lock `UPDATE` from the start: two attempts that both raise a
// shared lock would wait for each other.
func (s *PostgresStore) lockWorkingNotes(ctx context.Context, a AttemptHandle, home string, do func(*sql.Tx, string) error) error {
	tx, err := s.beginAttempt(ctx, a)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock_shared(hashtextextended('factory_project_access',0))`); err != nil {
		return err
	}
	var notebook, submitter string
	var thread sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT h.notebook,j.submitter,COALESCE(t.thread_id,r.thread_id) FROM factory_jobs j
 LEFT JOIN factory_thread_jobs t ON t.job_id=j.id LEFT JOIN factory_agent_replies r ON r.job_id=j.id
 JOIN factory_rest_remote_claims c ON c.job_id=j.id
 JOIN factory_notebook_homes h ON h.notebook=j.request_json::jsonb->>'repository'
 WHERE j.id=$1 AND NOT j.cancellation_requested AND c.generation=$2 AND c.owner_token=$3 AND c.worker_id=$4 AND c.boot_id=$5
 AND c.harness_json::jsonb->>'working_notes'='true'
 AND NOT EXISTS(SELECT FROM factory_removed_note_copies WHERE job_id=$1 AND generation=$2)
 AND h.home='database' AND h.state='ready' FOR `+home+` OF h`, a.JobID, a.Generation, a.OwnerToken, a.WorkerID, a.BootID).Scan(&notebook, &submitter, &thread)
	if err != nil {
		return err
	}
	rule, canRead, err := s.workReader(ctx, tx, thread, submitter, notebook)
	if err != nil || !canRead(submitter) || rule.people != nil && !rule.people.IsAdmin(submitter) && !rule.people.IsEnabled(submitter) {
		return ErrStaleAttempt
	}
	if err := do(tx, notebook); err != nil {
		return err
	}
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_rest_worker_ownership
 WHERE job_id=$1 AND generation=$2 AND lease_until>clock_timestamp())`, a.JobID, a.Generation).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return ErrStaleAttempt
	}
	return tx.Commit()
}

// workReader returns who may see the notes that a run changes. Without a ticket that is only the person who started it,
// while they have an account and may still open the notebook.
func (s *PostgresStore) workReader(ctx context.Context, tx *sql.Tx, thread sql.NullString, submitter, notebook string) (projectRule, func(string) bool, error) {
	if thread.Valid {
		return s.threadReader(ctx, tx, thread.String, true)
	}
	rule, err := s.readProjectRule(ctx, tx)
	return rule, func(person string) bool {
		return err == nil && person != "" && person == submitter && rule.mayOpen(person, notebook) &&
			(rule.people == nil || rule.people.IsAdmin(person) || rule.people.IsEnabled(person))
	}, err
}

// DropNotes removes what a run without a ticket proposed, once its changes are suggestions or unwanted.
func (s *PostgresStore) DropNotes(ctx context.Context, job, notebook string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM factory_note_snapshots WHERE job_id=$1 AND notebook=$2 AND thread_id IS NULL`, job, notebook)
	return err
}

// DropEndedNotes removes the copies without a ticket that nobody can use any more: the run failed, was stopped or lost its
// Worker, or the changes are suggestions already or unwanted. It can run at any time, and again.
func (s *PostgresStore) DropEndedNotes(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const ended = `s.thread_id IS NULL AND (j.status IN ('failed','canceled')
 OR j.status='running' AND NOT (o.generation=s.generation AND o.lease_until>clock_timestamp())
 OR EXISTS(SELECT FROM factory_live_delegations d WHERE d.job_id=s.job_id AND d.status IN ('done','failed','cancelled')))`
	// A Worker can hand in its work while this runs. The locks are taken in the order that a finish takes them, and work
	// that is locked waits for the next time. The second statement decides on what the finish left behind.
	var jobs string
	if err := tx.QueryRowContext(ctx, `WITH locked AS MATERIALIZED (SELECT s.job_id FROM factory_note_snapshots s JOIN factory_jobs j ON j.id=s.job_id
 JOIN factory_rest_worker_ownership o ON o.job_id=j.id WHERE `+ended+` FOR UPDATE OF j,o,s SKIP LOCKED)
 SELECT COALESCE(array_agg(job_id),'{}')::text FROM locked`).Scan(&jobs); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM factory_note_snapshots s USING factory_jobs j,factory_rest_worker_ownership o
 WHERE j.id=s.job_id AND o.job_id=j.id AND s.job_id=ANY($1::text[]) AND `+ended, jobs); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *PostgresStore) CheckWorkingNotes(ctx context.Context, a AttemptHandle) error {
	return s.workingNotes(ctx, a, func(*sql.Tx, string) error { return nil })
}

// The shared home lock excludes changeNotebook until both directories are pinned.
func pinNotes(ctx context.Context, tx *sql.Tx, a AttemptHandle, notebook string) error {
	result, err := tx.ExecContext(ctx, `INSERT INTO factory_note_snapshots(job_id,generation,notebook,thread_id)
 VALUES($1,$2,$3,COALESCE((SELECT thread_id FROM factory_thread_jobs WHERE job_id=$1),(SELECT thread_id FROM factory_agent_replies WHERE job_id=$1))) ON CONFLICT DO NOTHING`, a.JobID, a.Generation, notebook)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return err
	}
	for _, q := range []struct {
		sql   string
		limit int
	}{
		{`INSERT INTO factory_note_snapshot_pages SELECT $1,$2,id,version,path FROM factory_notes WHERE notebook=$3 AND deleted_us IS NULL LIMIT $4`, projectsfolder.MaxNotebookPages},
		{`INSERT INTO factory_note_snapshot_pictures SELECT $1,$2,object_key FROM factory_note_files WHERE notebook=$3 AND kind='picture' AND state='ready' LIMIT $4`, projectsfolder.MaxNotebookPictures},
	} {
		result, err := tx.ExecContext(ctx, q.sql, a.JobID, a.Generation, notebook, q.limit+1)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n > int64(q.limit) {
			return projectsfolder.ErrNotebookFull
		}
	}
	return nil
}

const snapshotPictures = `object_key IN (SELECT object_key FROM factory_note_snapshot_pictures WHERE job_id=$1 AND generation=$2)`

// Only the latest earlier successful proposal with changes in this ticket can
// be carried forward. A decision hides it, not a reason to revive an older one.
func (s *PostgresStore) PreviousNotes(ctx context.Context, a AttemptHandle, previous, cursor, file string, before bool) (pages []ScannedNote, pictures []NoteFile, more bool, err error) {
	err = s.workingNotes(ctx, a, func(tx *sql.Tx, notebook string) error {
		var job string
		var gen int64
		var settled bool
		err := tx.QueryRowContext(ctx, `SELECT s.job_id,s.generation,s.decision IS NOT NULL FROM factory_thread_jobs now
 JOIN factory_thread_jobs past ON past.thread_id=now.thread_id AND past.position<now.position
 JOIN factory_note_snapshots s ON s.job_id=past.job_id JOIN factory_jobs j ON j.id=s.job_id
 JOIN factory_rest_worker_ownership o ON o.job_id=s.job_id AND o.generation=s.generation
 WHERE now.job_id=$1 AND s.notebook=$2 AND s.complete AND j.status='succeeded'
 AND (EXISTS(SELECT FROM factory_note_proposals r WHERE r.job_id=s.job_id AND r.generation=s.generation)
 OR EXISTS(SELECT FROM factory_note_proposal_pictures r WHERE r.job_id=s.job_id AND r.generation=s.generation))
 ORDER BY past.position DESC LIMIT 1 FOR SHARE OF s`, a.JobID, notebook).Scan(&job, &gen, &settled)
		if err != nil || job != previous {
			return ErrStaleAttempt
		}
		if settled {
			return projectsfolder.ErrResultMissing
		}
		if file != "" {
			f := NoteFile{Name: file, Kind: NotePicture}
			err := tx.QueryRowContext(ctx, `SELECT object_key,size_bytes,sha256 FROM factory_note_proposal_pictures WHERE job_id=$1 AND generation=$2 AND name=$3 AND stored`, job, gen, file).Scan(&f.Key, &f.Size, &f.SHA256)
			pictures = []NoteFile{f}
			return err
		}
		if cursor == "" && !before {
			pictures, err = proposalPictures(ctx, tx, job, gen, notebook)
			if err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT path,body FROM (
 SELECT CASE WHEN $4 THEN p.path ELSE r.path END AS path,CASE WHEN $4 THEN b.body ELSE COALESCE(r.body,b.body) END AS body
 FROM factory_note_proposals r LEFT JOIN factory_note_snapshot_pages p USING(job_id,generation,note_id)
 LEFT JOIN factory_note_versions v ON v.note_id=p.note_id AND v.version=p.version
 LEFT JOIN factory_note_versions b ON b.note_id=v.note_id AND b.version=v.body_version
 WHERE r.job_id=$1 AND r.generation=$2 AND r.operation<>CASE WHEN $4 THEN 'create' ELSE 'remove' END) changes
 WHERE path COLLATE "C">$3 ORDER BY path COLLATE "C"`, job, gen, cursor, before)
		if err != nil {
			return err
		}
		defer rows.Close()
		size := 0
		for rows.Next() {
			var page ScannedNote
			var text string
			if err := rows.Scan(&page.Path, &text); err != nil {
				return err
			}
			size += len(text)
			if size > 512<<10 {
				more = true
				break
			}
			page.Text = &text
			pages = append(pages, page)
		}
		return rows.Err()
	})
	return
}

func (s *PostgresStore) WorkingCopy(ctx context.Context, a AttemptHandle, after string) (pages []ScannedNote, pictures []NoteFile, more bool, err error) {
	err = s.workingNotes(ctx, a, func(tx *sql.Tx, notebook string) error {
		if err := pinNotes(ctx, tx, a, notebook); err != nil {
			return err
		}
		if after == "" {
			var err error
			pictures, err = queryNoteFiles(ctx, tx, snapshotPictures+` ORDER BY name COLLATE "C"`, a.JobID, a.Generation)
			if err != nil {
				return err
			}
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.note_id,p.version,p.path,b.body,v.created_us FROM factory_note_snapshot_pages p
 JOIN factory_note_versions v USING(note_id,version)`+versionText+` WHERE p.job_id=$1 AND p.generation=$2 AND p.path COLLATE "C">$3 ORDER BY p.path COLLATE "C"`, a.JobID, a.Generation, after)
		if err != nil {
			return err
		}
		defer rows.Close()
		size := 0
		for rows.Next() {
			var page ScannedNote
			var us int64
			var body string
			if err := rows.Scan(&page.ID, &page.Version, &page.Path, &body, &us); err != nil {
				return err
			}
			size += len(body)
			if size > 512<<10 {
				more = true
				break
			}
			page.UpdatedAt = time.UnixMicro(us).UTC()
			page.Text = &body
			pages = append(pages, page)
		}
		return rows.Err()
	})
	return
}

// WorkingNote is the path that a note has in the copy of this attempt. It makes the copy when there is none, so that a
// later rename does not count. ErrResultMissing says that the note is not in it.
func (s *PostgresStore) WorkingNote(ctx context.Context, a AttemptHandle, id string) (path string, err error) {
	err = s.workingNotes(ctx, a, func(tx *sql.Tx, notebook string) error {
		if err := pinNotes(ctx, tx, a, notebook); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT path FROM factory_note_snapshot_pages WHERE job_id=$1 AND generation=$2 AND note_id=$3),'')`, a.JobID, a.Generation, id).Scan(&path)
	})
	if err == nil && path == "" {
		err = projectsfolder.ErrResultMissing
	}
	return
}

func (s *PostgresStore) WorkingPicture(ctx context.Context, a AttemptHandle, name string) (file NoteFile, err error) {
	err = s.workingNotes(ctx, a, func(tx *sql.Tx, _ string) error {
		files, err := queryNoteFiles(ctx, tx, snapshotPictures+` AND name=$3`, a.JobID, a.Generation, name)
		if err != nil {
			return err
		}
		if len(files) != 1 {
			return sql.ErrNoRows
		}
		file = files[0]
		return nil
	})
	return
}

// WorkingSource finds a document that the ticket itself names. The Worker cannot ask for any other.
func (s *PostgresStore) WorkingSource(ctx context.Context, a AttemptHandle, name string) (file NoteFile, err error) {
	err = s.workingNotes(ctx, a, func(tx *sql.Tx, notebook string) error {
		files, err := queryNoteFiles(ctx, tx, `notebook=$1 AND kind='source' AND name=$2 AND state='ready'
 AND EXISTS(SELECT FROM factory_jobs WHERE id=$3 AND request_json::jsonb->>'reply' IS NULL AND request_json::jsonb->'sources' ? $2)`, notebook, name, a.JobID)
		if err != nil {
			return err
		}
		if len(files) != 1 {
			return sql.ErrNoRows
		}
		file = files[0]
		return nil
	})
	return
}

// WorkingResearch returns the notebook that may keep web pages of this attempt: only when a person asked for them.
func (s *PostgresStore) WorkingResearch(ctx context.Context, a AttemptHandle) (notebook string, err error) {
	err = s.workingNotes(ctx, a, func(tx *sql.Tx, name string) error {
		notebook = name
		var asked bool
		err := tx.QueryRowContext(ctx, `SELECT request_json::jsonb->>'reply' IS NULL AND request_json::jsonb->>'web_research' IS NOT DISTINCT FROM 'true' FROM factory_jobs WHERE id=$1`, a.JobID).Scan(&asked)
		if err == nil && !asked {
			err = sql.ErrNoRows
		}
		return err
	})
	return
}

// PublishWebPage makes a stored page part of the notes. A stop or a change of access comes before it, and then the page
// is refused, or after it, but never in between.
func (s *PostgresStore) PublishWebPage(ctx context.Context, a AttemptHandle, file NoteFile) error {
	return s.lockWorkingNotes(ctx, a, `UPDATE`, func(tx *sql.Tx, notebook string) error {
		if file.Notebook != notebook || file.Kind != NoteSource {
			return errFileState
		}
		return publishNoteFile(ctx, tx, file)
	})
}

type ProposedNote struct {
	ID        string `json:"id,omitempty"`
	Operation string `json:"operation"`
	Path      string `json:"path,omitempty"`
	Text      []byte `json:"text"`
}

// Keep the Worker finish request small and derive both sides of each rename
// from the accepted snapshot, without looking at today's names.
func proposalEvidence(ctx context.Context, tx *sql.Tx, a AttemptHandle, e *VerificationEvidence) (bool, error) {
	var complete bool
	err := tx.QueryRowContext(ctx, `SELECT complete FROM factory_note_snapshots WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation).Scan(&complete)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !complete {
		return false, ErrInvalidTransition
	}
	rows, err := tx.QueryContext(ctx, `SELECT path COLLATE "C",false FROM factory_note_proposals WHERE job_id=$1 AND generation=$2
 UNION SELECT p.path,false FROM factory_note_snapshot_pages p JOIN factory_note_proposals r USING(job_id,generation,note_id)
 WHERE job_id=$1 AND generation=$2 AND operation='rename'
 UNION SELECT 'pages/'||name,true FROM factory_note_proposal_pictures WHERE job_id=$1 AND generation=$2 AND stored ORDER BY 1`, a.JobID, a.Generation)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	e.Changes, e.ChangesTruncated = nil, false
	for rows.Next() {
		var f ChangedFile
		if err := rows.Scan(&f.Path, &f.Binary); err != nil {
			return false, err
		}
		e.Changes = append(e.Changes, f)
	}
	return true, rows.Err()
}

// Only the Controller can store more than MaxChangedFiles, never a Worker.
func validStoredEvidence(e VerificationEvidence) bool {
	if len(e.Changes) > MaxChangedFiles {
		if e.ChangesTruncated || len(e.Changes) > 2*projectsfolder.MaxNotebookPages+projectsfolder.MaxNotebookPictures {
			return false
		}
		for _, f := range e.Changes {
			if !projectsfolder.ValidPagePath(f.Path) && !(strings.HasPrefix(f.Path, "pages/") && projectsfolder.ValidPictureName(strings.TrimPrefix(f.Path, "pages/"))) {
				return false
			}
		}
		e.Changes = nil
	}
	return validateVerificationEvidence(e) == nil
}

type NoteResult struct {
	Change  *ProposedNote `json:"change,omitempty"`
	Changes *int          `json:"changes,omitempty"`
	Files   *int          `json:"files,omitempty"`
}

var ErrNoteResult = errors.New("invalid or conflicting note proposal")

func (s *PostgresStore) SubmitNotes(ctx context.Context, a AttemptHandle, result NoteResult) error {
	return s.lockWorkingNotes(ctx, a, `UPDATE`, func(tx *sql.Tx, notebook string) error {
		if err := rejectReplyWrite(ctx, tx, a.JobID); err != nil {
			return err
		}
		var complete bool
		var count int
		err := tx.QueryRowContext(ctx, `SELECT complete,(SELECT count(*) FROM factory_note_proposals WHERE job_id=$1 AND generation=$2) FROM factory_note_snapshots WHERE job_id=$1 AND generation=$2 AND notebook=$3`, a.JobID, a.Generation, notebook).Scan(&complete, &count)
		if err != nil {
			return err
		}
		c := result.Change
		if c == nil {
			var files, unfinished int
			if err := tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER (WHERE NOT stored) FROM factory_note_proposal_pictures WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation).Scan(&files, &unfinished); err != nil {
				return err
			}
			if result.Changes == nil || *result.Changes != count || result.Files == nil || *result.Files != files || unfinished != 0 {
				return ErrNoteResult
			}
			if complete {
				return nil
			}
			paths, err := proposalPaths(ctx, tx, a, true)
			if err != nil {
				return err
			}
			for i, path := range paths {
				for _, other := range paths[:i] {
					if projectsfolder.SamePageFile(path, other) {
						return ErrNoteResult
					}
				}
			}
			_, err = tx.ExecContext(ctx, `UPDATE factory_note_snapshots SET complete=true WHERE job_id=$1 AND generation=$2`, a.JobID, a.Generation)
			return err
		}
		if complete || result.Changes != nil || result.Files != nil {
			return ErrNoteResult
		}
		// A reply may be lost after commit, even for the last allowed change.
		var same bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM factory_note_proposals WHERE job_id=$1 AND generation=$2
 AND COALESCE(note_id,'')=$3 AND operation=$4 AND CASE WHEN operation IN ('edit','remove') THEN '' ELSE path END=$5
 AND body IS NOT DISTINCT FROM CASE WHEN $6 THEN NULL ELSE $7::text END)`, a.JobID, a.Generation, c.ID, c.Operation, c.Path, c.Text == nil, string(c.Text)).Scan(&same); err != nil || same {
			return err
		}
		if count >= projectsfolder.MaxNotebookPages {
			return ErrNoteResult
		}
		if err := preventImportUndo(ctx, tx, notebook); err != nil {
			return err
		}
		return addProposal(ctx, tx, a, *c)
	})
}

// A rename can target a snapshot page that a later change moves or removes.
func proposalPaths(ctx context.Context, tx *sql.Tx, a AttemptHandle, includeUnchanged bool) ([]string, error) {
	return queryNames(ctx, tx, `SELECT p.path FROM factory_note_snapshot_pages p WHERE job_id=$1 AND generation=$2 AND $3
 AND NOT EXISTS(SELECT FROM factory_note_proposals r WHERE r.job_id=$1 AND r.generation=$2 AND r.note_id=p.note_id)
 UNION ALL SELECT path FROM factory_note_proposals WHERE job_id=$1 AND generation=$2 AND operation<>'remove'`, a.JobID, a.Generation, includeUnchanged)
}

func addProposal(ctx context.Context, tx *sql.Tx, a AttemptHandle, c ProposedNote) error {
	if (c.Operation == "create") != (c.ID == "") || checkNoteText(string(c.Text)) != nil {
		return ErrNoteResult
	}
	var original string
	if c.ID != "" {
		err := tx.QueryRowContext(ctx, `SELECT path FROM factory_note_snapshot_pages p WHERE job_id=$1 AND generation=$2 AND note_id=$3
 AND NOT EXISTS(SELECT FROM factory_note_proposals WHERE job_id=$1 AND generation=$2 AND note_id=$3)`, a.JobID, a.Generation, c.ID).Scan(&original)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNoteResult
		}
		if err != nil {
			return err
		}
	}
	switch c.Operation {
	case "create", "rename":
		if c.Operation == "create" && c.Text == nil || c.Path == original {
			return ErrNoteResult
		}
		paths, err := proposalPaths(ctx, tx, a, c.Operation == "create")
		if err != nil {
			return err
		}
		if checkNoteName(c.Path, paths) != nil {
			return ErrNoteResult
		}
	case "edit", "remove":
		if c.Path != "" || (c.Operation == "edit") != (c.Text != nil) {
			return ErrNoteResult
		}
		c.Path = original
	default:
		return ErrNoteResult
	}
	var body *string
	if c.Text != nil {
		v := string(c.Text)
		body = &v
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO factory_note_proposals(job_id,generation,note_id,operation,path,body) VALUES($1,$2,NULLIF($3,''),$4,$5,$6)`, a.JobID, a.Generation, c.ID, c.Operation, c.Path, body)
	return err
}

// Current is nil for a removed note. For a creation it names a conflicting occupant, if any.
type ReviewNote struct {
	ID, Operation, Path string
	Original, Current   *NoteContent
	Occupied            *NoteContent
	Proposed            *string
}
type NoteContent struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Text    string `json:"text"`
	Version int64  `json:"version"`
}

// Only a successful replacement with actual changes supersedes a pending review.
const latestChangedNotes = `SELECT DISTINCT ON (m.thread_id) s.job_id,s.decision
 FROM factory_note_snapshots s JOIN factory_rest_worker_ownership o USING(job_id,generation)
 JOIN factory_jobs j ON j.id=s.job_id JOIN factory_thread_jobs m ON m.job_id=s.job_id
 WHERE s.notebook=$2 AND s.complete AND j.status='succeeded'
 AND (EXISTS(SELECT FROM factory_note_proposals p WHERE (p.job_id,p.generation)=(s.job_id,s.generation))
 OR EXISTS(SELECT FROM factory_note_proposal_pictures p WHERE (p.job_id,p.generation)=(s.job_id,s.generation)))
 ORDER BY m.thread_id,m.position DESC`

func (s *PostgresStore) WaitingNotes(ctx context.Context, notebook string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT left(job_id,$1) FROM (`+latestChangedNotes+`) latest WHERE decision IS NULL`, 8, notebook)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// Only the attempt that finished the job can supply a review. Never fall back to an older complete copy.
const reviewSnapshot = ` FROM factory_note_snapshots s
 JOIN factory_rest_worker_ownership o USING(job_id,generation)
 JOIN factory_jobs j ON j.id=s.job_id
 JOIN factory_notebook_homes h ON h.notebook=s.notebook
 WHERE s.job_id=$1 AND s.notebook=$2 AND s.complete AND j.status='succeeded'
 AND h.home='database' AND h.state='ready'
 AND (s.decision IS NOT NULL OR NOT EXISTS (SELECT FROM factory_thread_jobs earlier
 JOIN factory_thread_jobs later ON earlier.thread_id=later.thread_id AND earlier.position<later.position
 JOIN (` + latestChangedNotes + `) latest ON latest.job_id=later.job_id WHERE earlier.job_id=s.job_id))`

func (s *PostgresStore) ReviewProposal(ctx context.Context, job, notebook, person string) ([]ReviewNote, []NoteFile, *NoteReceipt, error) {
	return s.noteProposal(ctx, job, 0, notebook, person)
}

// checkTicketless refuses work without a ticket to everyone but the person who started it. The caller checks who may
// open a ticket.
func (s *PostgresStore) checkTicketless(ctx context.Context, tx *sql.Tx, job, notebook, person string) error {
	var thread sql.NullString
	var submitter string
	err := tx.QueryRowContext(ctx, `SELECT s.thread_id,j.submitter`+reviewSnapshot, job, notebook).Scan(&thread, &submitter)
	if err != nil || thread.Valid {
		return err
	}
	if _, read, err := s.workReader(ctx, tx, thread, submitter, notebook); err != nil {
		return err
	} else if !read(person) {
		return sql.ErrNoRows
	}
	return nil
}

func (s *PostgresStore) ReviewPicture(ctx context.Context, job, notebook, person, name string, before bool) (file NoteFile, err error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return file, err
	}
	defer tx.Rollback()
	if err := s.checkTicketless(ctx, tx, job, notebook, person); err != nil {
		return file, err
	}
	// A new picture cannot replace one in the snapshot.
	err = tx.QueryRowContext(ctx, `WITH review AS (SELECT s.job_id,s.generation`+reviewSnapshot+`)
 SELECT object_key,name,size_bytes,sha256 FROM review JOIN factory_note_proposal_pictures USING(job_id,generation)
 WHERE name=$3 AND stored AND NOT $4
 UNION ALL SELECT object_key,name,size_bytes,sha256 FROM review JOIN factory_note_snapshot_pictures USING(job_id,generation)
 JOIN factory_note_files USING(object_key) WHERE name=$3`, job, notebook, name, before).Scan(&file.Key, &file.Name, &file.Size, &file.SHA256)
	return
}

// NoteProposal asks nobody who reads, so it leaves out work without a ticket, which is one person's alone.
func (s *PostgresStore) NoteProposal(ctx context.Context, job string, generation int64) ([]ReviewNote, []NoteFile, error) {
	notes, files, _, err := s.noteProposal(ctx, job, generation, "", "")
	return notes, files, err
}

func (s *PostgresStore) noteProposal(ctx context.Context, job string, generation int64, notebook, person string) ([]ReviewNote, []NoteFile, *NoteReceipt, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, nil, nil, err
	}
	defer tx.Rollback()
	var saved *string
	if notebook != "" {
		if err := s.checkTicketless(ctx, tx, job, notebook, person); err != nil {
			return nil, nil, nil, err
		}
		err = tx.QueryRowContext(ctx, `SELECT s.generation,s.decision`+reviewSnapshot, job, notebook).Scan(&generation, &saved)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT notebook FROM factory_note_snapshots WHERE job_id=$1 AND generation=$2 AND complete AND thread_id IS NOT NULL`, job, generation).Scan(&notebook)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	if saved != nil {
		var result NoteReceipt
		err = json.Unmarshal([]byte(*saved), &result)
		return nil, nil, &result, err
	}
	notes, files, err := loadProposal(ctx, tx, job, generation, notebook)
	return notes, files, nil, err
}

func loadProposal(ctx context.Context, tx *sql.Tx, job string, generation int64, notebook string) ([]ReviewNote, []NoteFile, error) {
	rows, err := tx.QueryContext(ctx, `SELECT COALESCE(r.note_id,''),r.operation,r.path,r.body,p.version,p.path,b.body FROM factory_note_proposals r
 LEFT JOIN factory_note_snapshot_pages p USING(job_id,generation,note_id)
 LEFT JOIN factory_note_versions v ON v.note_id=p.note_id AND v.version=p.version
 LEFT JOIN factory_note_versions b ON b.note_id=v.note_id AND b.version=v.body_version WHERE r.job_id=$1 AND r.generation=$2 ORDER BY r.path`, job, generation)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var changes []ReviewNote
	for rows.Next() {
		var r ReviewNote
		var version *int64
		var path, body *string
		if err := rows.Scan(&r.ID, &r.Operation, &r.Path, &r.Proposed, &version, &path, &body); err != nil {
			return nil, nil, err
		}
		if r.ID != "" {
			r.Original = &NoteContent{r.ID, *path, *body, *version}
			if r.Operation == "rename" && r.Proposed == nil {
				r.Proposed = body
			}
		}
		changes = append(changes, r)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	current, err := tx.QueryContext(ctx, `SELECT n.id,n.path,b.body,n.version`+presentNotes, notebook)
	if err != nil {
		return nil, nil, err
	}
	defer current.Close()
	// A swap is not a name collision when considering the whole proposal.
	vacated := make(map[string]bool)
	for _, r := range changes {
		if r.Operation == "rename" || r.Operation == "remove" {
			vacated[r.ID] = true
		}
	}
	for current.Next() {
		var n NoteContent
		if err := current.Scan(&n.ID, &n.Path, &n.Text, &n.Version); err != nil {
			return nil, nil, err
		}
		for i, r := range changes {
			if n.ID == r.ID || r.ID == "" && projectsfolder.SamePageFile(n.Path, r.Path) {
				changes[i].Current = &n
			} else if r.Operation == "rename" && !vacated[n.ID] && projectsfolder.SamePageFile(n.Path, r.Path) {
				changes[i].Occupied = &n
			}
		}
	}
	if err := current.Err(); err != nil {
		return nil, nil, err
	}
	pictures, err := proposalPictures(ctx, tx, job, generation, notebook)
	return changes, pictures, err
}

func proposalPictures(ctx context.Context, tx *sql.Tx, job string, generation int64, notebook string) ([]NoteFile, error) {
	rows, err := tx.QueryContext(ctx, `SELECT object_key,name,size_bytes,sha256 FROM factory_note_proposal_pictures WHERE job_id=$1 AND generation=$2 AND stored ORDER BY name COLLATE "C"`, job, generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pictures []NoteFile
	for rows.Next() {
		f := NoteFile{Notebook: notebook, Kind: NotePicture}
		if err := rows.Scan(&f.Key, &f.Name, &f.Size, &f.SHA256); err != nil {
			return nil, err
		}
		f.MediaType = projectsfolder.PictureContentType(f.Name)
		pictures = append(pictures, f)
	}
	return pictures, rows.Err()
}
