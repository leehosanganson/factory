package projectsfolder

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	MovePageSize   = 64
	MaxMoveItems   = 20000
	moveUnreadable = "Factory cannot read these files."
	MoveLarge      = "This notebook is too large to move."
	MoveUnfinished = "Finish or cancel the change in progress first."
)

// MoveRequest addresses only a position in this Worker's checked list, never a path or an object ID.
type MoveRequest struct {
	Head   string `json:"head"`
	Index  int    `json:"index"`
	Offset int    `json:"offset"`
	Verify bool   `json:"verify"`
}

type MoveItem struct {
	Path    string   `json:"path"`
	Commit  string   `json:"commit,omitempty"`
	Version *Version `json:"version,omitempty"`
	Removed bool     `json:"removed,omitempty"`
	Skipped bool     `json:"skipped,omitempty"`
	Size    int      `json:"size"`
	SHA256  string   `json:"sha256,omitempty"`
	Data    []byte   `json:"data,omitempty"`
	blob    string
}

type MoveList struct {
	Fingerprint string     `json:"fingerprint,omitempty"`
	Head        string     `json:"head"`
	Items       []MoveItem `json:"items"`
	Pending     bool       `json:"pending,omitempty"`
	More        bool       `json:"more"`
	Verified    bool       `json:"verified,omitempty"`
	Blockers    []string   `json:"blockers,omitempty"`
	Unreadable  []string   `json:"unreadable,omitempty"`
	Skipped     []string   `json:"skipped,omitempty"`
	Changed     []string   `json:"changed,omitempty"`
	Other       []string   `json:"other,omitempty"`
	Waiting     []string   `json:"waiting,omitempty"`
}

type MovePiece struct {
	Data   []byte `json:"data"`
	SHA256 string `json:"sha256"`
}

// MoveReader belongs to the serial notebook loop. It retains one inventory, not the file contents.
type MoveReader struct {
	dir, head string
	expires   time.Time
	items     []MoveItem
	working   map[string]MoveItem
	tracked   map[string]string
	scan      *moveScan
}

func (r *MoveReader) check(ctx context.Context, f *Folder, name string, q MoveRequest) error {
	dir, err := f.versionedProject(name)
	if err != nil || dir != r.dir || q.Head != r.head || time.Now().After(r.expires) || q.Index < 0 || q.Index > len(r.items) {
		return ErrPageChanged
	}
	head, err := moveGit(ctx, dir, 128, "rev-parse", "HEAD")
	if err != nil || strings.TrimSpace(head) != r.head {
		return ErrPageChanged
	}
	return nil
}

func (r *MoveReader) List(ctx context.Context, f *Folder, name string, q MoveRequest) (MoveList, error) {
	var page MoveList
	if q.Head == "" {
		if q.Index != 0 || q.Verify {
			return page, ErrBadInput
		}
		*r = MoveReader{}
		dir, err := f.versionedProject(name)
		if err != nil {
			return page, err
		}
		if _, ok := readNotebookMeta(dir); !ok {
			return page, ErrNotNotebook
		}
		next := MoveReader{dir: dir, items: []MoveItem{}, expires: time.Now().Add(5 * time.Minute)}
		if err := next.inventory(ctx, &page); err != nil {
			return MoveList{}, err
		}
		if next.head == "" {
			return page, nil
		}
		*r = next
	} else if err := r.check(ctx, f, name, q); err != nil {
		return page, err
	}
	if q.Verify {
		if r.working == nil || q.Index != len(r.items) {
			return MoveList{}, ErrBadInput
		}
		if r.scan == nil {
			r.scan = &moveScan{}
		}
	} else if r.scan != nil && (q.Index != 0 || r.working != nil) {
		return MoveList{}, ErrBadInput
	}
	if r.scan != nil {
		if err := r.scan.advance(ctx, r.dir); err != nil {
			return MoveList{}, err
		}
		if len(r.scan.paths) > 0 {
			return MoveList{Head: r.head, Pending: true}, nil
		}
		page = r.scan.report
		files := r.scan.files
		r.scan = nil
		if q.Verify {
			if !maps.EqualFunc(files, r.working, func(a, b MoveItem) bool { return a.SHA256 == b.SHA256 && a.Size == b.Size }) || r.check(ctx, f, name, q) != nil {
				return MoveList{}, ErrPageChanged
			}
			if err := moveBlockers(ctx, r.dir, &page); err != nil {
				return MoveList{}, err
			}
			page.Head, page.Verified = r.head, true
			*r = MoveReader{}
			return page, nil
		}
		if slices.Contains(page.Blockers, MoveLarge) {
			*r = MoveReader{}
			return page, nil
		}
		sum := sha256.New()
		for _, path := range slices.Sorted(maps.Keys(files)) {
			fmt.Fprintf(sum, "%s\x00%s\n", path, files[path].SHA256)
		}
		page.Fingerprint = fmt.Sprintf("%x", sum.Sum(nil))
		r.working = files
		r.addWorking(&page)
		if len(r.items) > MaxMoveItems {
			return MoveList{}, ErrTooLarge
		}
	}
	return r.listPage(ctx, q.Index, page)
}

