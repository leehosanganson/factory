package restapi

import (
	"net/http"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func (h *Handler) remoteProof(w http.ResponseWriter, r *http.Request, store RemoteWorkerStore, id string) {
	var request struct {
		remoteAttemptRequest
		Files []restjobs.ProofFile `json:"files"`
	}
	if !decodeRemoteWorkerJSON(w, r, &request, restjobs.MaxProofTotal*4/3+1<<20) {
		return
	}
	attempt, ok := remoteAttemptHandle(id, request.remoteAttemptRequest)
	if !ok || len(request.Files) == 0 || !restjobs.ProofSafe(r.Context(), request.Files) {
		writeError(w, 400, "invalid_request", "Invalid proof files.")
		return
	}
	if _, err := store.HeartbeatRemoteAttempt(attempt); err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	records, ok := store.(restjobs.ProofStore)
	if !ok {
		downloadUnavailable(w)
		return
	}
	var limits restjobs.ProofLimits
	for i := range request.Files {
		limits.Check(&request.Files[i])
	}
	if err := records.SaveProof(r.Context(), id, request.Files); err != nil {
		writeRemoteWorkerStoreError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"status": "recorded"})
}

func (h *Handler) serveProof(c routeCall) {
	w, r := c.w, c.r
	person := h.viewer(r, c.caller)
	f, data, err := person.ticketProofData(r.Context(), c.params["id"], c.params["key"])
	if err != nil {
		h.writeManagerError(w, err)
		return
	}
	disposition := "inline"
	if strings.HasPrefix(f.MediaType, "video/") {
		disposition = "attachment"
	}
	_, ext, _ := strings.Cut(f.MediaType, "/")
	w.Header().Set("Content-Disposition", disposition+`; filename="proof.`+ext+`"`)
	w.Header().Set("Content-Type", f.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(data)
}
