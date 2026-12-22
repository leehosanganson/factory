// Package stackbackup saves everything the Docker Compose stack keeps, in one
// private file, and restores it.
package stackbackup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	"time"
)

const (
	bundleFormat  = "factory-compose-backup"
	bundleVersion = 1

	entryManifest = "manifest.json"
	entryEnv      = "env"
	entryDatabase = "database.dump"
	entryTLS      = "ui-tls.tar"
	entryRuntime  = "runtime"
	entryProjects = "projects"
	// entryDigest is the last entry: the SHA-256 of every entry before it. A
	// bundle cut short has none, so it never passes as complete.
	entryDigest = "bundle.sha256"

	maxManifestBytes = 1 << 20
	// maxDeclared keeps sums of declared sizes far from overflowing.
	maxDeclared = 1 << 50
)

var (
	errDamaged   = errors.New("the backup file is damaged or incomplete")
	errOversized = errors.New("the backup file is damaged: it holds more than it says")
	errChanged   = errors.New("a file changed while it was being saved; run the backup again")
)

// Manifest is the first entry, so a restore can refuse a bundle it does not
// understand before reading the rest. It holds no secret.
type Manifest struct {
	Installed      bool      `json:"installed,omitempty"`
	Harness        string    `json:"harness,omitempty"`
	Format         string    `json:"format"`
	Version        int       `json:"version"`
	CreatedAt      time.Time `json:"created_at"`
	FactoryVersion string    `json:"factory_version"`
	SchemaVersion  int       `json:"schema_version"`
	// Entries and Bytes are what the bundle unpacks to, without the manifest
	// and digest. A restore needs that much room and accepts no more.
	Entries int64 `json:"entries"`
	Bytes   int64 `json:"bytes"`
}

// bundleWriter writes a gzipped tar and hashes each entry's header and content.
type bundleWriter struct {
	ctx     context.Context
	gz      *gzip.Writer
	tar     *tar.Writer
	digest  hash.Hash
	skipped int
	// measure counts entries and bytes without writing them.
	measure        bool
	entries, bytes int64
}

func newBundleWriter(ctx context.Context, out io.Writer) *bundleWriter {
	gz, _ := gzip.NewWriterLevel(out, gzip.BestSpeed)
	return &bundleWriter{ctx: ctx, gz: gz, tar: tar.NewWriter(gz), digest: sha256.New()}
}

func hashHeader(digest hash.Hash, header *tar.Header) {
	fmt.Fprintf(digest, "%c %q %q %o %d\n", header.Typeflag, header.Name, header.Linkname, header.Mode, header.Size)
}

func (w *bundleWriter) add(header *tar.Header, content io.Reader) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if header.Name != entryManifest && header.Name != entryDigest {
		w.entries++
		w.bytes += header.Size
	}
	if w.measure {
		return nil
	}
	header.Format = tar.FormatPAX
	if err := w.tar.WriteHeader(header); err != nil {
		return err
	}
	hashHeader(w.digest, header)
	if header.Size == 0 {
		return nil
	}
	_, err := io.CopyN(io.MultiWriter(w.tar, w.digest), contextReader{w.ctx, content}, header.Size)
	if errors.Is(err, io.EOF) {
		return errChanged
	}
	return err
}

func (w *bundleWriter) addBytes(name string, data []byte) error {
	return w.add(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(data))}, strings.NewReader(string(data)))
}

func (w *bundleWriter) addFile(name, source string) error {
	file, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errChanged
	}
	return w.add(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: int64(info.Mode().Perm()), Size: info.Size(), ModTime: info.ModTime()}, file)
}