const moveBatchBytes = 8 << 20

func (r *MoveReader) listPage(ctx context.Context, start int, page MoveList) (MoveList, error) {
	page.Head = r.head
	page.Items = []MoveItem{}
	// Budget encoded bytes (including base64 and escaped paths), not just file sizes.
	header, _ := json.Marshal(page)
	remaining := (768 << 10) - len(header)
	if remaining < 0 {
		return MoveList{}, ErrTooLarge
	}
	read := 0
	for i := start; i < min(len(r.items), start+MovePageSize) && read < moveBatchBytes; i++ {
		item := r.items[i]
		if moveLimit(item.Path) == 0 {
			item.Skipped = true
		} else if !item.Removed {
			data, err := item.read(ctx, r.dir)
			if item.Commit == "" && err != nil {
				return MoveList{}, ErrPageChanged
			}
			if errors.Is(err, ErrPageUnsupported) {
				read += moveLimit(item.Path)
				item.Skipped = true
			} else if err != nil {
				return MoveList{}, err
			} else {
				read += len(data)
				hash := moveHash(data)
				if item.Commit == "" && hash != item.SHA256 {
					return MoveList{}, ErrPageChanged
				}
				item.Size, item.SHA256 = len(data), hash
				if len(data) <= MaxPictureReadBytes {
					item.Data = data
				}
			}
		}
		encoded, _ := json.Marshal(item)
		size := len(encoded) + 1
		if item.Skipped {
			skipped := item.Commit + ":" + item.Path
			raw, _ := json.Marshal(skipped)
			size += len(raw) + 16
			if size <= remaining {
				page.Skipped = append(page.Skipped, skipped)
			}
		}
		if size > remaining {
			if i == start {
				return MoveList{}, ErrTooLarge
			}
			break
		}
		remaining -= size
		page.Items = append(page.Items, item)
		item.Data = nil
		r.items[i] = item
	}
	page.More = start+len(page.Items) < len(r.items)
	return page, nil
}

func (r *MoveReader) Read(ctx context.Context, f *Folder, name string, q MoveRequest) (MovePiece, error) {
	if err := r.check(ctx, f, name, q); err != nil {
		return MovePiece{}, err
	}
	if q.Index >= len(r.items) || q.Offset < 0 {
		return MovePiece{}, ErrBadInput
	}
	item := r.items[q.Index]
	if item.SHA256 == "" || q.Offset > item.Size {
		return MovePiece{}, ErrBadInput
	}
	data, err := item.read(ctx, r.dir)
	if err != nil || moveHash(data) != item.SHA256 {
		return MovePiece{}, ErrPageChanged
	}
	piece := data[q.Offset:min(len(data), q.Offset+MaxPictureReadBytes)]
	return MovePiece{piece, moveHash(piece)}, nil
}

func moveHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (r *MoveReader) inventory(ctx context.Context, page *MoveList) error {
	dir := r.dir
	if err := moveGitLayout(ctx, dir); err != nil {
		return err
	}
	raw, err := moveGit(ctx, dir, 128, "rev-parse", "HEAD")
	if errors.Is(err, ErrUnsafeGitConfig) {
		page.Blockers = []string{unsafeGitConfigReason}
		return nil
	}
	if err != nil {
		return err
	}
	head := strings.TrimSpace(raw)
	if len(head) == 64 {
		page.Blockers = []string{"Factory cannot move notes from a SHA-256 repository."}
		return nil
	}
	if !ValidVersionID(head) {
		return ErrUnsupportedLayout
	}
	tree, err := moveGit(ctx, dir, 4<<20, "ls-tree", "-rz", head)
	if err != nil {
		return err
	}
	tracked := map[string]string{}
	for line := range strings.SplitSeq(tree, "\x00") {
		if line == "" {
			continue
		}
		info, path, ok := strings.Cut(line, "\t")
		fields := strings.Fields(info)
		if !ok || len(fields) != 3 {
			return ErrUnsupportedLayout
		}
		if IsSecretPath(path) {
			page.Blockers = []string{ErrSecretsTracked.Error()}
			return nil
		}
		if !strings.HasPrefix(path, "pages/") {
			page.Other = append(page.Other, path)
			continue
		}
		if !strings.HasPrefix(fields[0], "100") {
			page.Unreadable = append(page.Unreadable, path)
			continue
		}
		tracked[path] = fields[2]
	}
	if err := moveBlockers(ctx, dir, page); err != nil {
		return err
	}
	headVersion, err := r.history(ctx, head)
	if err != nil {
		return err
	}
	// A combined diff omits a result inherited from one parent. Reconcile
	// the flattened history with the pinned tree before adding outside edits.
	last := make(map[string]MoveItem, len(tracked))
	for path := range tracked {
		last[path] = MoveItem{Removed: true}
	}
	for _, item := range r.items {
		last[item.Path] = item
	}
	for _, path := range slices.Sorted(maps.Keys(last)) {
		item := last[path]
		id, present := tracked[path]
		if present && (item.Removed || id != item.blob) || !present && !item.Removed {
			r.items = append(r.items, MoveItem{Path: path, Commit: head, Version: headVersion, blob: id, Removed: !present})
		}
	}
	r.head, r.tracked = head, tracked
	r.scan = &moveScan{report: *page}
	return nil
}

func moveBlockers(ctx context.Context, dir string, page *MoveList) error {
	status, err := moveGit(ctx, dir, 4<<20, "status", "--porcelain=v1", "--no-renames", "--untracked-files=all", "-z")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(status, "\x00") {
		if line == "" {
			continue
		}
		if len(line) < 4 {
			return ErrUnsupportedLayout
		}
		path := line[3:]
		if !strings.HasPrefix(path, "pages/") && !strings.HasPrefix(path, "sources/") {
			page.Changed = append(page.Changed, path)
		}
	}
	if len(page.Changed) > 0 {
		page.Blockers = append(page.Blockers, "Save or remove your changes to these files first.")
	}
	page.Waiting, err = waitingResults(ctx, dir)
	if err != nil {
		return err
	}
	if len(page.Waiting) > 0 {
		page.Blockers = append(page.Blockers, "Review the waiting changes first.")
	}
	return nil
}

func (r *MoveReader) addWorking(page *MoveList) {
	tracked := r.tracked
	r.tracked = nil
	for _, path := range slices.Sorted(maps.Keys(r.working)) {
		item := r.working[path]
		if id, ok := tracked[path]; ok {
			delete(tracked, path)
			if item.blob == id {
				continue
			}
		}
		r.items = append(r.items, item)
	}
	for _, path := range slices.Sorted(maps.Keys(tracked)) {
		if (ValidPagePath(path) || ValidPicturePath(path)) && !slices.Contains(page.Unreadable, path) {
			r.items = append(r.items, MoveItem{Path: path, Removed: true})
		}
	}
}

