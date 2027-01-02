package restapi

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
)

// GitHub personal tokens cannot be downscoped. Only the Controller sees the
// token; neither the URL nor the Git service comes from the Worker.
func (h *Handler) remoteCheckout(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, id string) {
	// The body belongs to Git, so the run and its computer are in a header.
	identity := []byte(r.Header.Get("Factory-Attempt"))
	if !workerMaySay(w, r, identity) {
		return
	}
	var input remoteAttemptRequest
	if json.Unmarshal(identity, &input) != nil {
		writeNotFound(w)
		return
	}
	a, valid := remoteAttemptHandle(id, input)
	jobs, ok := store.(interface {
		Get(string) (restjobs.Snapshot, error)
	})
	if !valid || !ok {
		writeNotFound(w)
		return
	}
	stopped, err := store.HeartbeatRemoteAttempt(a)
	if err != nil || stopped {
		writeNotFound(w)
		return
	}
	job, err := jobs.Get(id)
	if err != nil || !job.Request.NoPublish || job.Status != restjobs.StatusRunning {
		writeNotFound(w)
		return
	}
	p, token, ok := h.githubProject(job.Request.Repository)
	if !ok || !restprovider.ValidRepository(p.Repository) || p.Repository != r.Header.Get("Factory-Repository") {
		writeNotFound(w)
		return
	}
	// The Worker bounds the clone by its job timeout. The HTTP server's short
	// write deadline would otherwise cut off large pack files.
	ctx := r.Context()
	origin := "https://github.com/" + p.Repository + ".git"
	var req *http.Request
	switch r.Header.Get("Factory-Git-Read") {
	case "refs":
		req, err = http.NewRequestWithContext(ctx, "GET", origin+"/info/refs?service=git-upload-pack", nil)
	case "pack":
		req, err = http.NewRequestWithContext(ctx, "POST", origin+"/git-upload-pack", http.MaxBytesReader(w, r.Body, 8<<20))
	default:
		writeNotFound(w)
		return
	}
	if err != nil {
		writeNotFound(w)
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	req.SetBasicAuth("x-access-token", token)
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	client := http.Client{Transport: h.github.client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		writeError(w, 502, "checkout_failed", "Cannot read the project.")
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		writeError(w, 502, "checkout_failed", "Cannot read the project.")
		return
	}
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, res.Body)
}
