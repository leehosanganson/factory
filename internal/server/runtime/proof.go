package runtime

import (
	"context"
	"net/http"
	"os"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

// Use a separate call: a Controller without this route must still take the finish and change ZIP.
func (c *remoteWorkerClient) sendProof(ctx context.Context, claim remoteWorkerClaim, folder *handInFolder, report string, reply *string) string {
	if folder == nil {
		return ""
	}
	var files []restjobs.ProofFile
	if err := folder.open(func(root *os.Root) error {
		files = sandbox.ProofReport(ctx, root, folder.name, report+"\n"+*reply)
		return nil
	}); err != nil {
		return "Could not read proof files."
	}
	if len(files) == 0 {
		return ""
	}
	unsafe := files[0].Reason == sandbox.UnsafeProof
	for _, file := range files {
		for _, text := range []string{file.Name, file.Caption, file.Requirement} {
			if redactAttemptSecrets(text, c, claim) != text {
				unsafe = true
			}
		}
	}
	*reply = sandbox.ProofText(*reply, unsafe)
	if unsafe {
		return "Proof withheld: unsafe name or caption."
	}
	a := claim.Attempt
	payload := struct {
		remoteWorkerAttemptRequest
		Files []restjobs.ProofFile `json:"files"`
	}{remoteWorkerAttemptRequest{a.Generation, a.OwnerToken, a.WorkerID, a.BootID}, files}
	upload, cancel := context.WithTimeout(ctx, 4*remoteWorkerHTTPTimeout)
	defer cancel()
	var response struct {
		Status string `json:"status"`
	}
	for range 2 {
		status, err := c.do(upload, http.MethodPost, remoteAttemptPath(a.JobID, "proof"), payload, &response)
		if err == nil && response.Status == "recorded" {
			return ""
		}
		if status > 0 && status < 500 || upload.Err() != nil {
			break
		}
	}
	return "The Controller could not save the proof files."
}
