package sandbox_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

const testJobID = "0b6f1c2e-5f0a-4d3b-9c1e-2a4b6c8d0e1f"

var resultHeader = sandbox.Header{Kind: sandbox.FrameResult, JobID: testJobID, Generation: 3}

type rawEntry struct {
	header tar.Header
	body   []byte
}

func file(name, body string) rawEntry {
	return rawEntry{header: tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}, body: []byte(body)}
}

// frameHead encodes the frame header independently of the package, so these
// tests pin the wire format rather than reuse the code under test.
func frameHead(kind byte, jobID string, generation int64) []byte {
	head := []byte("FXSB")
	head = append(head, 1, kind)
	head = binary.BigEndian.AppendUint64(head, uint64(generation))
	head = append(head, byte(len(jobID)))
	return append(head, jobID...)
}

func tarBytes(t *testing.T, entries []rawEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, entry := range entries {
		header := entry.header
		if err := tw.WriteHeader(&header); err != nil {
			t.Fatalf("write header %q: %v", header.Name, err)
		}
		if _, err := tw.Write(entry.body); err != nil {
			t.Fatalf("write body %q: %v", header.Name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	return buf.Bytes()
}

func rawFrame(t *testing.T, kind byte, jobID string, generation int64, entries []rawEntry) []byte {
	t.Helper()
	payload := tarBytes(t, entries)
	sum := sha256.Sum256(payload)
	frame := append(frameHead(kind, jobID, generation), payload...)
	return append(frame, sum[:]...)
}

func resultFrame(t *testing.T, entries ...rawEntry) []byte {
	t.Helper()
	return rawFrame(t, byte(sandbox.FrameResult), testJobID, 3, entries)
}

func smallLimits() sandbox.Limits {
	return sandbox.Limits{MaxEntries: 4, MaxFileBytes: 16, MaxTotalBytes: 24, MaxPathBytes: 64}
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s holds %d entries after a rejected bundle, want none", dir, len(entries))
	}
}

func TestReadBundleAcceptsAllowedResultKinds(t *testing.T) {
	parent := t.TempDir()
	frame := resultFrame(t,
		file("patch/changes.diff", "diff"),
		rawEntry{header: tar.Header{Name: "notebook/", Mode: 0o755, Typeflag: tar.TypeDir}},
		file("notebook/page.md", "# hi"),
		file("logs/run.log", "ok"),
		file("evidence/checks.json", "{}"),
	)
	bundle, err := sandbox.ReadBundle(bytes.NewReader(frame), resultHeader, sandbox.ResultLimits(), parent)
	if err != nil {
		t.Fatalf("ReadBundle: %v", err)
	}
	want := []sandbox.File{
		{Path: "patch/changes.diff", Kind: sandbox.KindPatch, Size: 4},
		{Path: "notebook/page.md", Kind: sandbox.KindNotebook, Size: 4},
		{Path: "logs/run.log", Kind: sandbox.KindLogs, Size: 2},
		{Path: "evidence/checks.json", Kind: sandbox.KindEvidence, Size: 2},
	}
	if len(bundle.Files) != len(want) {
		t.Fatalf("files = %+v, want %+v", bundle.Files, want)
	}
	for i := range want {
		if bundle.Files[i] != want[i] {
			t.Fatalf("file %d = %+v, want %+v", i, bundle.Files[i], want[i])
		}
	}
	if filepath.Dir(bundle.Dir) != parent {
		t.Fatalf("bundle dir %s is not a new directory in %s", bundle.Dir, parent)
	}
	got, err := os.ReadFile(filepath.Join(bundle.Dir, "notebook", "page.md"))
	if err != nil || string(got) != "# hi" {
		t.Fatalf("extracted notebook page = %q, %v", got, err)
	}
}

func TestReadBundleRejectsUnsafeEntries(t *testing.T) {
	tests := []struct {
		name  string
		entry rawEntry
		want  error
	}{
		{"path escape", file("logs/../../escape.txt", "x"), sandbox.ErrUnsafe},
		{"leading parent", file("../logs/escape.txt", "x"), sandbox.ErrUnsafe},
		{"absolute path", file("/etc/passwd", "x"), sandbox.ErrUnsafe},
		{"backslash", file(`logs\..\x`, "x"), sandbox.ErrUnsafe},
		{"unknown result kind", file("notes/x.txt", "x"), sandbox.ErrUnsafe},
		{"bare kind file", file("patch", "x"), sandbox.ErrUnsafe},
		{"symlink escape", rawEntry{header: tar.Header{Name: "logs/link", Linkname: "../../../etc/passwd", Typeflag: tar.TypeSymlink, Mode: 0o777}}, sandbox.ErrUnsafe},
		{"symlink inside root", rawEntry{header: tar.Header{Name: "logs/link", Linkname: "run.log", Typeflag: tar.TypeSymlink, Mode: 0o777}}, sandbox.ErrUnsafe},
		{"hardlink", rawEntry{header: tar.Header{Name: "logs/hard", Linkname: "logs/run.log", Typeflag: tar.TypeLink, Mode: 0o644}}, sandbox.ErrUnsafe},
		{"character device", rawEntry{header: tar.Header{Name: "logs/tty", Typeflag: tar.TypeChar, Devmajor: 5, Mode: 0o644}}, sandbox.ErrUnsafe},
		{"block device", rawEntry{header: tar.Header{Name: "logs/disk", Typeflag: tar.TypeBlock, Devmajor: 8, Mode: 0o644}}, sandbox.ErrUnsafe},
		{"fifo", rawEntry{header: tar.Header{Name: "logs/pipe", Typeflag: tar.TypeFifo, Mode: 0o644}}, sandbox.ErrUnsafe},
		{"setuid file", rawEntry{header: tar.Header{Name: "logs/run", Typeflag: tar.TypeReg, Mode: 0o4755}}, sandbox.ErrUnsafe},
		{"oversize file", file("logs/big.log", strings.Repeat("x", 17)), sandbox.ErrLimit},
		{"overlong path", file("logs/"+strings.Repeat("a", 64), "x"), sandbox.ErrLimit},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parent := t.TempDir()
			frame := resultFrame(t, file("logs/run.log", "ok"), test.entry)
			_, err := sandbox.ReadBundle(bytes.NewReader(frame), resultHeader, smallLimits(), parent)
			if !errors.Is(err, test.want) {
				t.Fatalf("ReadBundle error = %v, want %v", err, test.want)
			}
			assertEmptyDir(t, parent)
		})
	}
}

