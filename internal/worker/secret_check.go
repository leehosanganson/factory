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
	blobs     map[int]string // the blob that a piece comes from
	bases     []string
	objects   *objectReader
	commits   map[string]commitObject
	sent      map[string]bool // commits proven reachable from a published base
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
	for _, id := range []string{base, tip} {
		if id == "" {
			continue
		}
		c, err := s.commit(id)
		if err != nil {
			return err
		}
		if _, err = s.object("tree", c.tree, secretscan.MaxFile); err != nil {
			return err
		}
	}
	args := []string{"diff-tree", "--root", "--no-commit-id", "-r", "-t", "-z", "--raw", "--no-renames", "--no-abbrev", "--no-ext-diff", "--no-textconv"}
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
		// Git listed the files from these folders, so check them too.
		if fields[0] == ":040000" {
			if _, err := s.object("tree", fields[2], secretscan.MaxFile); err != nil {
				return err
			}
		}
		if fields[1] == "040000" {
			if _, err := s.object("tree", fields[3], secretscan.MaxFile); err != nil {
				return err
			}
			continue
		}
		if fields[4] == "D" {
			continue
		}
		// A first-parent merge diff also lists unchanged files from the project.
		if len(s.bases) > 1 && s.contains(s.bases[1], name, fields[3]) {
			continue
		}
		if s.add("File name", 1, name) != nil {
			return errIncomplete
		}
		if fields[1] == "160000" {
			continue
		}
		old, newID := fields[2], fields[3]
		if old == newID {
			continue
		}
		if lockFile(name) {
			if fields[0] == ":000000" || fields[0] == ":160000" {
				old = ""
			}
			if err := s.knownInLockFile(name, old, newID); err != nil {
				return err
			}
			continue
		}
		if size, err := s.git(32, "cat-file", "-s", newID); err != nil {
			return errIncomplete
		} else if n, err := strconv.Atoi(strings.TrimSpace(size)); err != nil || n > secretscan.MaxFile {
			// Too large to read, but fine when the remote already has it.
			if err == nil && s.published(newID) {
				continue
			}
			return errIncomplete
		}
		data, err := s.object("blob", newID, secretscan.MaxFile)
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
		first := len(s.pieces)
		if fields[0] == ":000000" || fields[0] == ":160000" {
			if s.add(name, 1, data) != nil {
				return errIncomplete
			}
			s.blobs[first] = newID
			continue
		}
		if _, err = s.object("blob", old, secretscan.MaxFile); err != nil {
			return err
		}
		diff, err := s.git(4*secretscan.MaxFile, "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--text", "-U0", old, newID)
		if err != nil {
			return err
		}
		if err = s.hunks(name, diff); err != nil {
			return err
		}
		for i := first; i < len(s.pieces); i++ {
			s.blobs[i] = newID
		}
	}
	return nil
}

