package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leehosanganson/factory/internal/server"
	workerruntime "github.com/leehosanganson/factory/internal/worker/runtime"
)

const (
	workerUnit         = "factory-host-worker.service"
	workerLog          = "journalctl --user -u " + workerUnit
	workerHeader       = "# Managed by factory worker install\n"
	workerProbeTimeout = 5 * time.Second
	// The Worker checks its agents between two reports, each for up to 30 seconds.
	workerReportAge = 3 * time.Minute
)

type workerService struct {
	config, secret, unit, state, program string
	uid                                  int
	out                                  io.Writer
	command                              func(string, ...string) (string, error)
	compose                              func(dir string, args ...string) (string, error)
	sandbox                              func(context.Context, restserver.RemoteWorkerConfig) error
	rename                               func(string, string) error
	pause                                func(time.Duration)
	in                                   io.Reader
}

func workerCommand(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "", fmt.Errorf("%s command failed", name)
	}
	return string(output), nil
}

// composeCommand runs in the stack's folder: names in COMPOSE_FILE count from there.
func composeCommand(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", append([]string{"compose"}, args...)...)
	cmd.Dir = dir
	var problem strings.Builder
	cmd.Stderr = &problem
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("docker compose %s failed in %s: %s", args[0], dir, cmp.Or(strings.TrimSpace(problem.String()), err.Error()))
	}
	return string(output), nil
}

func newWorkerService(out io.Writer) (workerService, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return workerService{}, err
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return workerService{}, err
	}
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		state = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(state) || !filepath.IsAbs(config) {
		return workerService{}, errors.New("use absolute paths for XDG_STATE_HOME and XDG_CONFIG_HOME")
	}
	program, err := os.Executable()
	if err != nil {
		return workerService{}, err
	}
	return workerService{unit: filepath.Join(config, "systemd", "user", workerUnit), config: filepath.Join(config, "factory", "host-worker", "worker.json"), secret: filepath.Join(state, "factory", "host-worker", "secret"), state: state, program: program, uid: os.Geteuid(), out: out, command: workerCommand, compose: composeCommand, sandbox: workerruntime.CheckHostSandbox, rename: os.Rename, pause: time.Sleep}, nil
}

func runWorkerService(args []string, out io.Writer) error {
	// What factory worker join wrote can be removed anywhere.
	if runtime.GOOS != "linux" && args[0] != "uninstall" {
		return errors.New("Worker services are only available on Linux, not yet on macOS")
	}
	w, err := newWorkerService(out)
	if err != nil {
		return err
	}
	return w.run(args)
}

func (w workerService) run(args []string) error {
	flags := flag.NewFlagSet("worker "+args[0], flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var dir string
	var noSandbox, asJSON bool
	switch args[0] {
	case "install":
		flags.StringVar(&dir, "compose-dir", ".", "")
		flags.BoolVar(&noSandbox, "no-sandbox", false, "")
	case "status":
		flags.BoolVar(&asJSON, "json", false, "")
	}
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return errors.New("invalid options; see factory worker --help")
	}
	if w.uid == 0 {
		return errors.New("run factory worker as your ordinary user, not root")
	}
	if args[0] == "status" {
		return w.status(asJSON)
	}
	unit, err := os.ReadFile(w.unit)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && !strings.HasPrefix(string(unit), workerHeader) {
		return errors.New("refusing to change a unit not managed by factory worker install")
	}
	hasUnit := err == nil
	if args[0] == "uninstall" && !hasUnit {
		return w.uninstall(false)
	}
	if _, err := w.systemctl("show", "--property=Version"); err != nil {
		return errors.New("systemd user services are unavailable; sign in as the user who will run the Worker")
	}
	if args[0] == "uninstall" {
		return w.uninstall(true)
	}
	// A computer that joined with a code already has its setup. Only the service is missing.
	if w.unfinished(w.pendingJoin()) {
		return errors.New("factory worker join was stopped before it was done. Run its line again, or remove what it wrote with factory worker uninstall")
	}
	cfg, secret, joined, err := w.joined()
	if err != nil {
		return err
	}
	if joined && (dir != "." || noSandbox) {
		return fmt.Errorf("this computer has joined %s; run factory worker install without options", cfg.ControllerBaseURL)
	}
	if !joined {
		if noSandbox {
			fmt.Fprintln(w.out, "Warning: without the sandbox, agents can read and change everything this account can.")
		}
		if cfg, secret, err = w.prepare(dir, noSandbox); err != nil {
			return err
		}
	}
	if err := w.install(cfg, secret, unit != nil); err != nil {
		return err
	}
	if !w.lingers() {
		fmt.Fprintf(w.out, "To start after a restart without signing in, ask an administrator to run: loginctl enable-linger %d\n", w.uid)
	}
	if _, found := cfg.HarnessProfiles["claude"]; found && cfg.HostSandbox != nil {
		fmt.Fprintln(w.out, "Claude Code cannot see your own sign-in in the sandbox. Save a key for it in Factory under Users > Agents.")
	}
	if _, found := cfg.HarnessProfiles["codex"]; found {
		fmt.Fprintln(w.out, "Codex never uses your own sign-in, with or without the sandbox. Save a key for it in Factory under Users > Agents.")
	}
	projects := ""
	if cfg.ProjectsFolder != "" {
		projects = "Projects: " + cfg.ProjectsFolder + "\n"
	}
	fmt.Fprintf(w.out, "Connected. Agents: %s\n%sLog: %s\n", strings.Join(slices.Sorted(maps.Keys(cfg.HarnessProfiles)), ", "), projects, workerLog)
	return nil
}

