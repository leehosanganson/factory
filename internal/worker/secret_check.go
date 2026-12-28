package restworker

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	restprovider "github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/secretscan"
)

// Read immutable objects in a scratch repository. In particular, neither
// replacement refs nor shallow boundaries in the agent's clone apply here.
type publicationScan struct {
	ctx       context.Context
	worktree  string
	env       []string
	remaining int
	pieces    []secretscan.Piece
}

var errIncomplete = errors.New("publication not fully checked")

func (s *publicationScan) git(limit int, args ...string) (string, error) {
	cmd := RemoteChangesGit(s.ctx, s.worktree, s.env, args...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", errIncomplete
	}
	if cmd.Start() != nil {
		return "", errIncomplete
	}
	data, err := io.ReadAll(io.LimitReader(pipe, int64(limit)+1))
	pipe.Close()
	if cmd.Wait() != nil || err != nil || len(data) > limit {
		return "", errIncomplete
	}
	return string(data), nil
}

func (s *publicationScan) add(path string, line int, text string) error {
	s.remaining -= len(text) + len(path)
	if s.remaining < 0 || len(text) > secretscan.MaxFile || len(s.pieces) >= 50000 {
		return errIncomplete
	}
	s.pieces = append(s.pieces, secretscan.Piece{Path: path, First: line, Text: text})
	return nil
}

func lockFile(path string) bool {
	switch filepath.Base(path) {
	case "go.sum", "go.work.sum", "gradle.lockfile", "deno.lock", "bun.lockb", "package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "Cargo.lock", "poetry.lock", "Pipfile.lock", "composer.lock", "bun.lock", "Gemfile.lock":
		return true
	}
	return false
}

