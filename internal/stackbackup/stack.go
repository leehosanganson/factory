package stackbackup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/leehosanganson/factory/internal/localstack"
)

const (
	composeFile        = "docker-compose.yaml"
	sandboxComposeFile = "docker-compose.sandbox.yaml"
	envFile            = ".env"

	// settleTimeout bounds the steps that put the stack back after an interruption.
	settleTimeout = 5 * time.Minute
)

type dockerCall struct {
	Dir    string
	Env    []string
	Stdin  io.Reader
	Stdout io.Writer
	Args   []string
}

// dockerRunner runs one docker command. Tests replace it.
type dockerRunner func(context.Context, dockerCall) error

// runDocker runs docker with no shell, in its own process group, so Ctrl-C
// reaches Factory first and it can bring the stack back up.
func runDocker(ctx context.Context, call dockerCall) error {
	command := exec.CommandContext(ctx, "docker", call.Args...)
	command.Dir, command.Env, command.Stdin, command.Stdout = call.Dir, call.Env, call.Stdin, call.Stdout
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGTERM) }
	command.WaitDelay = 5 * time.Second
	stderr := &tailBuffer{max: 4 << 10}
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("Docker is not installed or not on PATH")
		}
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

type tailBuffer struct {
	bytes.Buffer
	max int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.Buffer.Write(p)
	if extra := b.Len() - b.max; extra > 0 {
		b.Next(extra)
	}
	return len(p), nil
}

// Installation describes the Compose project managed by factory install.
// Load it under the directory lock so an install cannot change settings.
type Installation struct {
	Project, Runtime   string
	Files, Environment []string
	// Harness is the choice of coding agents, which a new server takes from a backup.
	Harness string
}

// LoadInstallation reads the installation, or creates it for a restore from saved.
type LoadInstallation func(saved Manifest) (Installation, error)

// stack is one Compose project.
type stack struct {
	installed *Installation
	docker    dockerRunner
	dir       string
	// envFile and files are what Compose reads; project is passed explicitly
	// once known, so a restored .env cannot select another stack's volumes.
	envFile string
	files   []string
	project string
	env     map[string]string

	databaseVolume, tlsVolume, postgresImage string
}

func (s *stack) startCommand() string {
	if s.installed != nil {
		return "factory install"
	}
	return "make up"
}

func openStack(dir string, docker dockerRunner, load LoadInstallation, saved Manifest) (*stack, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	s := &stack{docker: docker, dir: dir, envFile: filepath.Join(dir, envFile), files: []string{composeFile}}
	if load != nil {
		target, err := load(saved)
		if err != nil {
			return nil, err
		}
		s.installed = &target
		s.project, s.files = target.Project, target.Files
	} else if _, err := os.Lstat(filepath.Join(dir, "installation.json")); !os.IsNotExist(err) {
		return nil, errors.New("this is an installed server; use factory server backup or factory server restore")
	} else if _, err := os.Stat(filepath.Join(dir, composeFile)); err != nil {
		return nil, fmt.Errorf("there is no %s in %s; run this in the Factory folder you start with make up", composeFile, dir)
	}
	s.env, err = localstack.ReadEnv(s.envFile)
	return s, err
}

// setting reads a Compose variable the way Compose does: the shell first, then .env.
func (s *stack) setting(name string) string {
	if s.installed != nil {
		return s.env[name]
	}
	if value := os.Getenv(name); value != "" {
		return value
	}
	return s.env[name]
}

func (s *stack) runtimeDir() string {
	if s.installed != nil {
		return s.installed.Runtime
	}
	return s.path(s.setting("FACTORY_RUNTIME_DIR"), filepath.Join(".local", "factory-runtime"))
}

func (s *stack) projectsDir() string {
	return s.path(s.setting("FACTORY_PROJECTS_DIR"), filepath.Join(s.runtimeDir(), "projects"))
}

func (s *stack) path(value, fallback string) string {
	if value == "" {
		value = fallback
	}
	if !filepath.IsAbs(value) {
		value = filepath.Join(s.dir, value)
	}
	return filepath.Clean(value)
}

