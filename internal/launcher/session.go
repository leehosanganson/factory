package launcher

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	composeFileName = "docker-compose.yaml"
	envFileName     = ".env"
	logFileName     = "launcher.log"
	runtimeDirName  = "runtime"
	redacted        = "[redacted]"
)

// session holds the state directory and the log for one launcher command.
type session struct {
	home         string
	log          *os.File
	secrets      []string
	dockerEnv    []string // nil keeps the desktop environment
	serverOutput io.Writer
	// Docker output can arrive on more than one goroutine, so Write and the
	// fields it sets are guarded by mu.
	mu         sync.Mutex
	partial    []byte
	outOfSpace bool
}

func (s *session) paths() statePaths {
	return statePaths{
		home:    s.home,
		runtime: filepath.Join(s.home, runtimeDirName),
		env:     filepath.Join(s.home, envFileName),
		compose: filepath.Join(s.home, composeFileName),
		log:     filepath.Join(s.home, logFileName),
	}
}

type statePaths struct {
	home, runtime, env, compose, log string
}

// openSession creates the state directory with private permissions and opens
// the log. Callers that only read state use openExistingSession instead.
func openSession(home string) (*session, error) {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, fmt.Errorf("create state directory: %w", err)
	}
	if err := os.Chmod(home, 0o700); err != nil {
		return nil, fmt.Errorf("make state directory private: %w", err)
	}
	s := &session{home: home}
	logFile, err := os.OpenFile(s.paths().log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open launcher log: %w", err)
	}
	if err := logFile.Chmod(0o600); err != nil {
		logFile.Close()
		return nil, fmt.Errorf("make launcher log private: %w", err)
	}
	s.log = logFile
	s.secrets = readSecrets(s.paths().env)
	return s, nil
}

// flush writes any unterminated output line, so a command's last line is logged.
func (s *session) flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.partial) > 0 {
		if outputReportsOutOfSpace(string(s.partial)) {
			s.outOfSpace = true
		}
		s.writeLine(string(s.partial) + "\n")
		s.partial = nil
	}
}

// reportedOutOfSpace reports whether command output so far said the disk is full.
func (s *session) reportedOutOfSpace() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outOfSpace
}

func (s *session) Close() error {
	s.flush()
	return s.log.Close()
}

// logf writes one timestamped line. Anything that could contain the database
// password is redacted, though the launcher never writes it on purpose.
func (s *session) logf(format string, args ...any) {
	line := fmt.Sprintf("%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
	fmt.Fprint(s.log, s.redact(line))
}

// Write lets command output stream into the log one redacted line at a time.
func (s *session) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.partial = append(s.partial, p...)
	for {
		index := bytes.IndexByte(s.partial, '\n')
		if index < 0 {
			break
		}
		line := string(s.partial[:index+1])
		s.partial = s.partial[index+1:]
		if outputReportsOutOfSpace(line) {
			s.outOfSpace = true
		}
		s.writeLine(line)
	}
	return len(p), nil
}

// Redact complete lines even when Docker splits a password across writes.
func (s *session) writeLine(line string) {
	line = s.redact(line)
	fmt.Fprint(s.log, "docker: ", line)
	if s.serverOutput != nil {
		fmt.Fprint(s.serverOutput, line)
	}
}

// terminal wraps the person's output so a secret that Compose prints is
// replaced before it reaches the screen, as it is before it reaches the log.
func (s *session) terminal(out io.Writer) io.Writer {
	return redactingWriter{session: s, out: out}
}

type redactingWriter struct {
	session *session
	out     io.Writer
}

func (w redactingWriter) Write(p []byte) (int, error) {
	if _, err := io.WriteString(w.out, w.session.redact(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *session) redact(text string) string {
	for _, secret := range s.secrets {
		text = strings.ReplaceAll(text, secret, redacted)
	}
	return text
}

// readSecrets returns the values that must never reach the log: the generated
// database password. Other .env values, such as paths and ports, are not secret.
func readSecrets(envPath string) []string {
	values := readEnv(envPath)
	if password := values["POSTGRES_PASSWORD"]; password != "" {
		return []string{password}
	}
	return nil
}

// readEnv reads KEY=VALUE lines from a Compose env file. A missing file yields
// an empty map.
func readEnv(path string) map[string]string {
	values := map[string]string{}
	file, err := os.Open(path)
	if err != nil {
		return values
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key, value, ok := strings.Cut(line, "="); ok {
			values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return values
}

// writeFileAtomic replaces a file by rename so a reader never sees a partial write.
func writeFileAtomic(path string, contents []byte, mode os.FileMode) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, contents, mode); err != nil {
		return err
	}
	if err := os.Chmod(temporary, mode); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
