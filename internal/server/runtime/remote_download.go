package runtime

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/secretscan"
)

// maxDownloadBytes caps the finished download zip. A larger change gets no download.
const maxDownloadBytes = 8 << 20

// downloadModifiedTime is fixed so the same change always produces the same zip bytes.
var downloadModifiedTime = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

var errDownloadTooLarge = errors.New("download too large")

// remoteDownloadEntry is one record of `git diff --cached --raw`, with the index
// blob that holds the new contents.
type remoteDownloadEntry struct {
	status  byte
	oldPath string
	newPath string
	newMode string
	newSHA  string
}

// remoteDownloadZip packs the attempt's changes relative to HEAD into a zip a
// person can download. It returns (nil, nil) when nothing changed, or when the
// zip would exceed maxDownloadBytes. Git runs against the same throwaway git
// directory as remoteChangedFiles, so repository-local config, attributes,
// filters, hooks, and textconv drivers never run and the real index, worktree,
// and object store are unchanged.
func remoteDownloadZip(ctx context.Context, worktree string, title string) ([]byte, error) {
	return buildDownload(ctx, worktree, title, &copyInfo{})
}

func buildDownload(ctx context.Context, worktree, title string, info *copyInfo) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	base, env, cleanup, err := downloadIndex(ctx, worktree, info.Commit)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if info.Base != "" {
		base = info.Base
	}
	if err := filterDownload(ctx, worktree, env, base, info); err != nil {
		if errors.Is(err, errDownloadTooLarge) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := remoteDownloadEntries(ctx, worktree, env, base)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 && info.Commit == "" {
		return nil, nil
	}
	var deleted, notIncluded []string
	var files []remoteDownloadEntry
	for _, entry := range entries {
		if entry.status == 'D' || entry.status == 'R' {
			deleted = append(deleted, entry.oldPath)
		}
		if entry.status == 'D' {
			continue
		}
		if entry.newMode == "120000" {
			notIncluded = append(notIncluded, entry.newPath)
			continue
		}
		files = append(files, entry)
	}

	var buf bytes.Buffer
	out := &limitedDownloadWriter{w: &buf, max: maxDownloadBytes, cancel: cancel}
	zw := zip.NewWriter(out)
	failed := func(err error) ([]byte, error) {
		if out.exceeded {
			info.TooLarge = true
			return nil, nil
		}
		return nil, errors.New("build download")
	}
	if !secretscan.Scan(ctx, []secretscan.Piece{{Path: "Title", Text: title}}).Clean() {
		title = "Factory work"
	}
	readme := []byte(remoteDownloadReadme(title, deleted, notIncluded))
	if info.Commit != "" {
		readme = append(readme, []byte("\nBase: "+base+"\nGit: git fetch change.bundle factory-change\n")...)
		if info.LeftOut > 0 {
			readme = append(readme, []byte("Some files are not in this copy.\n")...)
		}
		bundle, err := zw.CreateHeader(downloadHeader("change.bundle"))
		if err != nil {
			return failed(err)
		}
		cmd := remoteChangesGit(ctx, worktree, env, "bundle", "create", "-", "refs/heads/factory-change", "^"+base)
		cmd.Stdout = bundle
		if err = cmd.Run(); err != nil {
			return failed(err)
		}
	}
	if err := writeDownloadFile(zw, "READ-ME.txt", readme); err != nil {
		return failed(err)
	}
	patch, err := zw.CreateHeader(downloadHeader("changes.patch"))
	if err != nil {
		return failed(err)
	}
	patchCmd := remoteChangesGit(ctx, worktree, env, "diff", "--cached", "--binary", "--no-color", "--no-ext-diff", "--no-textconv", "-M", base)
	patchCmd.Stdout = patch
	if err := patchCmd.Run(); err != nil {
		return failed(err)
	}
	// Each file streams into the zip, so the size limit stops a huge file early
	// instead of holding it in memory.
	for _, file := range files {
		entry, err := zw.CreateHeader(downloadHeader("files/" + file.newPath))
		if err != nil {
			return failed(err)
		}
		blobCmd := remoteChangesGit(ctx, worktree, env, "cat-file", "blob", file.newSHA)
		blobCmd.Stdout = entry
		if err := blobCmd.Run(); err != nil {
			return failed(err)
		}
	}
	if err := zw.Close(); err != nil {
		return failed(err)
	}
	if out.exceeded {
		return nil, nil
	}
	return buf.Bytes(), nil
}