func (s *stack) composeEnv(extra ...string) []string {
	if s.installed != nil {
		return append(s.installed.Environment, extra...)
	}
	var env []string
	for _, entry := range os.Environ() {
		// As in make up: an exported password would override the generated one.
		if !strings.HasPrefix(entry, "POSTGRES_PASSWORD=") {
			env = append(env, entry)
		}
	}
	return append(env, extra...)
}

func (s *stack) compose(ctx context.Context, stdin io.Reader, stdout io.Writer, args ...string) error {
	return s.composeWith(ctx, s.composeEnv(), stdin, stdout, args...)
}

func (s *stack) composeWith(ctx context.Context, env []string, stdin io.Reader, stdout io.Writer, args ...string) error {
	full := []string{"compose"}
	if s.project != "" {
		full = append(full, "--project-name", s.project)
	}
	if _, err := os.Stat(s.envFile); err == nil {
		full = append(full, "--env-file", s.envFile)
	}
	for _, file := range s.files {
		full = append(full, "-f", file)
	}
	err := s.docker(ctx, dockerCall{Dir: s.dir, Env: env, Stdin: stdin, Stdout: stdout, Args: append(full, args...)})
	return s.redact(err)
}

func (s *stack) run(ctx context.Context, stdin io.Reader, stdout io.Writer, args ...string) error {
	env := os.Environ()
	if s.installed != nil {
		env = s.installed.Environment
	}
	return s.redact(s.docker(ctx, dockerCall{Dir: s.dir, Env: env, Stdin: stdin, Stdout: stdout, Args: args}))
}

// redact keeps secret .env values out of anything Docker complains about.
func (s *stack) redact(err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	text := err.Error()
	for name, value := range s.env {
		if len(value) >= 8 && (strings.Contains(name, "PASSWORD") || strings.Contains(name, "SECRET") || strings.Contains(name, "TOKEN") || strings.Contains(name, "KEY")) {
			text = strings.ReplaceAll(text, value, "[redacted]")
		}
	}
	return errors.New(text)
}

// resolve asks Compose for the project, volume and image names.
func (s *stack) resolve(ctx context.Context) error {
	var out bytes.Buffer
	// The Compose file demands a password; the names do not depend on it.
	if err := s.composeWith(ctx, s.composeEnv("POSTGRES_PASSWORD=unused"), nil, &out, "config", "--format", "json"); err != nil {
		return fmt.Errorf("read the Compose configuration: %w", err)
	}
	var config struct {
		Name    string `json:"name"`
		Volumes map[string]struct {
			Name string `json:"name"`
		} `json:"volumes"`
		Services map[string]struct {
			Image string `json:"image"`
		} `json:"services"`
	}
	if json.Unmarshal(out.Bytes(), &config) != nil {
		return errors.New("Compose returned a configuration Factory cannot read")
	}
	if s.installed != nil && config.Name != s.project {
		return errors.New("Compose selected a different project from this installation")
	}
	s.project = config.Name
	s.databaseVolume, s.tlsVolume = config.Volumes["postgres-data"].Name, config.Volumes["task-board-tls"].Name
	s.postgresImage = config.Services["postgres"].Image
	if s.project == "" || s.databaseVolume == "" || s.tlsVolume == "" || s.postgresImage == "" {
		return errors.New("the Compose file has no postgres service, postgres-data volume or task-board-tls volume")
	}
	return nil
}

func (s *stack) volumeExists(ctx context.Context, name string) (bool, error) {
	var out bytes.Buffer
	if err := s.run(ctx, nil, &out, "volume", "ls", "--quiet"); err != nil {
		return false, fmt.Errorf("list Docker volumes: %w", err)
	}
	return slices.Contains(strings.Fields(out.String()), name), nil
}

