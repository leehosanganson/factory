package sandbox

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

// A bundle frame carries one directory tree between the worker and a sandbox:
//
//	"FXSB" | version (1 byte) | kind (1 byte) | generation (uint64, big endian)
//	| job ID length (1 byte) | job ID | tar stream | SHA-256 of the tar stream
//
// The tar stream holds only regular files and directories. Every tar header
// declares its content size, so each entry is checked against Limits before
// its content is read or written. Nothing follows the digest.
const (
	frameMagic      = "FXSB"
	frameVersion    = 1
	maxJobIDBytes   = 64
	digestBytes     = sha256.Size
	tarBlockBytes   = 512
	entryAllowance  = 4 * tarBlockBytes
	frameHeadPrefix = len(frameMagic) + 2 + 8 + 1
)

var (
	// ErrMalformed reports a frame or archive that is truncated, corrupt, or
	// addressed to a different job, attempt, or direction.
	ErrMalformed = errors.New("malformed sandbox bundle")
	// ErrUnsafe reports an entry whose path or type is not allowed.
	ErrUnsafe = errors.New("unsafe sandbox bundle entry")
	// ErrLimit reports a bundle that exceeds its Limits.
	ErrLimit = errors.New("sandbox bundle exceeds limit")
)

// FrameKind is the direction of a bundle frame.
type FrameKind byte

const (
	// FrameSnapshot carries project files from the worker into a sandbox.
	FrameSnapshot FrameKind = 1
	// FrameResult carries a job's result out of a sandbox. It is untrusted.
	FrameResult FrameKind = 2
)

// Header binds a frame to one direction and one job attempt.
type Header struct {
	Kind       FrameKind
	JobID      string
	Generation int64
}

func (h Header) valid() bool {
	return (h.Kind == FrameSnapshot || h.Kind == FrameResult) && h.JobID != "" && len(h.JobID) <= maxJobIDBytes && h.Generation >= 0
}

// ResultKind names one kind of output a sandbox may return. It is the first
// path element of every entry in a result bundle.
type ResultKind string

const (
	KindPatch    ResultKind = "patch"
	KindNotebook ResultKind = "notebook"
	KindLogs     ResultKind = "logs"
	KindEvidence ResultKind = "evidence"
	// KindState carries the agent's resume state (session IDs and history)
	// back to the worker, which keeps it for the thread's next job.
	KindState ResultKind = "state"
)

// Limits bound one bundle. MaxEntries counts files and directories.
type Limits struct {
	MaxEntries    int
	MaxFileBytes  int64
	MaxTotalBytes int64
	MaxPathBytes  int
}

// SnapshotLimits bound the project snapshot sent into a sandbox. The total is
// half the default scratch space, because the helper also keeps a baseline
// Git commit of the snapshot, the agent's home, and the result there.
func SnapshotLimits() Limits {
	return Limits{MaxEntries: 100_000, MaxFileBytes: 100 << 20, MaxTotalBytes: 1 << 30, MaxPathBytes: 4096}
}

// ResultLimits bound the result a sandbox returns: whole changed files, the
// agent's resume state, evidence, and logs. With tar headers, long-name
// records, and padding, a result frame is at most 108,074,095 bytes (about
// 103 MiB; see rawTarBytes). The Docker backend streams it to a temporary
// file rather than memory, and ReadBundle extracts it as a stream, so the
// worker's memory does not grow with the result. The helper holds the patch
// and state in memory before it writes them, up to the 64 MiB total.
func ResultLimits() Limits {
	return Limits{MaxEntries: 10_000, MaxFileBytes: 16 << 20, MaxTotalBytes: 64 << 20, MaxPathBytes: 1024}
}

func (l Limits) valid() bool {
	return l.MaxEntries > 0 && l.MaxFileBytes > 0 && l.MaxTotalBytes > 0 && l.MaxPathBytes > 0
}

// rawTarBytes bounds the tar stream itself, so headers, padding, and long-name
// records cannot grow a frame past what its declared contents allow.
func (l Limits) rawTarBytes() int64 {
	perEntry := int64(entryAllowance + 2*l.MaxPathBytes)
	return l.MaxTotalBytes + int64(l.MaxEntries+1)*perEntry + 2*tarBlockBytes
}

