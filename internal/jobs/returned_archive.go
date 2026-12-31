package restjobs

import (
	"archive/zip"
	"bytes"
	"io"
	"io/fs"
	"path"
	"strings"
)

// CheckReturnedArchive never extracts files to disk. The Worker checks credentials
// before upload; the Controller independently checks the archive before publication.
func CheckReturnedArchive(data []byte, private func([]byte) bool) (canvas bool, refusal string) {
	const (
		unreadable = "Cannot check this archive. Use an unencrypted, readable ZIP."
		tooMany    = "Archive limit: 1,000 entries."
		tooLarge   = "Archive limit: 200 MiB unpacked."
		maxEntries = 1000
	)
	// Bound central-directory allocation before zip.NewReader builds its file list.
	if bytes.Count(data, []byte("PK\x01\x02")) > maxEntries {
		return false, tooMany
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) == 0 {
		return false, unreadable
	}
	if len(z.File) > maxEntries {
		return false, tooMany
	}
	left := uint64(MaxReturnedTotal)
	for _, entry := range z.File {
		if entry.UncompressedSize64 > left {
			return false, tooLarge
		}
		left -= entry.UncompressedSize64
		if entry.Flags&1 != 0 || !fs.ValidPath(strings.TrimSuffix(entry.Name, "/")) || strings.Contains(entry.Name, "\\") {
			return false, unreadable
		}
		if entry.FileInfo().IsDir() && entry.UncompressedSize64 == 0 && entry.CompressedSize64 == 0 {
			continue
		}
		if !entry.Mode().IsRegular() {
			return false, "Archive links and special files are not accepted."
		}
		r, err := entry.Open()
		if err != nil {
			return false, unreadable
		}
		b, err := io.ReadAll(io.LimitReader(r, int64(entry.UncompressedSize64)+1))
		closeErr := r.Close()
		if err != nil || closeErr != nil || uint64(len(b)) != entry.UncompressedSize64 {
			return false, unreadable
		}
		if nestedArchive(entry.Name, b) {
			return false, "Archives inside archives are not accepted."
		}
		if private != nil && private(b) {
			return false, "Archive contains a private key or token."
		}
		canvas = canvas || entry.Name == "canvas.fig"
	}
	return canvas, ""
}

func nestedArchive(name string, data []byte) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".zip", ".gz", ".tar", ".tgz", ".7z", ".rar", ".xz", ".bz2", ".zst":
		return true
	}
	for _, magic := range []string{"PK\x03\x04", "PK\x05\x06", "PK\x07\x08", "\x1f\x8b", "7z\xbc\xaf\x27\x1c", "Rar!\x1a\x07", "\xfd7zXZ\x00", "BZh", "\x28\xb5\x2f\xfd"} {
		if bytes.HasPrefix(data, []byte(magic)) {
			return true
		}
	}
	return len(data) >= 262 && string(data[257:262]) == "ustar"
}
