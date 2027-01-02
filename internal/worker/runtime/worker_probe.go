package runtime

import (
	"context"
	"net/http"

	"github.com/leehosanganson/factory/internal/hostsandbox"
	"github.com/leehosanganson/factory/internal/server"
)

// ProbeWorker asks the Controller of a config whether it takes the secret. It returns the HTTP status, or an error when there
// was no answer.
func ProbeWorker(ctx context.Context, config restserver.RemoteWorkerConfig, secret []byte) (int, error) {
	client, err := newRemoteWorkerClient(config, secret)
	if err != nil {
		return 0, err
	}
	defer client.client.CloseIdleConnections()
	status, err := client.do(ctx, http.MethodPost, "/v1/worker/probe", nil, nil)
	if status != 0 {
		return status, nil
	}
	return 0, err
}

// SignedInAgents says for each agent of a config whether it can run with the login of this computer. One that cannot needs a
// key that an admin saves in Factory.
func SignedInAgents(config restserver.RemoteWorkerConfig) map[string]bool {
	var host *hostsandbox.Sandbox
	if config.HostSandbox != nil && config.HostSandbox.Enabled {
		host = &hostsandbox.Sandbox{}
	}
	agents := map[string]bool{}
	for name, profile := range config.HarnessProfiles {
		agents[name] = nativeHarness{adapter: profile.Adapter, host: host}.credentialsReady()
	}
	return agents
}