// File is one regular file in an extracted bundle. Kind is empty for a snapshot.
type File struct {
	Path string
	Kind ResultKind
	Size int64
}

// Bundle is a validated, extracted bundle. Dir is a new private directory that
// the caller owns and removes.
type Bundle struct {
	Dir   string
	Files []File
}

// entryChecker applies the same rules to a bundle on both sides of the frame.
type entryChecker struct {
	kind    FrameKind
	limits  Limits
	count   int
	total   int64
	isDir   map[string]bool
	written map[string]bool
}

func newEntryChecker(kind FrameKind, limits Limits) *entryChecker {
	return &entryChecker{kind: kind, limits: limits, isDir: map[string]bool{}, written: map[string]bool{}}
}

// check validates one entry from its header alone, before any content moves.
// It returns the entry's result kind, which is empty for a snapshot.
func (c *entryChecker) check(name string, dir bool, size int64, mode int64) (ResultKind, error) {
	c.count++
	if c.count > c.limits.MaxEntries {
		return "", fmt.Errorf("%w: more than %d entries", ErrLimit, c.limits.MaxEntries)
	}
	if len(name) > c.limits.MaxPathBytes {
		return "", fmt.Errorf("%w: path longer than %d bytes", ErrLimit, c.limits.MaxPathBytes)
	}
	if !validPath(name) || mode&0o7000 != 0 {
		return "", fmt.Errorf("%w: %q", ErrUnsafe, name)
	}
	kind, err := c.resultKind(name, dir)
	if err != nil {
		return "", err
	}
	if c.written[name] {
		return "", fmt.Errorf("%w: duplicate %q", ErrUnsafe, name)
	}
	if existing, seen := c.isDir[name]; seen && existing != dir {
		return "", fmt.Errorf("%w: %q is both a file and a directory", ErrUnsafe, name)
	}
	for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
		if existing, seen := c.isDir[parent]; seen && !existing {
			return "", fmt.Errorf("%w: %q is inside a file", ErrUnsafe, name)
		}
	}
	if dir && size != 0 || size < 0 {
		return "", fmt.Errorf("%w: %q declares an invalid size", ErrUnsafe, name)
	}
	if size > c.limits.MaxFileBytes {
		return "", fmt.Errorf("%w: %q is larger than %d bytes", ErrLimit, name, c.limits.MaxFileBytes)
	}
	if size > c.limits.MaxTotalBytes-c.total {
		return "", fmt.Errorf("%w: more than %d bytes in total", ErrLimit, c.limits.MaxTotalBytes)
	}
	c.total += size
	c.written[name] = true
	c.isDir[name] = dir
	for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
		c.isDir[parent] = true
	}
	return kind, nil
}

func (c *entryChecker) resultKind(name string, dir bool) (ResultKind, error) {
	if c.kind != FrameResult {
		return "", nil
	}
	first, rest, nested := strings.Cut(name, "/")
	kind := ResultKind(first)
	switch kind {
	case KindPatch, KindNotebook, KindLogs, KindEvidence, KindState:
	default:
		return "", fmt.Errorf("%w: %q is not an allowed result kind", ErrUnsafe, first)
	}
	if !dir && (!nested || rest == "") {
		return "", fmt.Errorf("%w: result file %q is not inside its kind directory", ErrUnsafe, name)
	}
	return kind, nil
}

// validPath accepts only clean, relative, slash-separated paths that stay
// inside the bundle root.
func validPath(name string) bool {
	if name == "" || name == "." || !utf8.ValidString(name) || path.IsAbs(name) || path.Clean(name) != name {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// WriteBundle writes the tree under root as one frame. It refuses links,
// special files, and anything ReadBundle would reject, so a trusted sender
// never produces a frame the receiver drops.
func WriteBundle(w io.Writer, h Header, root string, limits Limits) error {
	return writeFrame(w, h, limits, func(tw *tar.Writer, checker *entryChecker) error {
		return writeTree(tw, checker, root)
	})
}

func writeTree(tw *tar.Writer, checker *entryChecker, root string) error {
	return filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if current == root {
			if !entry.IsDir() {
				return fmt.Errorf("%w: bundle root is not a directory", ErrUnsafe)
			}
			return nil
		}
		rel, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if entry.IsDir() {
			if _, err := checker.check(name, true, 0, 0); err != nil {
				return err
			}
			return tw.WriteHeader(&tar.Header{Name: name + "/", Mode: 0o755, Typeflag: tar.TypeDir})
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%w: %q is not a regular file", ErrUnsafe, name)
		}
		return writeFileEntry(tw, checker, name, current)
	})
}

