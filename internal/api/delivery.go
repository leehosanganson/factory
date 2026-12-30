package restapi

import (
	"net/http"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/secretscan"
)

type deliveryView struct {
	*secretscan.Result
	Commit   string `json:"commit,omitempty"`
	CanAllow bool   `json:"can_allow"`
	allowed  bool
	JobID    string    `json:"job_id"`
	Provider string    `json:"provider"`
	State    string    `json:"state"`
	Reason   string    `json:"reason"`
	Message  string    `json:"message,omitempty"`
	Tries    int       `json:"tries"`
	At       time.Time `json:"at"`
	CanRetry bool      `json:"can_retry"`
	CanCheck bool      `json:"can_check"`
	Queued   bool      `json:"queued,omitempty"`
	Checking bool      `json:"checking,omitempty"`
	Computer struct {
		Name   string     `json:"name,omitempty"`
		Online bool       `json:"online"`
		Seen   *time.Time `json:"last_seen,omitempty"`
	} `json:"computer"`
}

func (h *Handler) deliveryView(id string, d restjobs.Delivery, admin bool) *deliveryView {
	v := &deliveryView{JobID: id, State: d.State, Provider: d.Provider, Reason: "other", At: d.At, Tries: d.Tries}
	h.harness.mu.Lock()
	defer h.harness.mu.Unlock()
	machine := h.harness.compute[d.Worker]
	v.Computer.Online = h.workerThereLocked(d.Worker) && h.harness.isolation[d.Worker].deliveryBoot != "" && !machine.paused
	if admin {
		v.Computer.Name = machine.name
	}
	if !machine.seen.IsZero() {
		v.Computer.Seen = &machine.seen
	}
	v.allowed = d.Allowed
	if d.State == "held" || d.Allowed {
		v.Commit = d.Commit
	}
	if d.State == "held" {
		v.Result = d.Report
		if v.Result != nil && v.Findings == nil {
			v.Findings = []secretscan.Finding{}
		}
		v.Reason = "secret"
		v.CanAllow = v.Computer.Online && h.harness.isolation[d.Worker].secretCheck
	}
	if d.Failure == restjobs.FailureWorkflowPermission && d.State == "refused" && d.Provider == restjobs.ProviderGitHub {
		v.Reason = "workflows"
	} else if d.State == "refused" && d.Failure == restjobs.FailureNotFound {
		v.Reason = "missing"
		if d.Continuation {
			v.Reason = "change_missing"
		}
	}
	v.CanRetry = v.Computer.Online && d.State == "refused"
	v.CanCheck = v.Computer.Online && d.State == "uncertain"
	v.Queued = d.State == "send" || d.State == "check"
	v.Checking = d.State == "check" || d.State == "checking"
	if d.State == "send" || v.Checking {
		v.State = "sending"
	}

	if d.State == "refused" && d.Failure.ReviewRefused() {
		v.Reason = string(d.Failure)
		v.Message = d.Failure.Reason()
	}
	if d.Continuation && h.workerThereLocked(d.Worker) && !h.harness.isolation[d.Worker].continuePR && d.State != "sending" && d.State != "checking" {
		v.Reason = string(restjobs.FailureUpdateWorker)
		v.Message = restjobs.FailureUpdateWorker.Reason()
		v.CanRetry, v.CanCheck, v.CanAllow = false, false, false
	}
	return v
}
func deliveryRoute(check bool) func(*Handler, routeCall) {
	return func(h *Handler, c routeCall) {
		id := c.params["id"]
		ctx := c.r.Context()
		ticket, _, err := h.viewer(c.r, c.caller).TicketOf(ctx, id)
		if err != nil || !restjobs.HoldsThread(c.caller.ID, ticket.Thread.Submitter, ticket.Thread.Owner) {
			writeNotFound(c.w)
			return
		}
		var allow struct {
			Allow  bool   `json:"allow_secrets"`
			Commit string `json:"commit"`
		}
		if !check && c.r.ContentLength != 0 {
			if !decodeRemoteWorkerJSON(c.w, c.r, &allow, 1024) {
				return
			}
			if !allow.Allow || allow.Commit == "" {
				writeError(c.w, 400, "invalid_request", "Expected a commit and permission to send it.")
				return
			}
		} else if c.r.ContentLength != 0 {
			writeError(c.w, 400, "invalid_request", "No body expected.")
			return
		}
		admin := c.caller.Role == "operator"
		d := h.delivery(ctx, id, admin)
		switch {
		case d == nil || ticket.Thread.CompletedAt != nil:
			writeError(c.w, 409, "delivery_done", "No pending delivery.")
		case d.Reason == string(restjobs.FailureUpdateWorker):
			writeError(c.w, 409, d.Reason, d.Message)
		case allow.Allow && d.allowed && d.Commit == allow.Commit && d.State == "sending":
			writeJSON(c.w, http.StatusAccepted, map[string]any{"delivery": d})
		case allow.Allow && (d.State != "held" || d.Commit != allow.Commit), !check && !allow.Allow && d.State == "held":
			writeError(c.w, 409, "secret_held", "Only the held commit can be sent with permission.")
		case !check && !allow.Allow && d.State != "refused":
			writeError(c.w, 409, "delivery_uncertain", "Check publication first.")
		case !d.Computer.Online || allow.Allow && !d.CanAllow:
			writeError(c.w, 409, "computer_offline", "Computer offline.")
		case h.queueDelivery(ctx, id, check, allow.Commit, c.caller.ID) != nil:
			writeError(c.w, 409, "delivery_uncertain", "Delivery changed.")
		default:
			next := h.delivery(ctx, id, admin)
			if next != nil {
				next.Result = nil
			}
			writeJSON(c.w, http.StatusAccepted, map[string]any{"delivery": next})
		}
	}
}

