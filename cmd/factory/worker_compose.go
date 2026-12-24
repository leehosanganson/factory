package main

import (
	"bufio"
	"context"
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

const hostCompose = "compose.yaml:compose.host-worker.yaml"
const switchWorker = "Turn off the container Worker: put COMPOSE_FILE=" + hostCompose + " in .env and run docker compose up -d."

// Only read literal settings we need. Never evaluate a shell expression or
// silently guess where Compose expanded a variable.
func workerSettings(dir string) (map[string]string, error) {
	f, err := os.Open(filepath.Join(dir, ".env"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	defaults := map[string]string{"FACTORY_WORKER_PORT": "18080", "FACTORY_DATA_DIR": "./data", "FACTORY_PROJECTS_DIR": "./projects", "COMPOSE_FILE": ""}
	values := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "export ") || strings.HasPrefix(line, "export\t") {
			line = strings.TrimSpace(line[6:])
		}
		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if _, known := defaults[key]; !ok || !known {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(value), "#") && strings.TrimSpace(value) != value {
			value = ""
		}
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, `"`) || strings.HasPrefix(value, `'`) {
			quote := value[0]
			end := 1
			for end < len(value) && value[end] != quote {
				if value[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(value) {
				return nil, fmt.Errorf("unclosed quote for %s in .env", key)
			}
			if rest := strings.TrimSpace(value[end+1:]); rest != "" && !strings.HasPrefix(rest, "#") {
				return nil, fmt.Errorf("invalid %s in .env", key)
			}
			if quote == '"' {
				value, err = strconv.Unquote(value[:end+1])
				if err != nil {
					return nil, fmt.Errorf("invalid %s in .env", key)
				}
			} else {
				value = strings.ReplaceAll(value[1:end], `\'`, `'`)
			}
		} else {
			for i := 1; i < len(value); i++ {
				if value[i] == '#' && (value[i-1] == ' ' || value[i-1] == '\t') {
					value = strings.TrimSpace(value[:i])
					break
				}
			}
		}
		if strings.ContainsAny(value, "$\r\n\x00") || strings.HasPrefix(value, "~") {
			return nil, fmt.Errorf("use a literal path or value for %s in .env", key)
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	for key, value := range defaults {
		if values[key] == "" {
			values[key] = value
		}
	}
	if values["COMPOSE_FILE"] != hostCompose {
		return nil, errors.New(switchWorker)
	}
	return values, nil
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
	var cfg restserver.RemoteWorkerConfig
	dir, err := filepath.Abs(dir)
	if err != nil {
		return cfg, nil, err
	}
	settings, err := workerSettings(dir)
	if err != nil {
		return cfg, nil, err
	}
	port, err := strconv.ParseUint(settings["FACTORY_WORKER_PORT"], 10, 16)
	if err != nil || port == 0 {
		return cfg, nil, errors.New("FACTORY_WORKER_PORT must be a port from 1 to 65535")
	}
	cfg.ControllerBaseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	running, err := w.command("docker", "compose", "--project-directory", dir, "ps", "--quiet", "worker")
	if err != nil {
		return cfg, nil, errors.New("cannot check the container Worker with docker compose ps")
	}
	if strings.TrimSpace(running) != "" {
		return cfg, nil, errors.New(switchWorker)
	}
	resolve := func(key string) string {
		p := settings[key]
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		return filepath.Clean(p)
	}
	data := resolve("FACTORY_DATA_DIR")
	checkout := filepath.Join(data, "checkout")
	cfg.ProjectsFolder = resolve("FACTORY_PROJECTS_DIR")
	for _, p := range []string{data, filepath.Join(data, "shared"), checkout, cfg.ProjectsFolder} {
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() || syscall.Access(p, 0o7) != nil {
			return cfg, nil, fmt.Errorf("need read and write access to %s; check FACTORY_UID and FACTORY_GID", p)
		}
	}
	// Read the file, even if the invoking shell has an API token override.
	secret, err := restserver.LoadWebhookSecret(filepath.Join(data, "shared", "remote-worker-secret"))
	if err != nil {
		return cfg, nil, errors.New("cannot read a private Worker secret in the Compose data folder")
	}
	ctx, cancel := context.WithTimeout(context.Background(), workerProbeTimeout)
	defer cancel()
	if err := probeController(ctx, cfg.ControllerBaseURL, secret.Value()); err != nil {
		return cfg, nil, err
	}
	cfg.SourcePath = w.config
	cfg.SharedSecretFile = w.secret
	// Keep the Compose identity when switching who serves the folder.
	cfg.WorkerID = "local-worker"
	cfg.MaxConcurrentJobs = 1
	cfg.RequireCredentials = true
	cfg.Repositories = map[string]string{"local": checkout}
	cfg.Limits = restserver.RemoteWorkerLimits{JobTimeout: "5m", HarnessOutputBytes: 1048576}
	cfg.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{}
	for _, name := range []string{"claude", "codex", "gemini", "opencode", "pi"} {
		path, err := exec.LookPath(name)
		if err != nil || !filepath.IsAbs(path) {
			continue
		}
		if name == "gemini" && !noSandbox {
			fmt.Fprintln(w.out, "Found Gemini CLI but skipped it: the host sandbox does not support it.")
			continue
		}
		cfg.HarnessProfiles[name] = restserver.RemoteHarnessConfig{Adapter: name, Executable: path, Args: []string{}, Repositories: []string{"local"}}
	}
	if len(cfg.HarnessProfiles) == 0 {
		return cfg, nil, errors.New("no supported agent found on PATH; install Claude Code, Codex, OpenCode or Pi, or Gemini CLI with --no-sandbox")
	}
	if !noSandbox {
		cfg.HostSandbox = &restserver.RemoteHostSandboxConfig{Enabled: true}
	}
	if err := cfg.Validate(); err != nil {
		return cfg, nil, err
	}
	if !noSandbox {
		ctx, cancel := context.WithTimeout(context.Background(), workerProbeTimeout)
		defer cancel()
		if err := w.sandbox(ctx, cfg); err != nil {
			return cfg, nil, fmt.Errorf("host sandbox is not ready: %w", err)
		}
	}
	return cfg, secret.Value(), nil
}
