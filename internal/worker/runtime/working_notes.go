package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
	"github.com/leehosanganson/factory/internal/sandbox"
	"github.com/leehosanganson/factory/internal/workflow"
)

var (
	errWorkingDocument = errors.New("document unavailable")
	errWorkingAccess   = errors.New("notes no longer open to this ticket")
	errWorkingStart    = errors.New("Factory could not check that this ticket may still use these notes. The agent did not start.")
	errWorkingCopy     = errors.New("Factory could not copy every note and picture. The agent did not start.")
	errWorkingFile     = errors.New("Only ordinary Markdown notes and new pictures in pages/ are supported. Check names, sizes and links.")
	errWorkingPicture  = errors.New("Pictures cannot be changed, removed or replaced. Give each new picture a new name.")
	errWorkingResult   = errors.New("Factory could not send all the changes for review. No notes were saved.")
)

type workingPage struct {
	id, text, old string
}

// removeWorkingTree also removes folders that the agent made read-only, as Go's module cache does.
func removeWorkingTree(root string) error {
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(path, 0700)
		}
		return nil
	})
	return os.RemoveAll(root)
}

// The caller supplies a private parent outside the agent's writable tree. Only the
// agent's turn sees the copy; the attempt must stay live through the final counts.
func (c *remoteWorkerClient) runInNotes(ctx context.Context, job remoteWorkerClaim, parent string, readOnly bool, run func(string, *sandbox.NoteReport) error) (result *workingResult, err error) {
	a := job.Attempt
	claim := remoteWorkerClaim{Attempt: a, noteClient: c}
	ids := map[string]string{}
	list, contents, pictures, err := claim.fetchPages(ctx, "", ids, "", false)
	if err != nil {
		return nil, errWorkingCopy
	}
	dir, err := os.MkdirTemp(parent, "working-notes-")
	if err != nil {
		return nil, errWorkingCopy
	}
	// What stays behind goes at the next start. It must not fail work that is already saved.
	defer removeWorkingTree(dir)
	if os.Mkdir(filepath.Join(dir, "pages"), 0700) != nil {
		return nil, errWorkingCopy
	}
	folder, err := os.Open(filepath.Join(dir, "pages"))
	if err != nil {
		return nil, errWorkingCopy
	}
	defer folder.Close()
	pins := sandbox.Notebook{"pages": folder}
	before := map[string]workingPage{}
	for path, body := range contents {
		// Keep the inode alive: deleting a note and creating another can reuse its number.
		f, e := os.OpenFile(filepath.Join(dir, path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, errWorkingCopy
		}
		defer f.Close()
		if _, e = f.WriteString(body); e != nil {
			return nil, errWorkingCopy
		}
		pins[path] = f
		before[path] = workingPage{id: ids[path], text: body}
	}
	for _, picture := range list.Pictures {
		data, e := claim.databasePicture(ctx, projectPicture{Picture: picture, checksum: pictures[picture.File]}, "")
		if e != nil || os.WriteFile(filepath.Join(dir, "pages", picture.File), data, 0600) != nil {
			return nil, errWorkingCopy
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	var report sandbox.NoteReport
	if err = run(dir, &report); err != nil || readOnly {
		return nil, err
	}
	if report.Entries == nil {
		report, err = pins.Collect(dir)
		if err != nil {
			return nil, errWorkingFile
		}
	}
	result, err = scanWorkingNotes(ctx, dir, before, pictures, report)
	if err != nil {
		return nil, err
	}
	result.hide(func(text string) string { return redactWholeSecrets(text, c, job) })
	if err = c.submitWorkingNotes(ctx, a, result); err != nil {
		return nil, err
	}
	return result, nil
}

// Build beside the current copy. Never overlay a pending proposal on today's notes.
func (claim remoteWorkerClaim) previousNotes(ctx context.Context, dir, previous string) (bool, error) {
	root := filepath.Join(dir, projectsfolder.FollowupDirName)
	for _, side := range []string{"before", "after"} {
		list, pages, sums, err := claim.fetchPages(ctx, "", nil, previous, side == "before")
		if errors.Is(err, projectsfolder.ErrResultMissing) {
			return true, os.RemoveAll(root)
		}
		if err != nil || os.MkdirAll(filepath.Join(root, side, "pages"), 0700) != nil {
			return false, errWorkingCopy
		}
		for path, body := range pages {
			if os.WriteFile(filepath.Join(root, side, path), []byte(body), 0400) != nil {
				return false, errWorkingCopy
			}
		}
		for _, p := range list.Pictures {
			data, err := claim.databasePicture(ctx, projectPicture{Picture: p, checksum: sums[p.File]}, previous)
			if err != nil || os.MkdirAll(filepath.Join(root, "pages"), 0700) != nil || os.WriteFile(filepath.Join(root, "pages", p.File), data, 0400) != nil {
				return false, errWorkingCopy
			}
		}
	}
	return false, nil
}

type workingResult struct {
	changes  []restjobs.ProposedNote
	pictures map[string]string
	sources  map[string]string
	files    []restjobs.ChangedFile
	dir      string
	omitted  []string
}

func (r *workingResult) omit(name string) {
	if len(r.omitted) < 12 {
		r.omitted = append(r.omitted, strings.Join(strings.Fields(workflow.TerminalSafeText(strings.ToValidUTF8(name, "?"))), " "))
	} else if len(r.omitted) == 12 {
		r.omitted = append(r.omitted, "...")
	}
}

// hide removes known secrets from the notes. A note or picture with one in its name stays behind.
func (r *workingResult) hide(redact func(string) string) {
	r.changes = slices.DeleteFunc(r.changes, func(change restjobs.ProposedNote) bool {
		if redact(change.Path) == change.Path {
			return false
		}
		r.omit(change.Path)
		return true
	})
	for i, change := range r.changes {
		if clean := redact(string(change.Text)); clean != string(change.Text) {
			r.changes[i].Text = []byte(clean)
		}
	}
	for name := range r.pictures {
		if redact(name) != name {
			delete(r.pictures, name)
			r.omit(name)
		}
	}
}

func (r *workingResult) warning(c *remoteWorkerClient, claim remoteWorkerClaim) string {
	if len(r.omitted) == 0 {
		return ""
	}
	return redactAttemptSecrets("Not included: "+strings.Join(r.omitted, ", "), c, claim)
}

func readWorkingFile(root *os.Root, path string, limit int64) ([]byte, os.FileInfo, error) {
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, errWorkingFile
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, nil, errWorkingFile
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, nil, errWorkingFile
	}
	return data, info, nil
}

func scanWorkingNotes(ctx context.Context, dir string, before map[string]workingPage, pictures map[string]string, report sandbox.NoteReport) (*workingResult, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, errWorkingFile
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errWorkingFile
	}
	defer root.Close()
	result := &workingResult{dir: dir, pictures: map[string]string{}, sources: map[string]string{}}
	claims := map[string]int{}
	for _, entry := range report.Entries {
		claims[entry.Original]++
	}
	for _, path := range report.Linked {
		claims[path]++
	}
	entries := report.Entries
	after := map[string]workingPage{}
	seen := map[string]bool{}
	changed := map[string]restjobs.ChangedFile{}
	// Existing notes, also renamed ones, take precedence over extra files at the size or name limit.
	rank := func(e sandbox.NoteEntry) int {
		switch {
		case before[e.Path].id != "":
			return 0
		case before[e.Original].id != "":
			return 1
		}
		return 2
	}
	slices.SortStableFunc(entries, func(a, b sandbox.NoteEntry) int { return rank(a) - rank(b) })
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		path, old := entry.Path, entry.Original
		if claims[old] != 1 || before[old].id == "" {
			old = ""
		}
		name, inPages := strings.CutPrefix(path, "pages/")
		if !inPages {
			if path != "pages" && path != ".git" {
				result.omit(path)
			}
			continue
		}
		_, existing := before[path]
		if old == "" && !existing && projectsfolder.ValidPictureName(name) {
			if entry.SHA256 != "" && pictures[name] == entry.SHA256 {
				seen[name] = true
				continue
			}
			data, _, err := readWorkingFile(root, entry.Source, projectsfolder.MaxPictureBytes)
			sum := fmt.Sprintf("%x", sha256.Sum256(data))
			if original, ok := pictures[name]; ok {
				seen[name] = err == nil && original == sum
				continue
			}
			if err != nil || hasNoteName(pictures, name) || hasNoteName(result.pictures, name) || !projectsfolder.PictureMatchesName(data, name) || len(pictures)+len(result.pictures) >= projectsfolder.MaxNotebookPictures {
				result.omit(name)
				continue
			}
			result.pictures[name] = sum
			result.sources[name] = entry.Source
			changed[path] = restjobs.ChangedFile{Path: path, Binary: true}
			continue
		}
		if !existing && (!projectsfolder.ValidNewPagePath(path) || len(after) >= projectsfolder.MaxNotebookPages || hasNoteName(after, path)) {
			result.omit(name)
			continue
		}
		data, _, err := readWorkingFile(root, entry.Source, projectsfolder.MaxPageBytes)
		if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			if existing || old != "" {
				return nil, fmt.Errorf("Factory could not safely read the note %s.", name)
			}
			result.omit(name)
			continue
		}
		after[path] = workingPage{text: string(data), old: old}
	}
	for _, name := range slices.Sorted(maps.Keys(pictures)) {
		if !seen[name] {
			result.omit(name + " (existing pictures cannot be changed)")
		}
	}
	return result.comparePages(before, after, changed, claims)
}