func (s *stack) running(ctx context.Context) ([]string, error) {
	var out bytes.Buffer
	if err := s.compose(ctx, nil, &out, "ps", "--services", "--status", "running"); err != nil {
		return nil, fmt.Errorf("list running services: %w", err)
	}
	return strings.Fields(out.String()), nil
}

// down stops the stack. A sandboxed one is stopped with its overlay, as make
// down does, because only then does Compose remove the gateway's network.
func (s *stack) down(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(s.dir, sandboxComposeFile)); s.installed == nil && err == nil && s.env["FACTORY_SANDBOX"] == "1" {
		overlay := *s
		overlay.files = []string{composeFile, sandboxComposeFile}
		// It fails before make up has filled in the overlay's settings, when
		// there is no gateway to stop either.
		if overlay.compose(ctx, nil, io.Discard, "down", "--remove-orphans") == nil {
			return nil
		}
	}
	return s.compose(ctx, nil, io.Discard, "down", "--remove-orphans")
}

func (s *stack) startPostgres(ctx context.Context) error {
	if err := s.compose(ctx, nil, io.Discard, "up", "--detach", "--wait", "postgres"); err != nil {
		return fmt.Errorf("start the database: %w", err)
	}
	// A new database is first set up by a short-lived server that answers only
	// inside the container and passes Compose's health check. The real one
	// listens on the network too.
	const ready = `for i in $(seq 120); do pg_isready -q -h 127.0.0.1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" && exit 0; sleep 1; done; exit 1`
	if err := s.inPostgres(ctx, nil, io.Discard, ready); err != nil {
		return fmt.Errorf("the database did not start: %w", err)
	}
	return nil
}

// inPostgres runs a shell command in the database container, where the
// official image trusts local connections, so no password is passed around.
func (s *stack) inPostgres(ctx context.Context, stdin io.Reader, stdout io.Writer, script string, args ...string) error {
	return s.compose(ctx, stdin, stdout, append([]string{"exec", "-T", "postgres", "sh", "-c", script, "sh"}, args...)...)
}

const psql = `exec psql -X -q -At -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -v owner="$POSTGRES_USER" -v live="$POSTGRES_DB" -v restored="$2" -v previous="$3" -d "${1:-$POSTGRES_DB}"`

func (s *stack) query(ctx context.Context, database, sql string) (string, error) {
	var out bytes.Buffer
	if err := s.inPostgres(ctx, strings.NewReader(sql), &out, psql, database); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

const factoryTables = `SELECT to_regclass('factory_rest_schema_migrations') IS NOT NULL;`

func (s *stack) schemaVersion(ctx context.Context, database string) (int, error) {
	found, err := s.query(ctx, database, factoryTables)
	if err != nil {
		return 0, fmt.Errorf("read the database: %w", err)
	}
	if found != "t" {
		return 0, errors.New("the database holds no Factory data yet")
	}
	text, err := s.query(ctx, database, `SELECT COALESCE(max(version),0) FROM factory_rest_schema_migrations;`)
	if err != nil {
		return 0, fmt.Errorf("read the database: %w", err)
	}
	version, err := strconv.Atoi(text)
	if err != nil || version < 1 {
		return 0, errors.New("the database holds no Factory data yet")
	}
	return version, nil
}

func lockStack(dir string, load LoadInstallation) (func(), error) {
	if load != nil {
		return LockServer(dir)
	}
	return lockFolder(dir)
}

func (s *stack) serverSettings() map[string]string {
	if s.installed == nil {
		return nil
	}
	return s.env
}

// LockServer serializes changes to one installed server, including install itself.
func LockServer(dir string) (func(), error) {
	unlock, err := lockFolder(dir)
	if err != nil {
		return nil, errors.New("cannot lock this server; check folder permissions or wait for install, backup or restore to finish")
	}
	return unlock, nil
}

// lockFolder keeps two commands from working in one folder at once. The lock
// ends with the process, however it ends.
func lockFolder(dir string) (func(), error) {
	file, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		file.Close()
		return nil, errors.New("another backup or restore of this stack is running")
	}
	return func() { file.Close() }, nil
}
