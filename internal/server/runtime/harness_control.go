package runtime

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness/pi"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const maxHarnessModels = 200

func (c *remoteWorkerClient) reportHarnessExecutionFailure(ctx context.Context, settings restapi.HarnessSettings) {
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result restapi.HarnessSettings
	_, _ = c.do(requestCtx, http.MethodPost, "/v1/worker/harness", map[string]any{"worker_id": c.workerID, "boot_id": c.bootID, "revision": settings.Revision, "validation": settings.Validation, "result": "execution_failed"}, &result)
}

// parseHarnessModels reads the rows after Pi's model table header, skipping blank lines and any ID the controller would reject.
func parseHarnessModels(output string) []restapi.HarnessModel {
	models := []restapi.HarnessModel{}
	inTable := false
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "provider" && fields[1] == "model" {
			inTable = true
			continue
		}
		if !inTable || len(fields) < 2 || !restapi.ValidHarnessChoice(fields[0]) || !restapi.ValidHarnessChoice(fields[1]) {
			continue
		}
		models = append(models, restapi.HarnessModel{Provider: fields[0], Model: fields[1]})
		if len(models) == maxHarnessModels {
			break
		}
	}
	return models
}

func (c *remoteWorkerClient) refreshHarnessModels(ctx context.Context, executable string) {
	output, err := pi.ListModels(ctx, executable)
	models := []restapi.HarnessModel{}
	if err == nil {
		models = parseHarnessModels(output)
	}
	c.harnessMu.Lock()
	c.harnessModels = models
	c.harnessMu.Unlock()
}

// logHarnessFailure logs only the bounded reason; Pi diagnostics are never retained.
func (c *remoteWorkerClient) logHarnessFailure(settings restapi.HarnessSettings, reason string) {
	log.Printf("harness readiness check failed: provider=%s model=%s reason=%s", settings.Provider, settings.Model, reason)
}

func (c *remoteWorkerClient) runHarnessControl(ctx context.Context, config restserver.RemoteWorkerConfig) {
	report := struct {
		WorkerID   string                 `json:"worker_id"`
		BootID     string                 `json:"boot_id"`
		Revision   uint64                 `json:"revision"`
		Validation uint64                 `json:"validation"`
		Result     string                 `json:"result"`
		Reason     string                 `json:"reason,omitempty"`
		Models     []restapi.HarnessModel `json:"models,omitempty"`
	}{WorkerID: c.workerID, BootID: c.bootID, Result: "idle"}
	var executable string
	for _, profile := range config.HarnessProfiles {
		if profile.Adapter == "pi" || profile.Adapter == "a2a-pi" {
			executable = profile.Executable
			break
		}
	}
	if executable != "" {
		c.refreshHarnessModels(ctx, executable)
	}
	var attemptedRevision, attemptedValidation uint64
	for ctx.Err() == nil {
		var settings restapi.HarnessSettings
		c.harnessMu.Lock()
		report.Models = c.harnessModels
		c.harnessMu.Unlock()
		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := c.do(requestCtx, http.MethodPost, "/v1/worker/harness", report, &settings)
		cancel()
		if err == nil {
			c.harnessMu.Lock()
			c.harnessSettings = settings
			c.harnessMu.Unlock()
			if report.Revision != settings.Revision || report.Validation != settings.Validation {
				report.Result = "idle"
				report.Reason = ""
			}
			report.Revision = settings.Revision
			report.Validation = settings.Validation
			if settings.Status == "pending" && (attemptedRevision != settings.Revision || attemptedValidation != settings.Validation) {
				attemptedRevision, attemptedValidation = settings.Revision, settings.Validation
				report.Result = "failed"
				report.Reason = pi.ReasonUnknown
				// Only the trusted local Pi executable is allowed; UI values are data flags.
				if executable != "" {
					c.refreshHarnessModels(ctx, executable)
					if ready := c.credentialReadiness(); ready != nil && !*ready {
						report.Reason = pi.ReasonCredentialsUnavailable
					} else {
						err := (pi.Runner{Executable: executable, Provider: settings.Provider, Model: settings.Model}).Validate(ctx)
						if err == nil {
							report.Result, report.Reason = "passed", ""
						} else if failure, ok := err.(pi.ValidationError); ok {
							report.Reason = failure.Reason
						}
					}
				}
				if report.Result == "failed" {
					c.logHarnessFailure(settings, report.Reason)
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