// SourceFile is one regular file to send in a bundle: Name is its path in the
// bundle, and Path is where the sender reads it.
type SourceFile struct {
	Name string
	Path string
}

// TreeFiles lists the regular files under root as SourceFiles named by their
// slash-separated path relative to root. It refuses links and special files.
func TreeFiles(root string) ([]SourceFile, error) {
	var files []SourceFile
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%w: %q is not a regular file", ErrUnsafe, filepath.ToSlash(rel))
		}
		files = append(files, SourceFile{Name: filepath.ToSlash(rel), Path: current})
		return nil
	})
	return files, err
}

// WriteFiles writes files as one frame, in order. Unlike WriteBundle it takes
// an explicit list, so a caller can send part of a tree or files from several
// places; it applies the same rules, and parent directories are implied.
func WriteFiles(w io.Writer, h Header, files []SourceFile, limits Limits) error {
	return writeFrame(w, h, limits, func(tw *tar.Writer, checker *entryChecker) error {
		for _, file := range files {
			if err := writeFileEntry(tw, checker, file.Name, file.Path); err != nil {
				return err
			}
		}
		return nil
	})
}

func writeFrame(w io.Writer, h Header, limits Limits, entries func(*tar.Writer, *entryChecker) error) error {
	if !h.valid() || !limits.valid() {
		return errors.New("invalid sandbox bundle header or limits")
	}
	if _, err := w.Write(encodeFrameHead(h)); err != nil {
		return err
	}
	digest := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(w, digest))
	if err := entries(tw, newEntryChecker(h.Kind, limits)); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	_, err := w.Write(digest.Sum(nil))
	return err
}

func writeFileEntry(tw *tar.Writer, checker *entryChecker, name, source string) error {
	file, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, syscall.ELOOP) {
		return fmt.Errorf("%w: %q is a link", ErrUnsafe, name)
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %q is not a regular file", ErrUnsafe, name)
	}
	mode := int64(0o644)
	if info.Mode().Perm()&0o111 != 0 {
		mode = 0o755
	}
	if _, err := checker.check(name, false, info.Size(), mode); err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: info.Size(), Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	if _, err := io.CopyN(tw, file, info.Size()); err != nil {
		return fmt.Errorf("copy %q: %w", name, err)
	}
	return nil
}

func encodeFrameHead(h Header) []byte {
	head := make([]byte, 0, frameHeadPrefix+len(h.JobID))
	head = append(head, frameMagic...)
	head = append(head, frameVersion, byte(h.Kind))
	head = binary.BigEndian.AppendUint64(head, uint64(h.Generation))
	head = append(head, byte(len(h.JobID)))
	return append(head, h.JobID...)
}

