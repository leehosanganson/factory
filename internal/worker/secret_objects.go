package restworker

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/secretscan"
)

// Git trusts the names in the agent's object store: it checks a hash only for
// some objects, and never against a pack index. The remote names what it gets
// from the content. So every object the check relies on is hashed here.
type objectReader struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

type commitObject struct {
	tree             string
	parents          []string
	headers, message string
}

func (s *publicationScan) object(kind, id string, limit int) (string, error) {
	if s.objects == nil {
		cmd := RemoteChangesGit(s.ctx, s.worktree, s.env, "cat-file", "--batch")
		in, err := cmd.StdinPipe()
		if err != nil {
			return "", errIncomplete
		}
		out, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return "", errIncomplete
		}
		s.objects = &objectReader{cmd, in, bufio.NewReader(out)}
	}
	if _, err := io.WriteString(s.objects.in, id+"\n"); err != nil {
		return "", errIncomplete
	}
	header, err := s.objects.out.ReadString('\n')
	if err != nil {
		return "", errIncomplete
	}
	size, ok := strings.CutPrefix(strings.TrimSuffix(header, "\n"), id+" "+kind+" ")
	n, err := strconv.Atoi(size)
	if !ok || err != nil || n < 0 || n > limit {
		return "", errIncomplete
	}
	data := make([]byte, n+1)
	if _, err = io.ReadFull(s.objects.out, data); err != nil {
		return "", errIncomplete
	}
	data = data[:n]
	hash := sha1.New()
	if len(id) == 64 {
		hash = sha256.New()
	}
	fmt.Fprintf(hash, "%s %d\x00", kind, n)
	hash.Write(data)
	if hex.EncodeToString(hash.Sum(nil)) != id {
		return "", errIncomplete
	}
	return string(data), nil
}

func (s *publicationScan) close() {
	if s.objects != nil {
		_ = s.objects.cmd.Process.Kill()
		_ = s.objects.cmd.Wait()
	}
}

func (s *publicationScan) commit(id string) (commitObject, error) {
	if c, ok := s.commits[id]; ok {
		return c, nil
	}
	var c commitObject
	raw, err := s.object("commit", id, secretscan.MaxFile)
	if err != nil {
		return c, err
	}
	headers, message, ok := strings.Cut(raw, "\n\n")
	first, headers, _ := strings.Cut(headers, "\n")
	tree, found := strings.CutPrefix(first, "tree ")
	if !ok || !found {
		return c, errIncomplete
	}
	for strings.HasPrefix(headers, "parent ") {
		var parent string
		parent, headers, _ = strings.Cut(headers, "\n")
		c.parents = append(c.parents, strings.TrimPrefix(parent, "parent "))
	}
	c.tree, c.headers, c.message = tree, headers, message
	s.commits[id] = c
	return c, nil
}

// ancestor proves that id was already published with one of the bases.
func (s *publicationScan) ancestor(id string) bool {
	if s.sent[id] {
		return true
	}
	path, err := s.git(secretscan.MaxTotal, append([]string{"rev-list", "--topo-order", "--ancestry-path", "^" + id}, s.bases...)...)
	if err != nil {
		return false
	}
	for next := range strings.Lines(path) {
		next = strings.TrimSpace(next)
		if !s.sent[next] {
			continue
		}
		c, err := s.commit(next)
		if err != nil {
			return false
		}
		for _, parent := range c.parents {
			s.sent[parent] = true
		}
	}
	return s.sent[id]
}

func (s *publicationScan) contains(commit, path, blob string) bool {
	c, err := s.commit(commit)
	if err != nil {
		return false
	}
	id := c.tree
	for part := range strings.SplitSeq(path, "/") {
		tree, err := s.object("tree", id, secretscan.MaxFile)
		if err != nil {
			return false
		}
		size, next := len(id)/2, ""
		for next == "" {
			entry, rest, ok := strings.Cut(tree, "\x00")
			if !ok || len(rest) < size {
				return false
			}
			if mode, name, _ := strings.Cut(entry, " "); name == part && mode != "160000" {
				next = hex.EncodeToString([]byte(rest[:size]))
			}
			tree = rest[size:]
		}
		id = next
	}
	return id == blob
}

func (s *publicationScan) published(blob string) bool {
	return slices.ContainsFunc(s.bases, func(base string) bool {
		return s.publishedFrom(base, blob)
	})
}

// Git finds a likely place, and the verified objects have to confirm it.
func (s *publicationScan) publishedFrom(base, blob string) bool {
	files, err := s.git(secretscan.MaxTotal, "ls-tree", "-r", "-z", "--full-tree", base)
	if err != nil {
		return false
	}
	for entry := range strings.SplitSeq(files, "\x00") {
		if meta, name, _ := strings.Cut(entry, "\t"); strings.HasSuffix(meta, " "+blob) {
			return s.contains(base, name, blob)
		}
	}
	found, err := s.git(secretscan.MaxFile, "log", "-1", "-m", "--root", "--no-renames", "--raw", "--no-abbrev", "--no-ext-diff", "--no-textconv", "-z", "--format=%H", "--find-object="+blob, base)
	fields := strings.Split(found, "\x00")
	if err != nil || len(fields) < 3 || !s.ancestor(fields[0]) {
		return false
	}
	c, err := s.commit(fields[0])
	// The commit may have removed the file, so look at what it started from too.
	return err == nil && slices.ContainsFunc(append([]string{fields[0]}, c.parents...), func(id string) bool {
		return s.contains(id, fields[2], blob)
	})
}

// scan leaves out content that the remote already has, under whatever name.
// Looking for it can be slow, so only do that for content with a finding.
func (s *publicationScan) scan() secretscan.Result {
	result := secretscan.Scan(s.ctx, s.pieces)
	if !result.Checked || result.Clean() {
		return result
	}
	parent := s.ctx
	defer func() { s.ctx = parent }()
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	s.ctx = ctx
	known := map[string]bool{}
	var left []secretscan.Piece
	for i, piece := range s.pieces {
		if blob := s.blobs[i]; blob != "" && !secretscan.Scan(ctx, []secretscan.Piece{piece}).Clean() {
			if _, ok := known[blob]; !ok {
				known[blob] = s.published(blob)
			}
			if known[blob] {
				continue
			}
		}
		left = append(left, piece)
	}
	if len(left) == len(s.pieces) {
		return result
	}
	return secretscan.Scan(parent, left)
}
