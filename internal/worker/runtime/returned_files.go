package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"strings"
	"syscall"
	"time"
	"unicode"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

func (c *remoteWorkerClient) sendPiece(ctx context.Context, a remoteWorkerAttempt, p restjobs.FilePiece) int {
	body := struct {
		remoteWorkerAttemptRequest
		restjobs.FilePiece
	}{remoteWorkerAttemptRequest{a.Generation, a.OwnerToken, a.WorkerID, a.BootID}, p}
	for n := 0; n < 3; n++ {
		request, cancel := context.WithTimeout(ctx, 15*time.Second)
		status, err := c.do(request, http.MethodPost, remoteAttemptPath(a.JobID, "file"), body, nil)
		cancel()
		if err == nil || status == http.StatusUnprocessableEntity {
			return status
		}
		if status >= 400 && status < 500 && status != 429 {
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(time.Duration(n+1) * 100 * time.Millisecond):
		}
	}
	return 0
}

func (f *handInFolder) withUploadWarning(reply string) string {
	if f != nil && f.unreported {
		return "Some files could not be returned. Check file storage and retry.\n\n" + reply
	}
	return reply
}

// Run before the workspace and hand-in are removed, even after a failed turn.
func (f *handInFolder) uploadFiles(ctx context.Context, c *remoteWorkerClient, claim remoteWorkerClaim) bool {
	if f == nil || !f.files {
		return false
	}
	base := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(base, 2*time.Minute)
	defer cancel()
	// Reserve time for all outstanding refusals even if the upload times out.
	reports, stop := context.WithTimeout(base, 2*time.Minute+30*time.Second)
	defer stop()
	report := func(name, reason string) {
		if c.sendPiece(reports, claim.Attempt, restjobs.FilePiece{Name: name, Refusal: reason}) != http.StatusNoContent {
			f.unreported = true
			log.Printf("job %s: could not report a refused file", claim.Job.ID)
		}
	}
	secrets := attemptSecrets(c, claim)
	private := func(b []byte) bool {
		for _, secret := range secrets {
			if secret != "" && bytes.Contains(b, []byte(secret[:min(len(secret), minSecretPrefix)])) {
				return true
			}
		}
		return false
	}
	returned := false
	count, total := 0, 0
	err := f.open(func(root *os.Root) error {
		info, err := root.Lstat(f.name)
		if err != nil || !info.IsDir() {
			return fs.ErrInvalid
		}
		for _, folder := range []string{"files", sandbox.HandInLinks + "/files", ".withheld/files"} {
			dir := path.Join(f.name, folder)
			if info, err := root.Lstat(dir); os.IsNotExist(err) {
				continue
			} else if err != nil || !info.IsDir() {
				report("files", "Expected a folder, not a file or link.")
				continue
			}
			err := fs.WalkDir(root.FS(), dir, func(file string, entry fs.DirEntry, err error) error {
				if entry != nil && entry.IsDir() && err == nil {
					return nil
				}
				count++
				if count > 2*restjobs.MaxReturnedFiles {
					report("Other files", "Limit: 40 files per run.")
					return fs.SkipAll
				}
				name := redactAttemptSecrets(strings.TrimPrefix(file, dir+"/"), c, claim)
				if len(name) > 512 || strings.ContainsFunc(name, unicode.IsControl) || strings.Contains(name, "\\") || !fs.ValidPath(name) {
					report(fmt.Sprintf("File %d", count), "Invalid name or path over 512 bytes.")
					return nil
				}
				switch {
				case count > restjobs.MaxReturnedFiles:
					report(name, "Limit: 40 files per run.")
				case err != nil:
					report(name, "Could not read file.")
				case folder == ".withheld/files":
					report(name, "Unreadable, private, unsafe archive or over the sandbox limit (16 MB per file, 64 MB result).")
				case folder != "files" || entry.Type()&fs.ModeSymlink != 0:
					report(name, "Links are not accepted.")
				case ctx.Err() != nil:
					report(name, "Upload timed out. Retry with fewer files.")
				default:
					data, reason := readReturn(root, file, restjobs.MaxReturnedTotal-total)
					if private(data) {
						reason = "Contains a private key or token."
					} else if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
						_, reason = restjobs.CheckReturnedArchive(data, private)
					}
					if reason != "" {
						report(name, reason)
						return nil
					}
					total += len(data)
					p := restjobs.FilePiece{Name: name, Size: len(data), Sum: fmt.Sprintf("%x", sha256.Sum256(data))}
					for len(data) > 0 {
						n := min(len(data), restjobs.FilePieceBytes)
						p.Data = data[:n]
						if status := c.sendPiece(ctx, claim.Attempt, p); status != http.StatusNoContent {
							if status != http.StatusUnprocessableEntity {
								report(name, "Upload failed. Check file storage and retry.")
							}
							break
						}
						data = data[n:]
						if len(data) == 0 {
							returned = true
						}
						p.Index++
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		report("files", "Could not read hand-in folder.")
	}
	return returned
}

func readReturn(root *os.Root, name string, left int) ([]byte, string) {
	const unreadable = "Could not read file."
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, unreadable
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, unreadable
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Nlink > 1 {
		return nil, "Links are not accepted."
	}
	limit := min(left, restjobs.MaxReturnedBytes)
	if info.Size() > int64(limit) {
		return nil, "Limit: 50 MB per file, 200 MB per run."
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(data) > limit {
		return nil, unreadable
	}
	if len(data) == 0 {
		return nil, "File is empty."
	}
	return data, ""
}