// limitedDownloadWriter stops the zip as soon as its compressed output would pass
// max. Compressed bytes are final, so exceeding max means the finished zip would be
// too large, and cancel stops the git process that feeds it.
type limitedDownloadWriter struct {
	w        *bytes.Buffer
	max      int
	written  int
	exceeded bool
	cancel   context.CancelFunc
}

func (l *limitedDownloadWriter) Write(p []byte) (int, error) {
	if l.exceeded || l.written+len(p) > l.max {
		l.exceeded = true
		l.cancel()
		return 0, errDownloadTooLarge
	}
	n, err := l.w.Write(p)
	l.written += n
	return n, err
}

func downloadHeader(name string) *zip.FileHeader {
	return &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: downloadModifiedTime}
}

func writeDownloadFile(zw *zip.Writer, name string, content []byte) error {
	w, err := zw.CreateHeader(downloadHeader(name))
	if err != nil {
		return err
	}
	_, err = w.Write(content)
	return err
}

// remoteDownloadIndex builds the scratch index that holds the attempt's full tree
// (read-tree of HEAD, then add -A), the same way remoteChangedFiles does. It returns
// the base commit, the git environment, and a cleanup for the scratch directory.
func remoteDownloadIndex(ctx context.Context, worktree string) (string, []string, func(), error) {
	return downloadIndex(ctx, worktree, "")
}
func downloadIndex(ctx context.Context, worktree, commit string) (string, []string, func(), error) {
	noop := func() {}
	base, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--verify", "HEAD^{commit}"))
	if err != nil {
		return "", nil, noop, errors.New("build download")
	}
	commonDir, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--git-common-dir"))
	if err != nil {
		return "", nil, noop, errors.New("build download")
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(worktree, commonDir)
	}
	if strings.Contains(commonDir, string(os.PathListSeparator)) {
		return "", nil, noop, errors.New("build download")
	}
	objectFormat, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, nil, "rev-parse", "--show-object-format"))
	if err != nil || (objectFormat != "sha1" && objectFormat != "sha256") {
		return "", nil, noop, errors.New("build download")
	}
	scratch, err := os.MkdirTemp("", "factory-download-")
	if err != nil {
		return "", nil, noop, errors.New("build download")
	}
	cleanup := func() { os.RemoveAll(scratch) }
	if err := prepareRemoteChangesGitDir(scratch, commonDir, objectFormat); err != nil {
		cleanup()
		return "", nil, noop, errors.New("build download")
	}
	env := remoteChangesEnv(scratch, worktree, commonDir)
	commands := [][]string{{"read-tree", base}, {"add", "-A"}}
	if commit != "" {
		commands = [][]string{{"read-tree", commit}}
	}
	for _, args := range commands {
		if _, err := remoteChangesOutput(remoteChangesGit(ctx, worktree, env, args...)); err != nil {
			cleanup()
			return "", nil, noop, errors.New("build download")
		}
	}
	if err := refuseRepositoryEntries(ctx, worktree, env, base); err != nil {
		cleanup()
		return "", nil, noop, err
	}
	return base, env, cleanup, nil
}