func remoteDelivery(h *Handler, c routeCall) {
	var req struct {
		Report         *secretscan.Result        `json:"secret_check,omitempty"`
		Boot           string                    `json:"boot_id"`
		OwnerToken     string                    `json:"owner_token,omitempty"`
		Worker         string                    `json:"worker_id"`
		JobID          string                    `json:"job_id,omitempty"`
		Version        int64                     `json:"version,omitempty"`
		Outcome        *restjobs.ProviderOutcome `json:"outcome,omitempty"`
		Absent         bool                      `json:"absent,omitempty"`
		Failure        restjobs.Failure          `json:"failure,omitempty"`
		WorkflowDenied bool                      `json:"workflow_denied,omitempty"`
	}
	if !decodeRemoteWorkerJSON(c.w, c.r, &req, maxRemoteWorkerRequestBytes) {
		return
	}
	store, ok := h.config.RemoteWorkerAPI.Store.(*restjobs.PostgresStore)
	if !ok || !remoteWorkerIDPattern.MatchString(req.Worker) || !remoteWorkerIDPattern.MatchString(req.Boot) {
		writeNotFound(c.w)
		return
	}
	ctx := c.r.Context()
	if req.JobID != "" {
		if req.WorkflowDenied {
			if req.Failure != "" {
				writeRemoteWorkerStoreError(c.w, restjobs.ErrInvalidInput)
				return
			}
			req.Failure = restjobs.FailureWorkflowPermission
		} else if req.Failure != "" && !req.Failure.ReviewRefused() {
			writeRemoteWorkerStoreError(c.w, restjobs.ErrInvalidInput)
			return
		}
		if err := store.ResolveCheckedDelivery(ctx, req.JobID, req.Worker, req.Boot, req.OwnerToken, req.Version, req.Outcome, req.Absent, req.Report, req.Failure); err != nil {
			writeRemoteWorkerStoreError(c.w, err)
			return
		}
		c.w.WriteHeader(204)
		return
	}
	// Like an ordinary claim, keep the pause decision and assignment together.
	h.harness.mu.Lock()
	worker := h.harness.isolation[req.Worker]
	if worker.deliveryBoot != req.Boot || !h.workerThereLocked(req.Worker) || h.harness.compute[req.Worker].paused || worker.cannotRun {
		h.harness.mu.Unlock()
		c.w.WriteHeader(http.StatusNoContent)
		return
	}
	task, err := store.TakeWorkerDelivery(ctx, req.Worker, req.Boot, worker.secretCheck, worker.continuePR)
	h.harness.mu.Unlock()
	if err != nil {
		writeRemoteWorkerStoreError(c.w, err)
		return
	}
	if task == nil {
		c.w.WriteHeader(204)
		return
	}
	job, err := store.Get(task.JobID)
	if err != nil {
		writeNotFound(c.w)
		return
	}
	thread, err := store.JobThreadID(ctx, job.ID)
	if err != nil {
		writeNotFound(c.w)
		return
	}
	if worker.secretCheck && !task.Check && !task.Allowed {
		task.Published, _, err = store.PublicationContext(ctx, task.JobID, task.Policy)
		if err != nil {
			writeRemoteWorkerStoreError(c.w, err)
			return
		}
	}
	alias := job.Request.Repository
	var token string
	if _, configured := h.config.RepositoryAliases[alias]; !configured {
		if h.github == nil || task.Policy.Provider != "github" {
			writeNotFound(c.w)
			return
		}
		project, key, ok := h.github.project(alias)
		if !ok || project.Repository != task.Policy.Repository || project.BaseBranch != task.Policy.BaseBranch {
			writeNotFound(c.w)
			return
		}
		token = key
	}
	writeJSON(c.w, 200, map[string]any{"task": task, "alias": alias, "thread_id": thread, "token": token})
}