// addTree saves a folder. Symbolic links are kept as links and never followed.
// Sockets and other special files hold nothing to restore and are skipped.
func (w *bundleWriter) addTree(prefix, root string, skip func(rel string) bool) error {
	return filepath.WalkDir(root, func(source string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, source)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel != "." && skip != nil && skip(rel) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		name := path.Join(prefix, rel)
		switch {
		case info.IsDir():
			return w.add(&tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime()}, nil)
		case info.Mode().IsRegular():
			return w.addFile(name, source)
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(source)
			if err != nil {
				return err
			}
			return w.add(&tar.Header{Name: name, Linkname: target, Typeflag: tar.TypeSymlink, Mode: 0o777, ModTime: info.ModTime()}, nil)
		default:
			w.skipped++
			return nil
		}
	})
}

func (w *bundleWriter) close() error {
	sum := hex.EncodeToString(w.digest.Sum(nil))
	if err := w.addBytes(entryDigest, []byte(sum)); err != nil {
		return err
	}
	if err := w.tar.Close(); err != nil {
		return err
	}
	return w.gz.Close()
}

// readBundle checks a bundle from start to end and hands each entry after the
// manifest to visit. Nothing visit received may be trusted until readBundle
// returns nil. maxSchema is the newest database schema this Factory knows.
func readBundle(ctx context.Context, file string, maxSchema int, visit func(*tar.Header, io.Reader) error) (Manifest, error) {
	source, err := openBundle(file)
	if err != nil {
		return Manifest{}, err
	}
	defer source.Close()
	gz, err := gzip.NewReader(contextReader{ctx, source})
	if err != nil {
		return Manifest{}, readError(ctx, "this is not a Factory backup file")
	}
	defer gz.Close()
	entries := tar.NewReader(gz)
	header, err := entries.Next()
	if err != nil || header.Name != entryManifest || header.Typeflag != tar.TypeReg || header.Size > maxManifestBytes {
		return Manifest{}, readError(ctx, "this is not a Factory Compose backup file")
	}
	data, err := io.ReadAll(entries)
	if err != nil {
		return Manifest{}, readError(ctx, errDamaged.Error())
	}
	var manifest Manifest
	if json.Unmarshal(data, &manifest) != nil || manifest.Format != bundleFormat || manifest.Version < 1 || manifest.SchemaVersion < 1 {
		return Manifest{}, errors.New("this is not a Factory Compose backup file")
	}
	if manifest.Version > bundleVersion {
		return manifest, errors.New("this backup was made by a newer Factory; update Factory, then restore again")
	}
	if manifest.SchemaVersion > maxSchema {
		return manifest, fmt.Errorf("this backup was made by a newer Factory: its database schema is version %d and this Factory knows up to %d; update Factory, then restore again", manifest.SchemaVersion, maxSchema)
	}
	if manifest.Entries < 1 || manifest.Bytes < 1 || manifest.Entries > maxDeclared>>12 || manifest.Bytes > maxDeclared {
		return manifest, errDamaged
	}
	digest := sha256.New()
	hashHeader(digest, header)
	digest.Write(data)
	entriesLeft, bytesLeft := manifest.Entries, manifest.Bytes

	seen := map[string]bool{entryManifest: true}
	for {
		header, err := entries.Next()
		if err != nil {
			return manifest, readError(ctx, errDamaged.Error())
		}
		if header.Name == entryDigest {
			want, err := io.ReadAll(io.LimitReader(entries, sha256.Size*2+1))
			if err != nil || string(want) != hex.EncodeToString(digest.Sum(nil)) {
				return manifest, readError(ctx, errDamaged.Error())
			}
			break
		}
		name := strings.TrimSuffix(header.Name, "/")
		if seen[name] || !allowedEntry(header, name) {
			return manifest, errDamaged
		}
		if entriesLeft--; entriesLeft < 0 || header.Size > bytesLeft {
			return manifest, errOversized
		}
		bytesLeft -= header.Size
		seen[name] = true
		hashHeader(digest, header)
		content := &trackingReader{source: io.TeeReader(entries, digest)}
		if err := visit(header, content); err != nil {
			if content.err != nil {
				return manifest, readError(ctx, errDamaged.Error())
			}
			return manifest, err
		}
		if _, err := io.Copy(io.Discard, content); err != nil {
			return manifest, readError(ctx, errDamaged.Error())
		}
	}
	if entriesLeft != 0 || bytesLeft != 0 {
		return manifest, errDamaged
	}
	// Reading to the end checks the gzip checksum too.
	if _, err := entries.Next(); err != io.EOF {
		return manifest, readError(ctx, errDamaged.Error())
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return manifest, readError(ctx, errDamaged.Error())
	}
	for _, name := range []string{entryEnv, entryDatabase, entryRuntime, entryProjects} {
		if !seen[name] {
			return manifest, errDamaged
		}
	}
	return manifest, nil
}