func (result *workingResult) comparePages(before, after map[string]workingPage, changed map[string]restjobs.ChangedFile, claims map[string]int) (*workingResult, error) {
	// Match all moves first, including cycles, then edits to the same file.
	// A new path without a matching file identity is never guessed from the text. A path that stayed is the same note:
	// many tools save by writing another file over it.
	for path, page := range after {
		for old, original := range before {
			if old == path || page.old != old {
				continue
			}
			if !projectsfolder.ValidNewPagePath(path) {
				return nil, errWorkingFile
			}
			result.changes = append(result.changes, restjobs.ProposedNote{Operation: "rename", ID: original.id, Path: path, Text: []byte(page.text)})
			changed[old] = restjobs.ChangedFile{Path: old}
			changed[path] = restjobs.ChangedFile{Path: path}
			delete(before, old)
			delete(after, path)
			break
		}
	}
	for path, original := range before {
		page, ok := after[path]
		ok = ok && (page.old == path || page.old == "" && claims[path] == 0)
		change := restjobs.ProposedNote{Operation: "remove", ID: original.id}
		if !ok {
			// Still linked somewhere (for example in a subfolder) is not a removal.
			if claims[path] == 1 {
				result.omit(filepath.Base(path))
				continue
			}
		} else {
			delete(after, path)
			if original.text == page.text {
				continue
			}
			change.Operation = "edit"
			change.Text = []byte(page.text)
		}
		result.changes = append(result.changes, change)
		changed[path] = restjobs.ChangedFile{Path: path}
	}
	for path, page := range after {
		if !projectsfolder.ValidNewPagePath(path) {
			return nil, errWorkingFile
		}
		result.changes = append(result.changes, restjobs.ProposedNote{Operation: "create", Path: path, Text: []byte(page.text)})
		changed[path] = restjobs.ChangedFile{Path: path}
	}
	for _, path := range slices.Sorted(maps.Keys(changed)) {
		result.files = append(result.files, changed[path])
	}
	if len(result.changes) > projectsfolder.MaxNotebookPages {
		return nil, errors.New("Too many note changes to send for review.")
	}
	return result, nil
}

