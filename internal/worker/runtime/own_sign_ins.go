package runtime

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// minOwnSecret is longer than ordinary words and shorter than every key and token that the agents' services give out.
	minOwnSecret = 16
	// ownSecretStart is how much of a sign-in value must match. Public prefixes such as sk-ant-oat01- are longer than minSecretPrefix.
	ownSecretStart = 24
	maxSignInFile  = 4 << 20
	// earlierTime is longer than any run, so a run can still print every value that it has seen.
	earlierTime = 25 * time.Hour
	// maxEarlier only matters when a program fills a file with new values again and again.
	maxEarlier = 4096
)

// ownSignInVariables are the variables with a sign-in value that the Worker gives to an agent. Those that an operator
// chose for the Docker sandbox come on top.
var ownSignInVariables = []string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "CODEX_API_KEY", "GEMINI_API_KEY", "OPENAI_API_KEY"}

// ownSignInFiles are the files in which the agents keep their sign-in. A field is a path of names; * is any name.
// With a ? before it, its text can also be a command or the name of a variable.
var ownSignInFiles = []struct {
	variable string // names the folder, when it is set
	home     string // the folder in the home folder otherwise
	file     string
	fields   []string
}{
	{"CLAUDE_CONFIG_DIR", ".claude", ".credentials.json", []string{"claudeAiOauth.accessToken", "claudeAiOauth.refreshToken", "mcpOAuth.*.accessToken", "mcpOAuth.*.refreshToken", "mcpOAuth.*.clientSecret"}},
	{"CLAUDE_CONFIG_DIR", "", ".claude.json", []string{"primaryApiKey"}},
	{"CODEX_HOME", ".codex", "auth.json", []string{"OPENAI_API_KEY", "tokens.id_token", "tokens.access_token", "tokens.refresh_token"}},
	{"PI_CODING_AGENT_DIR", ".pi/agent", "auth.json", []string{"?*.key", "*.access", "*.refresh"}},
	{"PI_CODING_AGENT_DIR", ".pi/agent", "models.json", []string{"?providers.*.apiKey"}},
	{"XDG_DATA_HOME", ".local/share", "opencode/auth.json", []string{"*.key", "*.access", "*.refresh", "*.token"}},
	{"GEMINI_CLI_HOME", "", ".gemini/oauth_creds.json", []string{"access_token", "refresh_token", "id_token"}},
}

// ownSignIns are the Worker's own sign-in values, which its agents can use. They are kept in memory only, to hide them
// in what the Worker sends. The zero value is ready to use.
type ownSignIns struct {
	mu    sync.Mutex
	files map[string]signInFile
	// earlier holds values that a file no longer has: agents renew their sign-in during a run.
	earlier []earlierValue
}

type earlierValue struct {
	value string
	until time.Time
}

type signInFile struct {
	info   fs.FileInfo // nil when the next call must read the file again
	values []string
}

// values reads what changed since the last call. A missing or broken file is no error.
func (s *ownSignIns) values(variables []string) []string {
	var found []string
	for _, name := range append(slices.Clone(ownSignInVariables), variables...) {
		if value := strings.TrimSpace(os.Getenv(name)); len(value) >= minOwnSecret {
			found = append(found, value)
		}
	}
	home, homeErr := os.UserHomeDir()
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.files == nil {
		s.files = map[string]signInFile{}
	}
	for _, known := range ownSignInFiles {
		dir := os.Getenv(known.variable)
		if dir == "" {
			if homeErr != nil {
				continue
			}
			dir = filepath.Join(home, known.home)
		}
		path := filepath.Join(dir, known.file)
		before := s.files[path]
		after := before.read(path, known.fields)
		for _, value := range before.values {
			if !slices.Contains(after.values, value) {
				s.earlier = slices.DeleteFunc(s.earlier, func(earlier earlierValue) bool { return earlier.value == value })
				s.earlier = append(s.earlier, earlierValue{value, now.Add(earlierTime)})
			}
		}
		s.files[path] = after
		found = append(found, after.values...)
	}
	s.earlier = slices.DeleteFunc(s.earlier, func(earlier earlierValue) bool { return now.After(earlier.until) })
	s.earlier = s.earlier[max(0, len(s.earlier)-maxEarlier):]
	for _, earlier := range s.earlier {
		found = append(found, earlier.value)
	}
	return found
}

func (f signInFile) read(path string, fields []string) signInFile {
	// Opening a pipe must not wait for a writer.
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			f.values = nil
		}
		return signInFile{values: f.values}
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSignInFile {
		return signInFile{values: f.values}
	}
	if f.info != nil && os.SameFile(f.info, info) && f.info.Size() == info.Size() && f.info.ModTime().Equal(info.ModTime()) {
		return f
	}
	data, err := io.ReadAll(io.LimitReader(file, maxSignInFile))
	var content any
	if err != nil || json.Unmarshal(data, &content) != nil {
		return signInFile{values: f.values} // an agent may be writing it at this moment
	}
	next := signInFile{}
	for _, field := range fields {
		name, reference := strings.CutPrefix(field, "?")
		next.values = appendField(next.values, content, strings.Split(name, "."), reference)
	}
	// A second change within the file system's clock step would look the same.
	if time.Since(info.ModTime()) > 2*time.Second {
		next.info = info
	}
	return next
}

func appendField(values []string, content any, path []string, reference bool) []string {
	if len(path) == 0 {
		if value, ok := content.(string); ok && len(value) >= minOwnSecret && !(reference && isReference(value)) {
			values = append(values, value)
		}
		return values
	}
	object, _ := content.(map[string]any)
	if path[0] != "*" {
		return appendField(values, object[path[0]], path[1:], reference)
	}
	for _, next := range object {
		values = appendField(values, next, path[1:], reference)
	}
	return values
}

// isReference reports that value only says where the sign-in is: a command, or the name of a variable.
func isReference(value string) bool {
	return strings.ContainsAny(value, " \t\r\n") || value[0] == '!' || value[0] == '$' || strings.Contains(value, "_") && strings.ToUpper(value) == value
}

// ownSecretMatch is how many bytes of value must match. All signed tokens of one kind share their first part.
func ownSecretMatch(value string) int {
	start := ownSecretStart
	if strings.HasPrefix(value, "eyJ") {
		start += strings.IndexByte(value, '.') + 1
	}
	return min(start, len(value))
}

// ownSignInValues are the values of this Worker's own sign-ins, as they are now and as they were earlier.
func (c *remoteWorkerClient) ownSignInValues() []string {
	var variables []string
	if c.sandbox != nil {
		for _, names := range c.sandbox.logins {
			variables = append(variables, names...)
		}
	}
	return c.signIns.values(variables)
}