func allowedEntry(header *tar.Header, name string) bool {
	if !filepath.IsLocal(name) || path.Clean(name) != name || header.Size < 0 || header.Mode&^0o777 != 0 {
		return false
	}
	top, _, nested := strings.Cut(name, "/")
	switch top {
	case entryEnv, entryDatabase, entryTLS:
		return !nested && header.Typeflag == tar.TypeReg
	case entryRuntime, entryProjects:
		return header.Typeflag == tar.TypeDir || nested && (header.Typeflag == tar.TypeReg || header.Typeflag == tar.TypeSymlink)
	}
	return false
}

// openBundle accepts only a private file of the current user: it holds secrets,
// and its contents become Factory's configuration.
func openBundle(name string) (*os.File, error) {
	file, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open backup file: %w", err)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("%s is not a file", name)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o077 != 0 {
		file.Close()
		return nil, fmt.Errorf("the backup file must belong to you and be readable by you only; run: chmod 600 %s", name)
	}
	return file, nil
}

// extractBundle checks a bundle while unpacking it into dir, an empty private
// folder the caller deletes on error.
func extractBundle(ctx context.Context, file, dir string, maxSchema int) (Manifest, error) {
	type later struct {
		path string
		*tar.Header
	}
	var links, dirs []later
	manifest, err := readBundle(ctx, file, maxSchema, func(header *tar.Header, content io.Reader) error {
		target := filepath.Join(dir, filepath.FromSlash(header.Name))
		switch header.Typeflag {
		case tar.TypeDir:
			dirs = append(dirs, later{target, header})
			return os.MkdirAll(target, 0o700)
		case tar.TypeSymlink:
			links = append(links, later{target, header})
			return nil
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, content)
		return errors.Join(err, out.Chmod(fs.FileMode(header.Mode)), out.Sync(), out.Close(), os.Chtimes(target, time.Time{}, header.ModTime))
	})
	if err != nil {
		return manifest, err
	}
	// Links come last, so no file is ever written through one.
	for _, link := range links {
		// Adoption edits these files after extraction. Neither their parents
		// nor temporary replacement paths may point outside the staging area.
		switch path.Clean(link.Name) {
		case "runtime/worker", "runtime/worker/remote-worker.json", "runtime/worker/remote-worker.json.tmp", "runtime/setup":
			return manifest, errDamaged
		}
		if err := os.Symlink(link.Linkname, link.path); err != nil {
			return manifest, err
		}
	}
	// A read-only folder can only be made read-only once its files exist.
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := errors.Join(os.Chmod(dirs[i].path, fs.FileMode(dirs[i].Mode)), os.Chtimes(dirs[i].path, time.Time{}, dirs[i].ModTime)); err != nil {
			return manifest, err
		}
	}
	return manifest, nil
}

// removeTree deletes a folder even when it holds read-only folders.
func removeTree(root string) error {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(root)
}

// readError prefers the interruption over the read failure it caused.
func readError(ctx context.Context, message string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New(message)
}

type contextReader struct {
	ctx    context.Context
	source io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}

// trackingReader remembers a read failure, to tell a damaged bundle from a full disk.
type trackingReader struct {
	source io.Reader
	err    error
}

func (r *trackingReader) Read(p []byte) (int, error) {
	n, err := r.source.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}
