package runtime

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const maxHarnessModels = 200

func (c *remoteWorkerClient) reportHarnessExecutionFailure(ctx context.Context, settings restapi.HarnessSettings) {
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var result restapi.WorkerHarnessReply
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

func (c *remoteWorkerClient) refreshHarnessModels(ctx context.Context) {
	models := c.native.models(ctx)
	c.harnessMu.Lock()
	c.harnessModels = models
	c.harnessMu.Unlock()
}

// logHarnessFailure logs only the bounded reason; harness diagnostics are never retained.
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
		KeyUsers   []string               `json:"api_key_providers,omitempty"`
	}{WorkerID: c.workerID, BootID: c.bootID, Result: "idle"}
	profile, native := configuredNativeHarness(config)
	if native {
		report.KeyUsers = profile.apiKeyProviders()
	}
	if native {
		c.refreshHarnessModels(ctx)
	}
	var attemptedRevision, attemptedValidation uint64
	for ctx.Err() == nil {
		var reply restapi.WorkerHarnessReply
		c.harnessMu.Lock()
		report.Models = c.harnessModels
		c.harnessMu.Unlock()
		requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := c.do(requestCtx, http.MethodPost, "/v1/worker/harness", report, &reply)
		cancel()
		if err == nil {
			settings := reply.HarnessSettings
			if !slices.Contains(report.KeyUsers, settings.Provider) {
				reply.APIKey = ""
			}
			c.harnessMu.Lock()
			c.harnessSettings, c.harnessKey = settings, reply.APIKey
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
				report.Reason = harness.ReasonUnknown
				// Only the trusted local executable runs; UI values are data flags.
				if native {
					c.refreshHarnessModels(ctx)
					if ready := c.credentialReadiness(); ready != nil && !*ready {
						report.Reason = harness.ReasonCredentialsUnavailable
					} else {
						err := c.native.validate(ctx, settings, reply.APIKey)
						if err == nil {
							report.Result, report.Reason = "passed", ""
						} else if failure, ok := err.(harness.ValidationError); ok {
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
