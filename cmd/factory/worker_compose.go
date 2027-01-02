package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/leehosanganson/factory/internal/server"
)

const switchWorker = "Turn off the container Worker: put COMPOSE_FILE=compose.yaml:compose.host-worker.yaml in .env and run docker compose up -d."

type composeStack struct {
	controller, shared, checkout, projects string
}

// composeSettings asks Compose itself, so that .env, the shell and override
// files count the same way as in docker compose up.
func (w workerService) composeSettings(dir string) (composeStack, error) {
	var stack composeStack
	output, err := w.compose(dir, "config", "--format", "json")
	if err != nil {
		return stack, err
	}
	var file struct {
		Services struct {
			Controller struct {
				Ports []struct {
					HostIP    string `json:"host_ip"`
					Target    int    `json:"target"`
					Published string `json:"published"`
				} `json:"ports"`
			} `json:"controller"`
			Worker struct {
				Volumes []struct {
					Type   string `json:"type"`
					Source string `json:"source"`
					Target string `json:"target"`
				} `json:"volumes"`
			} `json:"worker"`
		} `json:"services"`
	}
	if json.Unmarshal([]byte(output), &file) != nil {
		return stack, errors.New("cannot read the answer of docker compose config; update Docker Compose")
	}
	for _, port := range file.Services.Controller.Ports {
		if port.Target == 8080 && port.HostIP == "127.0.0.1" {
			if n, err := strconv.ParseUint(port.Published, 10, 16); err != nil || n == 0 {
				return stack, errors.New("FACTORY_WORKER_PORT must be a port from 1 to 65535")
			}
			stack.controller = "http://127.0.0.1:" + port.Published
		}
	}
	if stack.controller == "" {
		return stack, errors.New(switchWorker)
	}
	folders := map[string]*string{"/run/factory-secrets": &stack.shared, "/var/lib/factory/checkouts/local": &stack.checkout, "/var/lib/factory/projects": &stack.projects}
	for _, volume := range file.Services.Worker.Volumes {
		if folder := folders[volume.Target]; folder != nil && volume.Type == "bind" && filepath.IsAbs(volume.Source) {
			*folder = filepath.Clean(volume.Source)
			delete(folders, volume.Target)
		}
	}
	if len(folders) != 0 {
		return stack, errors.New("the data and projects of this Compose stack must be folders on this computer")
	}
	return stack, nil
}

// previousConfig is what an earlier install wrote, with what its user changed since.
func (w workerService) previousConfig() (restserver.RemoteWorkerConfig, error) {
	cfg, err := restserver.LoadRemoteWorkerConfig(w.config)
	if errors.Is(err, os.ErrNotExist) {
		return restserver.RemoteWorkerConfig{
			// Keep the Compose identity when switching who serves the folder.
			WorkerID: "local-worker", MaxConcurrentJobs: 1, RequireCredentials: true,
			Limits: restserver.RemoteWorkerLimits{JobTimeout: "5m", HarnessOutputBytes: 1048576},
		}, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("correct or delete %s: %w", w.config, err)
	}
	return cfg, nil
}

func probeController(ctx context.Context, origin string, secret []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/v1/worker/probe", nil)
	if err != nil {
		return errors.New("invalid Controller address")
	}
	req.Header.Set("Authorization", "Bearer "+string(secret))
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("Controller did not answer at %s; check docker compose up -d", origin)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("Controller rejected the Worker secret; check FACTORY_DATA_DIR and restart Compose")
	default:
		return fmt.Errorf("Controller probe failed (HTTP %d); check the server version and readiness", res.StatusCode)
	}
}

func (w workerService) prepare(dir string, noSandbox bool) (restserver.RemoteWorkerConfig, []byte, error) {
	cfg, err := w.previousConfig()
	if err != nil {
		return cfg, nil, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return cfg, nil, err
	}
	stack, err := w.composeSettings(dir)
	if err != nil {
		return cfg, nil, err
	}
	running, err := w.compose(dir, "ps", "--quiet", "worker")
	if err != nil {
		return cfg, nil, err
	}
	if strings.TrimSpace(running) != "" {
		return cfg, nil, errors.New(switchWorker)
	}
	for _, p := range []string{stack.shared, stack.checkout, stack.projects} {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() || syscall.Access(p, 0o7) != nil {
			return cfg, nil, fmt.Errorf("need read and write access to %s; check FACTORY_UID and FACTORY_GID", p)
		}
	}
	// Read the file, even if the invoking shell has an API token override.
	secret, err := restserver.LoadWebhookSecret(filepath.Join(stack.shared, "remote-worker-secret"))
	if err != nil {
		return cfg, nil, errors.New("cannot read a private Worker secret in the Compose data folder")
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerProbeTimeout)
	defer cancel()
	if err := probeController(ctx, stack.controller, secret.Value()); err != nil {
		return cfg, nil, err
	}
	cfg.SourcePath, cfg.SharedSecretFile = w.config, w.secret
	cfg.ControllerBaseURL, cfg.ProjectsFolder = stack.controller, stack.projects
	if cfg.Repositories == nil {
		cfg.Repositories = map[string]string{}
	}
	cfg.Repositories["local"] = stack.checkout
	if err := w.chooseAgents(&cfg, noSandbox); err != nil {
		return cfg, nil, err
	}
	return cfg, secret.Value(), nil
}

// chooseAgents puts the agents of this computer in the config and checks the sandbox they run in.
func (w workerService) chooseAgents(cfg *restserver.RemoteWorkerConfig, noSandbox bool) error {
	if cfg.HarnessProfiles == nil {
		cfg.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{}
	}
	for _, name := range []string{"claude", "codex", "gemini", "opencode", "pi"} {
		profile, known := cfg.HarnessProfiles[name]
		path, err := exec.LookPath(name)
		found := err == nil && filepath.IsAbs(path)
		if name == "gemini" && !noSandbox && (found || known) {
			fmt.Fprintln(w.out, "Found Gemini CLI but skipped it: the host sandbox does not support it.")
			delete(cfg.HarnessProfiles, name)
			continue
		}
		if !found {
			if _, err := os.Stat(profile.Executable); err != nil {
				delete(cfg.HarnessProfiles, name)
			}
			continue
		}
		if !known {
			profile = restserver.RemoteHarnessConfig{Adapter: name, Args: []string{}, Repositories: []string{"local"}}
		}
		profile.Executable = path
		cfg.HarnessProfiles[name] = profile
	}
	if len(cfg.HarnessProfiles) == 0 {
		return errors.New("no supported agent found on PATH; install Claude Code, Codex, OpenCode or Pi, or Gemini CLI with --no-sandbox")
	}
	switch {
	case noSandbox:
		cfg.HostSandbox = nil
	case cfg.HostSandbox == nil:
		cfg.HostSandbox = &restserver.RemoteHostSandboxConfig{Enabled: true}
	default:
		cfg.HostSandbox.Enabled = true
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if !noSandbox {
		ctx, cancel := context.WithTimeout(context.Background(), workerProbeTimeout)
		defer cancel()
		if err := w.sandbox(ctx, *cfg); err != nil {
			return fmt.Errorf("host sandbox is not ready: %w", err)
		}
	}
	return nil
}
