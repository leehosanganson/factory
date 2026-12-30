package sandbox

import (
	"context"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

var proofLink = regexp.MustCompile(`!?\[([^]\n]*)\]\(evidence/([^)\n]*)\)`)

// ProofText leaves a readable caption instead of a broken local link in the ticket's copy of a report.
func ProofText(text string, withhold bool) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !proofLink.MatchString(line) {
			continue
		}
		if withhold {
			lines[i] = "Proof withheld: unsafe name or caption."
		} else {
			lines[i] = proofLink.ReplaceAllString(line, "$1")
		}
	}
	return strings.Join(lines, "\n")
}

var publicMedia = regexp.MustCompile(`(?i)!\[[^]]*\]\(https://|<(img|video)\s|https://github\.com/user-attachments/assets/|https://[^\s]+\.(png|jpe?g|gif|webp|mp4|webm|mov)|\[[^]]*(video|recording|film|clip|demo|walkthrough|screencast|screenshot|picture)[^]]*\]\(https://|No picture:\s*\S`)

// PublicationProof keeps a reason in each affected row. The repository's
// PR check also requires the reason on a line of its own after the table.
func PublicationProof(text string, withhold bool) string {
	reason := "No picture: the picture is on the Factory ticket"
	if withhold {
		reason = "No picture: the proof was withheld because its name or caption is unsafe"
	}
	lines := strings.Split(text, "\n")
	note := false
	for i, line := range lines {
		row := strings.HasPrefix(strings.TrimSpace(line), "|")
		if proofLink.MatchString(line) {
			line = ProofText(line, withhold)
			note = note || withhold
			if row && !withhold && !publicMedia.MatchString(line) {
				// Keep the notice in the evidence cell, not the test column.
				match := proofLink.FindStringSubmatch(lines[i])
				before, after, _ := strings.Cut(lines[i], match[0])
				line = before + match[1] + ". " + reason + ProofText(after, false)
				note = true
			}
		}
		if note && (i+1 == len(lines) || !strings.HasPrefix(strings.TrimSpace(lines[i+1]), "|")) {
			line += "\n\n" + reason
			note = false
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

func proofLabel(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	if len(s) > 512 {
		n := 512
		for !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	return s
}

const UnsafeProof = "unsafe name or caption"

// ProofReport reads only flat, named files in Markdown table rows. Never walk the agent's directory.
func ProofReport(ctx context.Context, root *os.Root, dir, report string) []restjobs.ProofFile {
	var refs []restjobs.Proof
	var pieces []string
	for line := range strings.SplitSeq(report, "\n") {
		matches := proofLink.FindAllStringSubmatch(line, -1)
		if len(matches) == 0 {
			continue
		}
		row, table := strings.CutPrefix(strings.TrimSpace(line), "|")
		requirement, _, ok := strings.Cut(row, "|")
		if table && ok {
			pieces = append(pieces, requirement)
		}
		for _, m := range matches {
			pieces = append(pieces, m[1], m[2])
			if table && ok {
				refs = append(refs, restjobs.Proof{Name: m[2], Caption: m[1], Requirement: requirement})
			}
		}
	}
	if len(pieces) == 0 {
		return nil
	}
	if !restjobs.ProofTextSafe(ctx, pieces) {
		return []restjobs.ProofFile{{Proof: restjobs.Proof{Name: "Proof", Reason: UnsafeProof}}}
	}
	var files []restjobs.ProofFile
	seen := map[string]bool{}
	for _, ref := range refs {
		if seen[ref.Name] {
			continue
		}
		seen[ref.Name] = true
		ref.Caption = proofLabel(ref.Caption)
		ref.Requirement = proofLabel(ref.Requirement)
		files = append(files, restjobs.ProofFile{Proof: ref})
		if len(files) == restjobs.MaxHandInFiles {
			break
		}
	}
	if len(files) == 0 {
		return nil
	}
	folder := path.Join(dir, "evidence")
	ordinaryDir := func(name string) bool { info, err := root.Lstat(name); return err == nil && info.IsDir() }
	available := ordinaryDir(dir) && ordinaryDir(folder)
	// The Docker helper returns refusal reasons, never links or oversized files.
	refusals := path.Join(dir, HandInLinks, "evidence")
	returned := dir != HandInDir && ordinaryDir(dir) && ordinaryDir(path.Join(dir, HandInLinks)) && ordinaryDir(refusals)
	var limits restjobs.ProofLimits
	for i := range files {
		f := &files[i]
		if len(f.Name) > 512 || strings.IndexFunc(f.Name, unicode.IsControl) >= 0 {
			f.Name = proofLabel(f.Name)
			f.Reason = "invalid file name"
			continue
		}
		if f.Name == "" || f.Name == "." || f.Name == ".." || strings.ContainsAny(f.Name, "/\\") || len(f.Name) > 255 {
			f.Reason = "invalid file name"
			continue
		}
		if returned {
			if data, reason := readProof(root, path.Join(refusals, f.Name)); reason == "" && len(data) > 0 && len(data) < 100 {
				f.Reason = string(data)
				continue
			}
		}
		if !available {
			f.Reason = "missing or linked evidence folder"
			if dir != HandInDir {
				f.Reason = "missing or too large for the sandbox result"
			}
			continue
		}
		f.Data, f.Reason = readProof(root, path.Join(folder, f.Name))
		if dir != HandInDir && f.Reason == "missing, linked or unreadable file" {
			f.Reason = "missing or too large for the sandbox result"
		}
		limits.Check(f)
	}
	return files
}

func readProof(root *os.Root, name string) ([]byte, string) {
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() {
		return nil, "missing, linked or unreadable file"
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, "missing, linked or unreadable file"
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(before, info) || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, "not an ordinary file"
	}
	if info.Size() > restjobs.MaxProofBytes {
		return nil, "over 4 MB"
	}
	data, err := io.ReadAll(io.LimitReader(f, restjobs.MaxProofBytes+1))
	if err != nil {
		return nil, "read failed"
	}
	return data, ""
}