// ReadBundle reads one frame from r, which it treats as untrusted, and
// extracts it into a new private directory under parent. The frame must match
// want exactly. Each entry is checked against limits from its header before
// its content is read. On any error nothing is left under parent.
func ReadBundle(r io.Reader, want Header, limits Limits, parent string) (bundle Bundle, err error) {
	if !want.valid() || !limits.valid() || !filepath.IsAbs(parent) {
		return Bundle{}, errors.New("invalid sandbox bundle expectation")
	}
	if err := readFrameHead(r, want); err != nil {
		return Bundle{}, err
	}
	dir, err := os.MkdirTemp(parent, "bundle-")
	if err != nil {
		return Bundle{}, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	capped := &cappedReader{r: r, remaining: limits.rawTarBytes()}
	digest := sha256.New()
	files, err := extractTar(io.TeeReader(capped, digest), dir, newEntryChecker(want.Kind, limits))
	if capped.exceeded {
		return Bundle{}, fmt.Errorf("%w: archive is larger than its declared contents allow", ErrLimit)
	}
	if err != nil {
		return Bundle{}, err
	}
	if err := readDigest(r, digest); err != nil {
		return Bundle{}, err
	}
	return Bundle{Dir: dir, Files: files}, nil
}

func readFrameHead(r io.Reader, want Header) error {
	prefix := make([]byte, frameHeadPrefix)
	if _, err := io.ReadFull(r, prefix); err != nil {
		return fmt.Errorf("%w: truncated frame header", ErrMalformed)
	}
	if string(prefix[:len(frameMagic)]) != frameMagic || prefix[4] != frameVersion {
		return fmt.Errorf("%w: unknown frame format", ErrMalformed)
	}
	idLen := int(prefix[frameHeadPrefix-1])
	if idLen == 0 || idLen > maxJobIDBytes {
		return fmt.Errorf("%w: invalid job ID length", ErrMalformed)
	}
	id := make([]byte, idLen)
	if _, err := io.ReadFull(r, id); err != nil {
		return fmt.Errorf("%w: truncated frame header", ErrMalformed)
	}
	generation := binary.BigEndian.Uint64(prefix[6:14])
	if FrameKind(prefix[5]) != want.Kind || generation != uint64(want.Generation) || string(id) != want.JobID {
		return fmt.Errorf("%w: frame is for a different job, attempt, or direction", ErrMalformed)
	}
	return nil
}

func extractTar(r io.Reader, dir string, checker *entryChecker) ([]File, error) {
	tr := tar.NewReader(r)
	var files []File
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: invalid archive", ErrMalformed)
		}
		isDir := h.Typeflag == tar.TypeDir
		if !isDir && h.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("%w: %q has unsupported type %q", ErrUnsafe, h.Name, h.Typeflag)
		}
		name := h.Name
		if isDir {
			name = strings.TrimSuffix(name, "/")
		}
		kind, err := checker.check(name, isDir, h.Size, h.Mode)
		if err != nil {
			return nil, err
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		if isDir {
			if err := os.MkdirAll(target, 0o700); err != nil {
				return nil, err
			}
			continue
		}
		if err := extractFile(tr, target, h.Size, h.Mode); err != nil {
			return nil, err
		}
		files = append(files, File{Path: name, Kind: kind, Size: h.Size})
	}
}

// extractFile writes exactly size bytes. The staging directory holds only
// directories and files this package created, so no path component can be a
// link; O_EXCL and O_NOFOLLOW still refuse anything already present.
func extractFile(r io.Reader, target string, size, mode int64) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	perm := os.FileMode(0o600)
	if mode&0o111 != 0 {
		perm = 0o700
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return fmt.Errorf("%w: cannot create %q", ErrUnsafe, filepath.Base(target))
	}
	_, copyErr := io.CopyN(out, r, size)
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("%w: truncated file content", ErrMalformed)
	}
	return closeErr
}

func readDigest(r io.Reader, digest hash.Hash) error {
	declared := make([]byte, digestBytes)
	if _, err := io.ReadFull(r, declared); err != nil {
		return fmt.Errorf("%w: missing digest", ErrMalformed)
	}
	if !bytes.Equal(declared, digest.Sum(nil)) {
		return fmt.Errorf("%w: digest mismatch", ErrMalformed)
	}
	var extra [1]byte
	if _, err := io.ReadFull(r, extra[:]); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: data after digest", ErrMalformed)
	}
	return nil
}

// cappedReader fails once more than remaining bytes are requested, and records
// that it did so the caller can report a limit rather than a parse error.
type cappedReader struct {
	r         io.Reader
	remaining int64
	exceeded  bool
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if c.remaining <= 0 {
		c.exceeded = true
		return 0, ErrLimit
	}
	if int64(len(p)) > c.remaining {
		p = p[:c.remaining]
	}
	n, err := c.r.Read(p)
	c.remaining -= int64(n)
	return n, err
}
