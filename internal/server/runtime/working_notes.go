package runtime

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/projectsfolder"
)

var (
	errWorkingCopy    = errors.New("Factory could not copy every note and picture. The agent did not start.")
	errWorkingFile    = errors.New("Only ordinary Markdown notes and new pictures in pages/ are supported. Check names, sizes and links.")
	errWorkingPicture = errors.New("Pictures cannot be changed, removed or replaced. Give each new picture a new name.")
	errWorkingResult  = errors.New("Factory could not send all the changes for review. No notes were saved.")
)

type workingPage struct {
	id, text string
	info     os.FileInfo
}

// The caller supplies a private parent outside the agent's writable tree. Only the
// agent's turn sees the copy; the attempt must stay live through the final counts.
func (c *remoteWorkerClient) withWorkingNotes(ctx context.Context, a remoteWorkerAttempt, parent string, run func(string) error) (files []restjobs.ChangedFile, err error) {
	claim := remoteWorkerClaim{Attempt: a, noteClient: c}
	ids := map[string]string{}
	list, contents, pictures, err := claim.fetchPages(ctx, "", ids)
	if err != nil {
		return nil, errWorkingCopy
	}
	dir, err := os.MkdirTemp(parent, "working-notes-")
	if err != nil {
		return nil, errWorkingCopy
	}
	defer func() {
		if os.RemoveAll(dir) != nil {
			err = errors.New("Factory could not remove the temporary notes.")
		}
	}()
	if os.Mkdir(filepath.Join(dir, "pages"), 0700) != nil {
		return nil, errWorkingCopy
	}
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
		info, e := f.Stat()
		if e != nil {
			return nil, errWorkingCopy
		}
		before[path] = workingPage{ids[path], body, info}
	}
	for _, picture := range list.Pictures {
		data, e := claim.databasePicture(ctx, projectPicture{Picture: picture, checksum: pictures[picture.File]})
		if e != nil || os.WriteFile(filepath.Join(dir, "pages", picture.File), data, 0600) != nil {
			return nil, errWorkingCopy
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = run(dir); err != nil {
		return nil, err
	}
	result, err := scanWorkingNotes(ctx, dir, before, pictures)
	if err != nil {
		return nil, err
	}
	if err = c.submitWorkingNotes(ctx, a, result); err != nil {
		return nil, err
	}
	return result.files, nil
}

type workingResult struct {
	changes  []restjobs.ProposedNote
	pictures map[string]string
	files    []restjobs.ChangedFile
	dir      string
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

func scanWorkingNotes(ctx context.Context, dir string, before map[string]workingPage, pictures map[string]string) (*workingResult, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, errWorkingFile
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errWorkingFile
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, errWorkingFile
	}
	for _, entry := range entries {
		// Git metadata is not a note. Never run Git or trust its index or ignore rules.
		if !entry.IsDir() || entry.Name() != "pages" && entry.Name() != ".git" {
			return nil, errWorkingFile
		}
	}
	pages, err := root.OpenRoot("pages")
	if err != nil {
		return nil, errWorkingFile
	}
	defer pages.Close()
	entries, err = fs.ReadDir(pages.FS(), ".")
	if err != nil {
		return nil, errWorkingFile
	}
	after := map[string]workingPage{}
	seen := map[string]bool{}
	changed := map[string]restjobs.ChangedFile{}
	result := &workingResult{dir: dir, pictures: map[string]string{}}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		name := entry.Name()
		path := "pages/" + name
		if !entry.Type().IsRegular() {
			return nil, errWorkingFile
		}
		if projectsfolder.ValidPictureName(name) {
			data, _, err := readWorkingFile(pages, name, projectsfolder.MaxPictureBytes)
			if err != nil {
				return nil, err
			}
			sum := fmt.Sprintf("%x", sha256.Sum256(data))
			if original, ok := pictures[name]; ok {
				if original != sum {
					return nil, errWorkingPicture
				}
				seen[name] = true
				continue
			}
			if hasNoteName(pictures, name) || hasNoteName(result.pictures, name) {
				return nil, errWorkingPicture
			}
			if !projectsfolder.PictureMatchesName(data, name) || len(pictures)+len(result.pictures) >= projectsfolder.MaxNotebookPictures {
				return nil, errWorkingFile
			}
			result.pictures[name] = sum
			changed[path] = restjobs.ChangedFile{Path: path, Binary: true}
			continue
		}
		if !projectsfolder.ValidPagePath(path) || len(after) >= projectsfolder.MaxNotebookPages {
			return nil, errWorkingFile
		}
		if hasNoteName(after, path) {
			return nil, errWorkingFile
		}
		data, info, err := readWorkingFile(pages, name, projectsfolder.MaxPageBytes)
		if err != nil || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil, errWorkingFile
		}
		after[path] = workingPage{text: string(data), info: info}
	}
	if len(seen) != len(pictures) {
		return nil, errWorkingPicture
	}
	return result.comparePages(before, after, changed)
}

func (result *workingResult) comparePages(before, after map[string]workingPage, changed map[string]restjobs.ChangedFile) (*workingResult, error) {
	// Match all moves first, including cycles, then edits made by replacing a file.
	// A new path without a matching file identity is never guessed from the text.
	for path, page := range after {
		for old, original := range before {
			if old == path || !os.SameFile(original.info, page.info) {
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
		delete(after, path)
		change := restjobs.ProposedNote{Operation: "remove", ID: original.id}
		if ok {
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
		status, err := c.do(ctx, http.MethodPost, remoteAttemptPath(a.JobID, "note-result"), request, &reply)
		if err != nil || status != http.StatusOK || !reply.Accepted {
			return errWorkingResult
		}
		return nil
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
			data, _, err := readWorkingFile(root, "pages/"+name, projectsfolder.MaxPictureBytes)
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
				if err = send(restjobs.NoteResult{}, &piece); err != nil {
					return err
				}
				piece.Offset = end
			}
		}
	}
	changes, files := len(result.changes), len(result.pictures)
	return send(restjobs.NoteResult{Changes: &changes, Files: &files}, nil)
}
