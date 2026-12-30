package sandbox

import (
	"context"
	"io"
	"os"
	"path"
	"regexp"
	"strings"
	"syscall"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

var proofLink = regexp.MustCompile(`!?\[([^]\n]*)\]\(evidence/([^)\n]*)\)`)

// ProofText leaves a readable caption instead of a broken local link in the ticket's copy of a report.
func ProofText(text string, withhold bool) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "|") || !proofLink.MatchString(line) {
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

const UnsafeProof = "unsafe name or caption"

// ProofReport reads only flat, named files in Markdown table rows. Never walk the agent's directory.
func ProofReport(ctx context.Context, root *os.Root, dir, report string) []restjobs.ProofFile {
	var files []restjobs.ProofFile
	seen := map[string]bool{}
	for line := range strings.SplitSeq(report, "\n") {
		row := strings.TrimSpace(line)
		if !strings.HasPrefix(row, "|") {
			continue
		}
		requirement, _, ok := strings.Cut(row[1:], "|")
		if !ok {
			continue
		}
		for _, match := range proofLink.FindAllStringSubmatch(row, restjobs.MaxHandInFiles) {
			name := match[2]
			if seen[name] || len(files) == restjobs.MaxHandInFiles {
				continue
			}
			seen[name] = true
			files = append(files, restjobs.ProofFile{Proof: restjobs.Proof{Name: name, Caption: match[1], Requirement: strings.TrimSpace(requirement)}})
		}
	}
	if len(files) == 0 {
		return nil
	}
	if !restjobs.ProofSafe(ctx, files) {
		return []restjobs.ProofFile{{Proof: restjobs.Proof{Name: "Proof", Reason: UnsafeProof}}}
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
			continue
		}
		f.Data, f.Reason = readProof(root, path.Join(folder, f.Name))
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
