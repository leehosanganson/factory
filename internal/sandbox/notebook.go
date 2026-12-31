package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Keep deleted inodes alive until collection so new files cannot reuse their identities.
type Notebook map[string]*os.File

// MaxNoteReportBytes bounds what a hostile report can make the Worker allocate while decoding it.
const MaxNoteReportBytes = 1 << 20

// NoteEntry has a SHA256 instead of its bytes when the file is as it was before the turn.
type NoteEntry struct {
	Path, Original, Kind string
	Size                 int64
	SHA256               string `json:",omitempty"`
	Source               string `json:"-"`
}
type NoteReport struct {
	Entries []NoteEntry
	Linked  []string
	Count   int
}

func (n Notebook) Collect(dir string) (NoteReport, error) {
	var r NoteReport
	original := map[string]os.FileInfo{}
	for name, f := range n {
		info, err := f.Stat()
		if err != nil {
			return r, err
		}
		if info.Sys().(*syscall.Stat_t).Nlink > 0 {
			original[name] = info
		}
	}
	pages, err := os.Lstat(filepath.Join(dir, "pages"))
	if err != nil || !os.SameFile(pages, original["pages"]) {
		return r, ErrUnsafe
	}
	for _, prefix := range []string{"", "pages/"} {
		folder := filepath.Join(dir, prefix)
		entries, err := os.ReadDir(folder)
		if err != nil || len(entries)+r.Count > ResultLimits().MaxEntries {
			return r, ErrUnsafe
		}
		for _, d := range entries {
			info, err := d.Info()
			if err != nil {
				return r, err
			}
			e := NoteEntry{Path: prefix + d.Name(), Kind: info.Mode().Type().String(), Size: info.Size()}
			if info.Mode().IsRegular() && info.Sys().(*syscall.Stat_t).Nlink != 1 {
				e.Kind = "hardlink"
			} else if info.Mode().IsRegular() && prefix == "" {
				// The agent's own scratch files are named and never sent.
				e.Kind = "scratch"
			}
			if e.Regular() {
				e.Source = e.Path
			}
			for name, old := range original {
				if os.SameFile(old, info) {
					e.Original = name
					delete(original, name)
					break
				}
			}
			r.Entries = append(r.Entries, e)
			r.Count++
		}
	}
	for name := range original {
		r.Linked = append(r.Linked, name)
	}
	return r, nil
}

func (e NoteEntry) Regular() bool {
	return e.Kind == os.FileMode(0).String() && e.Size <= ResultLimits().MaxFileBytes
}

func ReadNoteReport(bundle Bundle) (NoteReport, error) {
	var r NoteReport
	data, ok, err := readBundleFile(bundle, "notebook/report.json", MaxNoteReportBytes)
	if err != nil || !ok || decodeStrict(data, &r) != nil || len(r.Entries) != r.Count || r.Count > ResultLimits().MaxEntries || len(r.Linked) > ResultLimits().MaxEntries {
		return r, ErrMalformed
	}
	sizes := map[string]int64{}
	for _, file := range bundle.Files {
		if file.Kind == KindNotebook {
			sizes[file.Path] = file.Size
		}
	}
	seen := map[string]bool{}
	for i, e := range r.Entries {
		name := strings.TrimPrefix(e.Path, "pages/")
		if !validPath(e.Path) || strings.Contains(name, "/") || len(name) > 255 || seen[e.Path] || e.Size < 0 || e.Kind == "" {
			return r, ErrMalformed
		}
		seen[e.Path] = true
		if e.Path == "pages" && (e.Original != "pages" || e.Kind != os.ModeDir.String()) {
			return r, ErrMalformed
		}
		if e.Regular() && e.SHA256 == "" {
			source := fmt.Sprintf("notebook/%d", i)
			if size, ok := sizes[source]; !ok || size != e.Size {
				return r, ErrMalformed
			}
			r.Entries[i].Source = source
			delete(sizes, source)
		}
	}
	if !seen["pages"] || len(sizes) != 1 {
		return r, ErrMalformed
	}
	return r, nil
}