// Diff blobs, not paths: no worktree attributes, quoting, textconv or
// rename heuristics. A rename is a deletion and a complete addition.
func (s *publicationScan) delta(base, tip string) error {
	args := []string{"diff-tree", "--root", "--no-commit-id", "-r", "-z", "--raw", "--no-renames", "--no-abbrev", "--no-ext-diff", "--no-textconv"}
	if base != "" {
		args = append(args, base)
	}
	raw, err := s.git(secretscan.MaxFile, append(args, tip)...)
	if err != nil {
		return err
	}
	for raw != "" {
		header, tail, ok := strings.Cut(raw, "\x00")
		if !ok {
			return errIncomplete
		}
		name, tail, ok := strings.Cut(tail, "\x00")
		if !ok || name == "" {
			return errIncomplete
		}
		raw = tail
		fields := strings.Fields(header)
		if len(fields) != 5 {
			return errIncomplete
		}
		if fields[4] == "D" {
			continue
		}
		if s.add("File name", 1, name) != nil {
			return errIncomplete
		}
		if fields[1] == "160000" || lockFile(name) {
			continue
		}
		old, newID := fields[2], fields[3]
		if old == newID {
			continue
		}
		data, err := s.git(secretscan.MaxFile, "cat-file", "blob", newID)
		if err != nil {
			return err
		}
		if secretscan.BinaryImage(data) {
			s.remaining -= len(data)
			if s.remaining < 0 {
				return errIncomplete
			}
			continue
		}
		if fields[0] == ":000000" || fields[0] == ":160000" {
			if s.add(name, 1, data) != nil {
				return errIncomplete
			}
			continue
		}
		size, err := s.git(32, "cat-file", "-s", old)
		n, parse := strconv.Atoi(strings.TrimSpace(size))
		if err != nil || parse != nil || n > secretscan.MaxFile {
			return errIncomplete
		}
		diff, err := s.git(4*secretscan.MaxFile, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--text", "-U0", old, newID)
		if err != nil {
			return err
		}
		if err = s.hunks(name, diff); err != nil {
			return err
		}
	}
	return nil
}

func (s *publicationScan) hunks(name, diff string) error {
	var added strings.Builder
	first := 0
	flush := func() error {
		if added.Len() == 0 {
			return nil
		}
		err := s.add(name, first, added.String())
		added.Reset()
		return err
	}
	for line := range strings.SplitSeq(diff, "\n") {
		if strings.HasPrefix(line, "@@ ") {
			if err := flush(); err != nil {
				return err
			}
			fields := strings.Fields(line)
			if len(fields) < 4 {
				return errIncomplete
			}
			start, _, _ := strings.Cut(fields[2], ",")
			n, err := strconv.Atoi(start)
			if err != nil {
				return errIncomplete
			}
			first = n
		} else if first > 0 && strings.HasPrefix(line, "+") {
			added.WriteString(line[1:])
			added.WriteByte('\n')
		} else if strings.HasPrefix(line, `\ `) && added.Len() > 0 {
			// Git adds a newline before its "No newline" marker.
			if err := s.add(name, first, strings.TrimSuffix(added.String(), "\n")); err != nil {
				return err
			}
			added.Reset()
		}
	}
	return flush()
}

func (s *publicationScan) history(base, tip string) error {
	revisions, err := s.git(secretscan.MaxFile, "rev-list", "--parents", tip, "^"+base)
	if err != nil {
		return err
	}
	for line := range strings.Lines(revisions) {
		ids := strings.Fields(line)
		if len(ids) == 0 {
			return errIncomplete
		}
		raw, err := s.git(secretscan.MaxFile, "cat-file", "commit", ids[0])
		if err != nil {
			return err
		}
		_, message, ok := strings.Cut(raw, "\n\n")
		if !ok || s.add("Commit message", 1, message) != nil {
			return errIncomplete
		}
		// All parents are walked independently. The first-parent delta also
		// covers changes introduced by the merge itself.
		parent := ""
		if len(ids) > 1 {
			parent = ids[1]
		}
		if err = s.delta(parent, ids[0]); err != nil {
			return err
		}
	}
	return nil
}

// CheckPublication returns the exact commit to send. A retry cannot rewrite
// history: its intent is already bound to a particular object.
func CheckPublication(parent context.Context, worktree, base, tip string, change restprovider.Change, join bool) (string, secretscan.Result) {
	ctx, cancel := context.WithTimeout(parent, secretscan.Timeout)
	defer cancel()
	incomplete := secretscan.Result{}
	if len(base) != len(tip) || len(base) != 40 && len(base) != 64 {
		return tip, incomplete
	}
	if _, err := hex.DecodeString(base + tip); err != nil {
		return tip, incomplete
	}
	common, err := RemoteChangesOutput(RemoteChangesGit(ctx, worktree, nil, "rev-parse", "--git-common-dir"))
	if err != nil || strings.ContainsRune(common, os.PathListSeparator) {
		return tip, incomplete
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(worktree, common)
	}
	scratch, err := os.MkdirTemp("", "factory-scan-")
	if err != nil {
		return tip, incomplete
	}
	defer os.RemoveAll(scratch)
	format := "sha1"
	if len(tip) == 64 {
		format = "sha256"
	}
	if prepareChangesObjects(scratch, format) != nil {
		return tip, incomplete
	}
	s := publicationScan{ctx: ctx, worktree: worktree, env: RemoteChangesEnv(scratch, scratch, common), remaining: secretscan.MaxTotal}
	if s.add("Pull request title", 1, change.Title()) != nil || s.add("Pull request body", 1, change.Summary()) != nil {
		return tip, incomplete
	}
	description := s.pieces
	if s.history(base, tip) != nil {
		return tip, incomplete
	}
	result := secretscan.Scan(ctx, s.pieces)
	if !join || !result.Checked || result.Clean() {
		return tip, result
	}
	s.pieces = description
	if s.delta(base, tip) != nil {
		return tip, incomplete
	}
	if net := secretscan.Scan(ctx, s.pieces); !net.Clean() {
		return tip, net
	}
	tree, err := s.git(128, "rev-parse", tip+"^{tree}")
	if err != nil {
		return tip, incomplete
	}
	// Write only a new commit, retaining the verified tree and trusted parent.
	s.env = append(s.env, "GIT_OBJECT_DIRECTORY="+filepath.Join(common, "objects"))
	joined, err := s.git(128, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit-tree", strings.TrimSpace(tree), "-p", base, "-m", "Factory work\n\nFactory-Job: "+change.JobID)
	if err != nil {
		return tip, incomplete
	}
	joined = strings.TrimSpace(joined)
	s.pieces = description
	if s.history(base, joined) != nil {
		return tip, incomplete
	}
	checked := secretscan.Scan(ctx, s.pieces)
	if !checked.Clean() {
		return tip, checked
	}
	if RemoteChangesGit(ctx, worktree, nil, "update-ref", "HEAD", joined, tip).Run() != nil {
		return tip, incomplete
	}
	return joined, checked
}