// Snapshot frames have no result kinds, so path checks alone must hold.
func TestReadBundleRejectsSnapshotPathEscapes(t *testing.T) {
	header := sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: testJobID, Generation: 3}
	for _, name := range []string{"../escape.txt", "a/../../escape.txt", "/etc/passwd", "a//b", "./a", "a/./b", "a/.."} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			frame := rawFrame(t, byte(sandbox.FrameSnapshot), testJobID, 3, []rawEntry{file(name, "x")})
			if _, err := sandbox.ReadBundle(bytes.NewReader(frame), header, sandbox.SnapshotLimits(), parent); !errors.Is(err, sandbox.ErrUnsafe) {
				t.Fatalf("ReadBundle error = %v, want %v", err, sandbox.ErrUnsafe)
			}
			assertEmptyDir(t, parent)
		})
	}
}

func TestReadBundleRejectsDuplicateAndConflictingNames(t *testing.T) {
	tests := map[string][]rawEntry{
		"duplicate file":      {file("logs/a", "1"), file("logs/a", "2")},
		"file under file":     {file("logs/a", "1"), file("logs/a/b", "2")},
		"file over directory": {file("logs/a/b", "1"), file("logs/a", "2")},
		"directory over file": {file("logs/a", "1"), {header: tar.Header{Name: "logs/a/", Typeflag: tar.TypeDir, Mode: 0o755}}},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			frame := resultFrame(t, entries...)
			if _, err := sandbox.ReadBundle(bytes.NewReader(frame), resultHeader, smallLimits(), parent); !errors.Is(err, sandbox.ErrUnsafe) && !errors.Is(err, sandbox.ErrMalformed) {
				t.Fatalf("ReadBundle error = %v, want rejection", err)
			}
			assertEmptyDir(t, parent)
		})
	}
}

