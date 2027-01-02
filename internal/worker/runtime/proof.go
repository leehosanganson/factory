package runtime

import (
	"context"
	"net/http"
	"os"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

// Snapshot files before project checks can change them. Never wait for a transfer here.
func readProof(ctx context.Context, folder *handInFolder, report, reply *string, redact func(string) string) []restjobs.ProofFile {
	var files []restjobs.ProofFile
	text := *report + "\n" + *reply
	if folder != nil {
		if err := folder.open(func(root *os.Root) error {
			files = sandbox.ProofReport(ctx, root, folder.name, text)
			return nil
		}); err != nil {
			*reply = "Could not read proof files.\n\n" + *reply
		}
	}
	unsafe := len(files) > 0 && (files[0].Reason == sandbox.UnsafeProof || redact(text) != text)
	*report = sandbox.PublicationProof(*report, unsafe)
	if unsafe {
		*reply = sandbox.ProofText(*reply, true)
		return nil
	}
	return files
}

func (c *remoteWorkerClient) sendProof(ctx context.Context, claim remoteWorkerClaim, files []restjobs.ProofFile) string {
	a := claim.Attempt
	payload := struct {
		remoteWorkerAttemptRequest
		Files []restjobs.ProofFile `json:"files"`
	}{remoteWorkerAttemptRequest{a.Generation, a.OwnerToken, a.WorkerID, a.BootID}, files}
	upload, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var response struct {
		Status string `json:"status"`
	}
	for range 2 {
		status, err := c.do(upload, http.MethodPost, remoteAttemptPath(a.JobID, "proof"), payload, &response)
		if err == nil && response.Status == "recorded" {
			return ""
		}
		if status >= 400 && status < 500 || upload.Err() != nil {
			break
		}
	}
	return "The Controller could not save the proof files."
}