// Combined diffs show a merge only where its result differs from all parents. No path filter:
// history simplification must not drop a side branch. -z keeps tabs, quotes and newlines literal.
func (r *MoveReader) history(ctx context.Context, head string) (*Version, error) {
	log, err := moveGit(ctx, r.dir, 8<<20, "log", "--reverse", "--topo-order", "--raw", "-c", "--no-renames", "--no-abbrev", "-z", historyLogFormat, head, "--")
	if err != nil {
		return nil, err
	}
	var version, headVersion *Version
	for log != "" {
		var line string
		line, log, _ = strings.Cut(log, "\x00")
		line = strings.TrimPrefix(line, "\n")
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, ":") {
			v, err := parseVersionRecord(line)
			if err != nil || !ValidVersionID(v.ID) {
				return nil, ErrUnsupportedLayout
			}
			version = &v
			if v.ID == head {
				headVersion = version
			}
			continue
		}
		fields := strings.Fields(line)
		if version == nil || len(fields) < 5 || len(fields)%2 != 1 {
			return nil, ErrUnsupportedLayout
		}
		var path string
		path, log, _ = strings.Cut(log, "\x00")
		if !strings.HasPrefix(path, "pages/") {
			continue
		}
		mode, id := fields[len(fields)/2-1], fields[len(fields)-2]
		if len(path) > 1024 {
			return nil, ErrTooLarge
		}
		if !ValidVersionID(id) {
			return nil, ErrUnsupportedLayout
		}
		item := MoveItem{Path: path, Commit: version.ID, Version: version, blob: id, Removed: mode == "000000"}
		if !item.Removed && !strings.HasPrefix(mode, "100") {
			item.blob = ""
		}
		r.items = append(r.items, item)
		if len(r.items) > MaxMoveItems {
			return nil, ErrTooLarge
		}
	}
	return headVersion, nil
}

// Both passes yield to the serial Worker loop between batches. A single
// large file may cross the byte budget, but never its own file limit.
type moveScan struct {
	paths  []string
	files  map[string]MoveItem
	report MoveList
}

func (s *moveScan) advance(ctx context.Context, dir string) error {
	page := &s.report
	if s.files == nil {
		s.files = map[string]MoveItem{}
		for _, sub := range []string{"pages", "sources"} {
			d, err := os.OpenFile(filepath.Join(dir, sub), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				page.Unreadable = append(page.Unreadable, sub)
				continue
			}
			entries, err := d.ReadDir(DefaultLimits.MaxFiles + 1)
			d.Close()
			if err != nil && err != io.EOF {
				return err
			}
			if len(entries) > DefaultLimits.MaxFiles {
				return ErrTooLarge
			}
			for _, e := range entries {
				path := sub + "/" + e.Name()
				if isSaveTemp(e.Name()) || strings.HasPrefix(e.Name(), sourceUploadPrefix) || strings.HasPrefix(e.Name(), pictureUploadPrefix) {
					if !slices.Contains(page.Blockers, MoveUnfinished) {
						page.Blockers = append(page.Blockers, MoveUnfinished)
					}
					continue
				}
				s.paths = append(s.paths, path)
			}
		}
	}
	read := 0
	for len(s.paths) > 0 && read < moveBatchBytes {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := s.paths[0]
		s.paths = s.paths[1:]
		data, err := moveFile(dir, path)
		if err != nil {
			page.Unreadable = append(page.Unreadable, path)
			read += moveLimit(path)
			continue
		}
		read += len(data)
		item := MoveItem{Path: path, Size: len(data), SHA256: moveHash(data)}
		if ValidPagePath(path) {
			info, err := os.Lstat(filepath.Join(dir, path))
			if err != nil {
				return err
			}
			item.Version = &Version{Time: info.ModTime().UTC()}
		}
		if strings.HasPrefix(path, "pages/") {
			// Compare with Git's blob ID only to avoid counting unchanged files twice.
			h := sha1.New()
			fmt.Fprintf(h, "blob %d\x00", len(data))
			h.Write(data)
			item.blob = fmt.Sprintf("%x", h.Sum(nil))
		}
		s.files[path] = item
	}
	if len(s.paths) > 0 {
		return nil
	}
	pages, pictures := 0, 0
	for path := range s.files {
		if ValidPagePath(path) {
			pages++
		} else if ValidPicturePath(path) {
			pictures++
		}
	}
	slices.Sort(page.Unreadable)
	if len(page.Unreadable) > 0 {
		page.Blockers = append(page.Blockers, moveUnreadable)
	}
	if pages > MaxNotebookPages || pictures > MaxNotebookPictures {
		page.Blockers = append(page.Blockers, MoveLarge)
	}
	return nil
}