// knownInLockFile looks for known texts only: the checksums in a lock file look like secrets to the rules.
func (s *publicationScan) knownInLockFile(name, old, newID string) error {
	if len(secretscan.Known(s.ctx)) == 0 {
		return nil
	}
	text, err := s.object("blob", newID, secretscan.MaxTotal)
	if err != nil {
		return err
	}
	before := ""
	if old != "" {
		if before, err = s.object("blob", old, secretscan.MaxTotal); err != nil {
			return err
		}
	}
	for _, match := range secretscan.FindKnown(s.ctx, text, before) {
		if err := s.add(name, match.Line+1, match.Text); err != nil {
			return err
		}
		s.blobs[len(s.pieces)-1] = newID
	}
	return s.ctx.Err()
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

func (s *publicationScan) history(tip string) error {
	revisions, err := s.git(secretscan.MaxFile, append([]string{"rev-list", tip, "--not"}, s.bases...)...)
	if err != nil {
		return err
	}
	unsent := strings.Fields(revisions)
	// Every commit that this push can reach must be listed or already sent.
	reached := []string{tip}
	for _, id := range unsent {
		c, err := s.commit(id)
		if err != nil {
			return err
		}
		if s.add("Commit headers", 1, c.headers) != nil || s.add("Commit message", 1, c.message) != nil {
			return errIncomplete
		}
		// All parents are walked independently. The first-parent delta also
		// covers changes introduced by the merge itself.
		parent := ""
		if len(c.parents) > 0 {
			parent = c.parents[0]
		}
		if err = s.delta(parent, id); err != nil {
			return err
		}
		reached = append(reached, c.parents...)
	}
	listed := map[string]bool{}
	for _, id := range unsent {
		listed[id] = true
	}
	for _, id := range reached {
		if !listed[id] && !s.ancestor(id) {
			return errIncomplete
		}
	}
	return nil
}

// restart keeps only the pull request title and body.
func (s *publicationScan) restart() {
	s.pieces = s.pieces[:2]
	clear(s.blobs)
}

// JoinedRefs names, for each commit that CheckPublication made in place of others, the last commit it replaced. The
// removal of a finished ticket's copy would otherwise find those in the reflog and take them for unsent work.
const JoinedRefs = "refs/factory/joined/"

// CheckPublication returns the exact commit to send. A retry cannot rewrite
// history: its intent is already bound to a particular object.
func CheckPublication(parent context.Context, worktree, base, tip string, change restprovider.Change, join bool) (string, secretscan.Result) {
	ctx, cancel := context.WithTimeout(parent, secretscan.Timeout)
	defer cancel()
	incomplete := secretscan.Incomplete()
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
	s := publicationScan{ctx: ctx, worktree: worktree, env: RemoteChangesEnv(scratch, scratch, common), remaining: secretscan.MaxTotal, blobs: map[int]string{}, bases: []string{base}, commits: map[string]commitObject{}, sent: map[string]bool{base: true}}
	defer s.close()
	// CloneUpdate checked this ID in the Worker's private clone. Never infer
	// it from a merge parent or a remote-tracking ref in the ticket checkout.
	if project := change.ReviewBase; project != "" && project != base {
		if _, err := hex.DecodeString(project); err != nil || len(project) != len(base) {
			return tip, incomplete
		}
		s.bases = append(s.bases, project)
		s.sent[project] = true
	}
	if s.add("Pull request title", 1, change.Title()) != nil || s.add("Pull request body", 1, change.Summary()) != nil {
		return tip, incomplete
	}
	if s.history(tip) != nil {
		return tip, incomplete
	}
	result := s.scan()
	if !join || !result.Checked || result.Clean() {
		return tip, result
	}
	s.restart()
	if s.delta(base, tip) != nil {
		return tip, incomplete
	}
	if net := s.scan(); !net.Clean() {
		return tip, net
	}
	last, err := s.commit(tip)
	if err != nil {
		return tip, incomplete
	}
	// Keep the verified tree, but parent it only on published commits, never a held local draft.
	args := []string{"-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit-tree", last.tree}
	if change.ReviewBase != "" {
		args = append(args, "-p", change.ReviewHead, "-p", change.ReviewBase)
	} else {
		args = append(args, "-p", base)
	}
	s.env = append(s.env, "GIT_OBJECT_DIRECTORY="+filepath.Join(common, "objects"))
	joined, err := s.git(128, append(args, "-m", "Factory work\n\nFactory-Job: "+change.JobID)...)
	if err != nil {
		return tip, incomplete
	}
	joined = strings.TrimSpace(joined)
	s.restart()
	if s.history(joined) != nil {
		return tip, incomplete
	}
	checked := s.scan()
	if !checked.Clean() {
		return tip, checked
	}
	if RemoteChangesGit(ctx, worktree, nil, "update-ref", JoinedRefs+joined, tip).Run() != nil ||
		RemoteChangesGit(ctx, worktree, nil, "update-ref", "HEAD", joined, tip).Run() != nil {
		return tip, incomplete
	}
	return joined, checked
}