type workingPiece struct {
	Upload string `json:"upload"`
	File   string `json:"file"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
	Offset int    `json:"offset"`
	Data   []byte `json:"data"`
	Done   bool   `json:"done"`
}

func (c *remoteWorkerClient) submitWorkingNotes(ctx context.Context, a remoteWorkerAttempt, result *workingResult) error {
	// Bound retries across the entire hand-in, including picture restarts.
	retries := 5
	restart := errors.New("restart picture")
	send := func(change restjobs.NoteResult, picture *workingPiece) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		request := struct {
			remoteWorkerAttemptRequest
			restjobs.NoteResult
			Picture *workingPiece `json:"picture,omitempty"`
		}{liveAttemptRequest(a), change, picture}
		var reply struct {
			Accepted bool `json:"accepted"`
		}
		for {
			status, err := c.do(ctx, http.MethodPost, remoteAttemptPath(a.JobID, "note-result"), request, &reply)
			if err == nil && status == http.StatusOK && reply.Accepted {
				return nil
			}
			if retries == 0 {
				return errWorkingResult
			}
			retries--
			// Partial uploads are process-local. Reuse the reservation and checksum.
			if picture != nil && picture.Offset > 0 && status == http.StatusConflict {
				return restart
			}
			var retryable remoteWorkerRetryableError
			if !errors.As(err, &retryable) || !waitRemoteWorkerRetry(ctx) {
				return errWorkingResult
			}
		}
	}
	for _, change := range result.changes {
		if err := send(restjobs.NoteResult{Change: &change}, nil); err != nil {
			return err
		}
	}
	// Read again rather than keeping as many as 500 pictures in memory.
	if len(result.pictures) > 0 {
		root, err := os.OpenRoot(result.dir)
		if err != nil {
			return errWorkingFile
		}
		defer root.Close()
		for name, sum := range result.pictures {
			data, _, err := readWorkingFile(root, result.sources[name], projectsfolder.MaxPictureBytes)
			if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != sum {
				return errWorkingPicture
			}
			var id [16]byte
			rand.Read(id[:])
			piece := workingPiece{File: name, Size: len(data), SHA256: sum, Upload: fmt.Sprintf("%x", id)}
			for piece.Offset < len(data) {
				end := min(piece.Offset+projectsfolder.MaxPictureChunkBytes, len(data))
				piece.Data = data[piece.Offset:end]
				piece.Done = end == len(data)
				if err = send(restjobs.NoteResult{}, &piece); err == restart {
					piece.Offset = 0
					continue
				} else if err != nil {
					return err
				}
				piece.Offset = end
			}
		}
	}
	changes, files := len(result.changes), len(result.pictures)
	return send(restjobs.NoteResult{Changes: &changes, Files: &files}, nil)
}