func moveLimit(path string) int {
	switch {
	case ValidPagePath(path):
		return MaxPageBytes
	case ValidPicturePath(path):
		return MaxPictureBytes
	case strings.HasPrefix(path, "sources/") && ValidSourceName(strings.TrimPrefix(path, "sources/")):
		return MaxSourceBytes
	}
	return 0
}

func (item MoveItem) read(ctx context.Context, dir string) ([]byte, error) {
	if item.Commit == "" {
		return moveFile(dir, item.Path)
	}
	limit := moveLimit(item.Path)
	if limit == 0 || item.blob == "" {
		return nil, ErrPageUnsupported
	}
	data, err := moveGit(ctx, dir, limit, "cat-file", "blob", item.blob)
	if errors.Is(err, ErrTooLarge) {
		return nil, ErrPageUnsupported
	}
	if err != nil {
		return nil, err
	}
	return moveContent(item.Path, []byte(data))
}

func moveFile(dir, path string) ([]byte, error) {
	limit := moveLimit(path)
	if limit == 0 {
		return nil, ErrPageUnsupported
	}
	sub, file, _ := strings.Cut(path, "/")
	d, err := unix.Open(filepath.Join(dir, sub), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(d)
	fd, err := unix.Openat(d, file, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	opened := os.NewFile(uintptr(fd), file)
	defer opened.Close()
	info, err := opened.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, ErrPageUnsupported
	}
	data, err := io.ReadAll(io.LimitReader(opened, int64(limit+1)))
	if err != nil || len(data) > limit {
		return nil, ErrPageUnsupported
	}
	return moveContent(path, data)
}

func moveContent(path string, data []byte) ([]byte, error) {
	file := filepath.Base(path)
	switch {
	case ValidPagePath(path):
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return nil, ErrPageUnsupported
		}
	case ValidPicturePath(path):
		if !PictureMatchesName(data, file) {
			return nil, ErrPageUnsupported
		}
	default:
		if checkSourceHead(data[:min(len(data), sourceSniffBytes)], file) != nil {
			return nil, ErrSourceUnsupported
		}
	}
	return data, nil
}

func moveGitLayout(ctx context.Context, dir string) error {
	root := filepath.Join(dir, ".git")
	return filepath.WalkDir(root, moveGitEntry(ctx, root))
}

func moveGitEntry(ctx context.Context, root string) fs.WalkDirFunc {
	count := 0
	return func(path string, e fs.DirEntry, err error) error {
		if path != root && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || e.Type()&os.ModeSymlink != 0 || !e.IsDir() && !e.Type().IsRegular() {
			return ErrUnsupportedLayout
		}
		count++
		if count > 100000 {
			return ErrTooLarge
		}
		switch strings.TrimPrefix(path, root+"/") {
		case "objects/info/alternates", "objects/info/http-alternates", "info/grafts", "shallow", "commondir":
			return ErrUnsupportedLayout
		}
		return ctx.Err()
	}
}

func moveGit(ctx context.Context, dir string, limit int, args ...string) (string, error) {
	if info, err := os.Lstat(filepath.Join(dir, ".git/config")); err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return "", ErrUnsafeGitConfig
	}
	if err := checkProjectConfig(ctx, dir); err != nil {
		return "", err
	}
	cmd := gitCommand(ctx, dir, args...)
	cmd.Env = append(cmd.Env, "GIT_DIR="+filepath.Join(dir, ".git"), "GIT_WORK_TREE="+dir, "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1")
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err = cmd.Start(); err != nil {
		return "", err
	}
	out, err := io.ReadAll(io.LimitReader(pipe, int64(limit+1)))
	pipe.Close()
	wait := cmd.Wait()
	if len(out) > limit {
		return "", ErrTooLarge
	}
	if err != nil || wait != nil {
		return "", ErrUnsupportedLayout
	}
	return string(out), nil
}
