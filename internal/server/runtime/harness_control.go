package runtime

import (
	"context"
	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness/pi"
	restserver "github.com/leehosanganson/factory/internal/server"
	"net/http"
	"time"
)

func (c *remoteWorkerClient) reportHarnessExecutionFailure(ctx context.Context, settings restapi.HarnessSettings) {
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result restapi.HarnessSettings
	_, _ = c.do(requestCtx, http.MethodPost, "/v1/worker/harness", map[string]any{"worker_id": c.workerID, "boot_id": c.bootID, "revision": settings.Revision, "validation": settings.Validation, "result": "execution_failed"}, &result)
}

func (c *remoteWorkerClient) runHarnessControl(ctx context.Context, config restserver.RemoteWorkerConfig) {
	report := struct {
		WorkerID   string `json:"worker_id"`
		BootID     string `json:"boot_id"`
		Revision   uint64 `json:"revision"`
		Validation uint64 `json:"validation"`
		Result     string `json:"result"`
	}{WorkerID: c.workerID, BootID: c.bootID, Result: "idle"}
	var attemptedRevision, attemptedValidation uint64
	for ctx.Err() == nil {
		var settings restapi.HarnessSettings
		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := c.do(requestCtx, http.MethodPost, "/v1/worker/harness", report, &settings)
		cancel()
		if err == nil {
			c.harnessMu.Lock()
			c.harnessSettings = settings
			c.harnessMu.Unlock()
			if report.Revision != settings.Revision || report.Validation != settings.Validation {
				report.Result = "idle"
			}
			report.Revision = settings.Revision
			report.Validation = settings.Validation
			if settings.Status == "pending" && (attemptedRevision != settings.Revision || attemptedValidation != settings.Validation) {
				attemptedRevision, attemptedValidation = settings.Revision, settings.Validation
				report.Result = "failed"
				// Only the trusted local Pi executable is allowed; UI values are data flags.
				for _, profile := range config.HarnessProfiles {
					if profile.Adapter == "pi" || profile.Adapter == "a2a-pi" {
						if ready := c.credentialReadiness(); ready == nil || *ready {
							if (pi.Runner{Executable: profile.Executable, Provider: settings.Provider, Model: settings.Model}).Validate(ctx) == nil {
								report.Result = "passed"
							}
						}
						break
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