// remoteDownloadEntries lists the attempt's changes from `git diff --raw -z`. Every
// path is validated before it can reach the zip or the READ-ME.
func remoteDownloadEntries(ctx context.Context, worktree string, env []string, base string) ([]remoteDownloadEntry, error) {
	output, err := remoteChangesGit(ctx, worktree, env, "diff", "--cached", "--raw", "-z", "-M", "--no-color", "--no-ext-diff", "--no-textconv", base).Output()
	if err != nil {
		return nil, errors.New("build download")
	}
	fields := bytes.Split(output, []byte{0})
	if len(fields) > 0 && len(fields[len(fields)-1]) == 0 {
		fields = fields[:len(fields)-1]
	}
	var entries []remoteDownloadEntry
	for i := 0; i < len(fields); {
		meta := string(fields[i])
		parts := strings.Fields(strings.TrimPrefix(meta, ":"))
		if !strings.HasPrefix(meta, ":") || len(parts) != 5 || parts[4] == "" {
			return nil, errors.New("build download")
		}
		entry := remoteDownloadEntry{status: parts[4][0], newMode: parts[1], newSHA: parts[3]}
		if entry.status == 'R' || entry.status == 'C' {
			if i+2 >= len(fields) {
				return nil, errors.New("build download")
			}
			entry.oldPath, entry.newPath = string(fields[i+1]), string(fields[i+2])
			i += 3
		} else {
			if i+1 >= len(fields) {
				return nil, errors.New("build download")
			}
			entry.oldPath = string(fields[i+1])
			entry.newPath = entry.oldPath
			i += 2
		}
		if !remoteDownloadValidPath(entry.oldPath) || !remoteDownloadValidPath(entry.newPath) {
			return nil, errors.New("build download")
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// remoteDownloadValidPath accepts a relative, UTF-8 path with no NUL or backslash,
// which Windows extractors could read as a separator, and no ".." segment.
func remoteDownloadValidPath(path string) bool {
	return utf8.ValidString(path) && !strings.ContainsAny(path, "\x00\\") && restjobs.ValidChangedFile(restjobs.ChangedFile{Path: path})
}

// remoteDownloadTitle makes the request title one line of at most 80 characters.
// Line and paragraph breaks become spaces, other control characters are dropped.
func remoteDownloadTitle(title string) string {
	var b strings.Builder
	for _, r := range title {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || unicode.In(r, unicode.Zl, unicode.Zp):
			b.WriteByte(' ')
		case unicode.IsControl(r):
		default:
			b.WriteRune(r)
		}
	}
	runes := []rune(strings.TrimSpace(b.String()))
	if len(runes) > 80 {
		runes = runes[:80]
	}
	if len(runes) == 0 {
		return "(untitled)"
	}
	return string(runes)
}

// remoteDownloadReadme is the plain-English guide shipped inside the zip.
func remoteDownloadReadme(title string, deleted, notIncluded []string) string {
	var b strings.Builder
	b.WriteString("Factory change: " + remoteDownloadTitle(title) + "\n\n")
	b.WriteString("This zip holds the files Factory changed for the request above, as they are after the change.\n\n")
	b.WriteString("How to use them:\n")
	b.WriteString("1. Open your project folder.\n")
	b.WriteString("2. Copy each file in the files/ folder over the file with the same path in your project folder. For example, files/src/main.go replaces src/main.go.\n")
	if len(deleted) > 0 {
		b.WriteString("3. Delete these files from your project folder, because Factory removed them:\n")
		for _, path := range deleted {
			b.WriteString("   - " + path + "\n")
		}
	}
	if len(notIncluded) > 0 {
		b.WriteString("\nNot included (links), so check these by hand:\n")
		for _, path := range notIncluded {
			b.WriteString("   - " + path + "\n")
		}
	}
	b.WriteString("\nIf this project is a website: upload each file in the files/ folder to the same place on your web host, with its file manager or the app you use to upload your site, and delete there any file listed above as removed. Then open your site and check the changed pages.\n")
	b.WriteString("\nFor developers: changes.patch holds the same change as a git patch against the base commit. From your project folder, run: git apply changes.patch\n")
	return b.String()
}