func TestReadBundleEnforcesCountAndTotalLimits(t *testing.T) {
	tests := map[string][]rawEntry{
		"too many files":    {file("logs/1", ""), file("logs/2", ""), file("logs/3", ""), file("logs/4", ""), file("logs/5", "")},
		"oversize total":    {file("logs/1", strings.Repeat("x", 16)), file("logs/2", strings.Repeat("x", 9))},
		"oversize metadata": {{header: tar.Header{Name: "logs/1", Mode: 0o644, Typeflag: tar.TypeReg, PAXRecords: map[string]string{"comment": strings.Repeat("x", 64<<10)}}}},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			frame := resultFrame(t, entries...)
			if _, err := sandbox.ReadBundle(bytes.NewReader(frame), resultHeader, smallLimits(), parent); !errors.Is(err, sandbox.ErrLimit) {
				t.Fatalf("ReadBundle error = %v, want %v", err, sandbox.ErrLimit)
			}
			assertEmptyDir(t, parent)
		})
	}
}

// A header that declares a huge file is rejected from the header alone: the
// stream ends right after it, so reading or allocating its content would
// report truncation instead of the limit.
func TestReadBundleChecksLimitsBeforeReadingContent(t *testing.T) {
	tests := map[string]tar.Header{
		"oversize file":  {Name: "logs/huge.log", Mode: 0o644, Size: 1 << 40, Typeflag: tar.TypeReg},
		"oversize total": {Name: "logs/second.log", Mode: 0o644, Size: 16, Typeflag: tar.TypeReg},
	}
	for name, header := range tests {
		t.Run(name, func(t *testing.T) {
			var payload bytes.Buffer
			tw := tar.NewWriter(&payload)
			first := tar.Header{Name: "logs/first.log", Mode: 0o644, Size: 16, Typeflag: tar.TypeReg}
			if err := tw.WriteHeader(&first); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(bytes.Repeat([]byte("x"), 16)); err != nil {
				t.Fatal(err)
			}
			if err := tw.WriteHeader(&header); err != nil {
				t.Fatal(err)
			}
			frame := append(frameHead(byte(sandbox.FrameResult), testJobID, 3), payload.Bytes()...)
			parent := t.TempDir()
			_, err := sandbox.ReadBundle(bytes.NewReader(frame), resultHeader, smallLimits(), parent)
			if !errors.Is(err, sandbox.ErrLimit) {
				t.Fatalf("ReadBundle error = %v, want %v before reading content", err, sandbox.ErrLimit)
			}
			assertEmptyDir(t, parent)
		})
	}
}

func TestReadBundleRejectsMalformedFrames(t *testing.T) {
	valid := resultFrame(t, file("logs/run.log", "ok"))
	corruptDigest := bytes.Clone(valid)
	corruptDigest[len(corruptDigest)-1] ^= 0xff
	badMagic := bytes.Clone(valid)
	badMagic[0] = 'X'
	badVersion := bytes.Clone(valid)
	badVersion[4] = 2
	headLen := len(frameHead(byte(sandbox.FrameResult), testJobID, 3))
	tests := map[string][]byte{
		"empty":                 nil,
		"truncated header":      valid[:6],
		"truncated job id":      valid[:headLen-3],
		"bad magic":             badMagic,
		"unsupported version":   badVersion,
		"wrong kind":            rawFrame(t, byte(sandbox.FrameSnapshot), testJobID, 3, []rawEntry{file("logs/run.log", "ok")}),
		"wrong job":             rawFrame(t, byte(sandbox.FrameResult), "other-job", 3, []rawEntry{file("logs/run.log", "ok")}),
		"stale generation":      rawFrame(t, byte(sandbox.FrameResult), testJobID, 2, []rawEntry{file("logs/run.log", "ok")}),
		"truncated in content":  valid[:headLen+512+1],
		"truncated before end":  valid[:len(valid)-32-512],
		"missing digest":        valid[:len(valid)-32],
		"short digest":          valid[:len(valid)-1],
		"digest mismatch":       corruptDigest,
		"trailing data":         append(bytes.Clone(valid), 0),
		"not a tar payload":     append(frameHead(byte(sandbox.FrameResult), testJobID, 3), bytes.Repeat([]byte("z"), 1024)...),
		"zero-length job id":    rawFrame(t, byte(sandbox.FrameResult), "", 3, nil),
		"truncated after magic": valid[:4],
	}
	for name, frame := range tests {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			_, err := sandbox.ReadBundle(bytes.NewReader(frame), resultHeader, smallLimits(), parent)
			if !errors.Is(err, sandbox.ErrMalformed) {
				t.Fatalf("ReadBundle error = %v, want %v", err, sandbox.ErrMalformed)
			}
			assertEmptyDir(t, parent)
		})
	}
}