// lingers reports whether the service also runs while its user is signed out, and turns that on when it may.
func (w workerService) lingers() bool {
	uid := strconv.Itoa(w.uid)
	if on, err := w.command("loginctl", "show-user", uid, "--property=Linger", "--value"); err == nil && strings.TrimSpace(on) == "yes" {
		return true
	}
	_, err := w.command("loginctl", "--no-ask-password", "enable-linger", uid)
	return err == nil
}

func (w workerService) systemctl(args ...string) (string, error) {
	return w.command("systemctl", append([]string{"--user", "--no-ask-password"}, args...)...)
}

func (w workerService) unitFile() []byte {
	quote := func(s string) string { return strconv.Quote(strings.ReplaceAll(s, "%", "%%")) }
	env := "Environment=" + quote("PATH="+os.Getenv("PATH")) + "\n"
	for _, entry := range []struct{ key, folder string }{{"PI_CODING_AGENT_DIR", ".pi/agent"}, {"CLAUDE_CONFIG_DIR", ".claude"}} {
		value := os.Getenv(entry.key)
		if value == "" {
			value = filepath.Join(os.Getenv("HOME"), entry.folder)
		}
		env += "Environment=" + quote(entry.key+"="+value) + "\n"
	}
	// ':' disables systemd's dollar expansion. env accepts executable paths
	// with characters systemd does not allow in the first word.
	return []byte(fmt.Sprintf(workerHeader+`[Unit]
Description=Factory host Worker
StartLimitIntervalSec=0

[Service]
Type=notify
TimeoutStartSec=30
Restart=always
RestartSec=5
UnsetEnvironment=FACTORY_WORKER_API_TOKEN
%sEnvironment=%s
ExecStart=:/usr/bin/env %s worker remote --config %s

[Install]
WantedBy=default.target
`, env, quote("XDG_STATE_HOME="+w.state), quote(w.program), quote(w.config)))
}

type workerStatus struct {
	Running   bool     `json:"running"`
	Connected bool     `json:"connected"`
	Agents    []string `json:"agents"`
	Sandbox   bool     `json:"sandbox"`
	Log       string   `json:"log"`
}

func (w workerService) connection() (bool, bool) {
	info, err := w.systemctl("show", "--property=ActiveState,StatusText", workerUnit)
	if err != nil {
		return false, false
	}
	running := false
	var at int64
	for line := range strings.SplitSeq(info, "\n") {
		if line == "ActiveState=active" {
			running = true
		}
		if stamp, ok := strings.CutPrefix(line, "StatusText=Connected "); ok {
			at, _ = strconv.ParseInt(stamp, 10, 64)
		}
	}
	age := time.Since(time.Unix(at, 0))
	return running, running && age >= 0 && age < workerReportAge
}

func (w workerService) status(asJSON bool) error {
	s := workerStatus{Log: workerLog, Agents: []string{}}
	cfg, err := restserver.LoadRemoteWorkerConfig(w.config)
	if errors.Is(err, os.ErrNotExist) && !asJSON {
		return errors.New("no Worker is installed; run factory worker install")
	}
	if err == nil {
		s.Agents = slices.Sorted(maps.Keys(cfg.HarnessProfiles))
		s.Sandbox = cfg.HostSandbox != nil && cfg.HostSandbox.Enabled
		s.Running, s.Connected = w.connection()
		if s.Connected {
			secret, err := restserver.LoadWebhookSecret(w.secret)
			ctx, cancel := context.WithTimeout(context.Background(), workerProbeTimeout)
			defer cancel()
			if err == nil && isJoinedKey(secret.Value()) {
				status, err := workerruntime.ProbeWorker(ctx, cfg, secret.Value())
				s.Connected = err == nil && status == http.StatusNoContent
			} else {
				s.Connected = err == nil && strings.HasPrefix(cfg.ControllerBaseURL, "http://127.0.0.1:") && probeController(ctx, cfg.ControllerBaseURL, secret.Value()) == nil
			}
		}
	}
	if asJSON {
		if err := json.NewEncoder(w.out).Encode(s); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(w.out, "Running: %t\nConnected: %t\nAgents: %s\nSandbox: %s\nLog: %s\n", s.Running, s.Connected, strings.Join(s.Agents, ", "), map[bool]string{true: "on", false: "off"}[s.Sandbox], s.Log)
	}
	if !s.Connected {
		return errors.New("Worker is not connected")
	}
	return nil
}