func TestWriteBundleRoundTripsSnapshotTree(t *testing.T) {
	root := t.TempDir()
	mustWrite(t, filepath.Join(root, "README.md"), "hello", 0o644)
	mustWrite(t, filepath.Join(root, "scripts", "run.sh"), "#!/bin/sh\n", 0o755)
	if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	header := sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: testJobID, Generation: 0}
	var frame bytes.Buffer
	if err := sandbox.WriteBundle(&frame, header, root, sandbox.SnapshotLimits()); err != nil {
		t.Fatalf("WriteBundle: %v", err)
	}
	bundle, err := sandbox.ReadBundle(&frame, header, sandbox.SnapshotLimits(), t.TempDir())
	if err != nil {
		t.Fatalf("ReadBundle: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(bundle.Dir, "README.md")); err != nil || string(got) != "hello" {
		t.Fatalf("README.md = %q, %v", got, err)
	}
	info, err := os.Stat(filepath.Join(bundle.Dir, "scripts", "run.sh"))
	if err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("run.sh lost its executable bit: %v, %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(bundle.Dir, "empty")); err != nil || !info.IsDir() {
		t.Fatalf("empty directory not kept: %v", err)
	}
	if len(bundle.Files) != 2 || bundle.Files[0].Kind != "" {
		t.Fatalf("snapshot files = %+v", bundle.Files)
	}
}

func TestWriteBundleRefusesLinksAndLimits(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		root := t.TempDir()
		mustWrite(t, filepath.Join(root, "logs", "run.log"), "ok", 0o644)
		if err := os.Symlink("/etc/passwd", filepath.Join(root, "logs", "secret")); err != nil {
			t.Fatal(err)
		}
		err := sandbox.WriteBundle(&bytes.Buffer{}, resultHeader, root, sandbox.ResultLimits())
		if !errors.Is(err, sandbox.ErrUnsafe) {
			t.Fatalf("WriteBundle error = %v, want %v", err, sandbox.ErrUnsafe)
		}
	})
	t.Run("oversize file", func(t *testing.T) {
		root := t.TempDir()
		mustWrite(t, filepath.Join(root, "logs", "run.log"), strings.Repeat("x", 17), 0o644)
		err := sandbox.WriteBundle(&bytes.Buffer{}, resultHeader, root, smallLimits())
		if !errors.Is(err, sandbox.ErrLimit) {
			t.Fatalf("WriteBundle error = %v, want %v", err, sandbox.ErrLimit)
		}
	})
	t.Run("unknown result kind", func(t *testing.T) {
		root := t.TempDir()
		mustWrite(t, filepath.Join(root, "secrets", "key"), "k", 0o644)
		err := sandbox.WriteBundle(&bytes.Buffer{}, resultHeader, root, sandbox.ResultLimits())
		if !errors.Is(err, sandbox.ErrUnsafe) {
			t.Fatalf("WriteBundle error = %v, want %v", err, sandbox.ErrUnsafe)
		}
	})
}

func mustWrite(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}
