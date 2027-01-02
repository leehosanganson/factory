package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/server"
	serverruntime "github.com/leehosanganson/factory/internal/server/runtime"
)

const (
	workerKeyPrefix   = "fwk_"
	workerJoinTimeout = 20 * time.Second
	joinUsage         = "usage: factory worker join <address> [<code>] [--certificate <fingerprint>] [--no-sandbox]"
)

var (
	fingerprintPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	agentPrograms      = map[string]string{"claude": "Claude Code", "codex": "Codex", "gemini": "Gemini CLI", "opencode": "OpenCode", "pi": "Pi"}
)

// joinRequest is what the person gave. Without a code, join asks for it.
type joinRequest struct {
	address, code, certificate string
	noSandbox                  bool
}

func runWorkerJoin(args []string, in io.Reader, out io.Writer) error {
	join, err := parseWorkerJoin(args)
	if err != nil {
		return err
	}
	w, err := newWorkerService(out)
	if err != nil {
		return err
	}
	if w.uid == 0 {
		return errors.New("run factory worker as your ordinary user, not root")
	}
	w.in = in
	return w.join(join)
}

// parseWorkerJoin takes the options before, between or after the address and the code.
func parseWorkerJoin(args []string) (joinRequest, error) {
	var join joinRequest
	var plain []string
	for i := 0; i < len(args); i++ {
		value, given := strings.CutPrefix(args[i], "--certificate=")
		switch {
		case args[i] == "--no-sandbox":
			join.noSandbox = true
		case args[i] == "--certificate" && i+1 < len(args):
			i++
			join.certificate = args[i]
		case given:
			join.certificate = value
		case strings.HasPrefix(args[i], "-"):
			return join, errors.New(joinUsage)
		default:
			plain = append(plain, args[i])
		}
	}
	switch len(plain) {
	case 1:
	case 2:
		join.code = plain[1]
	default:
		return join, errors.New(joinUsage)
	}
	address, err := url.Parse(strings.TrimRight(plain[0], "/"))
	if err != nil || address.Host == "" || address.User != nil || address.Path != "" || address.RawQuery != "" || address.Fragment != "" || address.Scheme != "https" && address.Scheme != "http" {
		return join, fmt.Errorf("%s is not the address of a Factory server; it looks like https://factory.example.com", plain[0])
	}
	if ip := net.ParseIP(address.Hostname()); address.Scheme == "http" && address.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return join, fmt.Errorf("%s has no encryption, so this computer's key could be read on the way; use the https address of the server", plain[0])
	}
	join.address = address.String()
	join.certificate = strings.ToLower(join.certificate)
	if join.certificate != "" && (!fingerprintPattern.MatchString(join.certificate) || address.Scheme != "https") {
		return join, errors.New("--certificate needs an https address and a fingerprint such as sha256: and 64 characters; copy the whole line from Factory")
	}
	return join, nil
}

func isJoinedKey(secret []byte) bool { return bytes.HasPrefix(secret, []byte(workerKeyPrefix)) }

// certificate is where the server's own certificate is kept.
func (w workerService) certificate() string {
	return filepath.Join(filepath.Dir(w.config), "server.crt")
}

// joining is what a join keeps until its files are in place. The server may have taken the key although its answer got lost,
// so the same line must send the same key again.
type joining struct {
	// Line is a hash of the address and the code. Another code needs another key.
	Line string `json:"line"`
	Key  string `json:"key"`
	// Writing is set while the setup files are put in place, so all that is there belongs to this join.
	Writing bool `json:"writing"`
}

func (w workerService) pending() string { return filepath.Join(filepath.Dir(w.secret), "joining") }

// pendingJoin is empty when no join was stopped before its end.
func (w workerService) pendingJoin() (pending joining) {
	if secret, err := restserver.LoadWebhookSecret(w.pending()); err == nil && json.Unmarshal(secret.Value(), &pending) != nil {
		return joining{}
	}
	return pending
}

// unfinished reports whether a join was stopped while it wrote the setup. The key is written last, so until it is there, the
// certificate and the config can be new ones beside the key of before.
func (w workerService) unfinished(pending joining) bool {
	secret, err := restserver.LoadWebhookSecret(w.secret)
	return pending.Writing && (err != nil || string(secret.Value()) != pending.Key)
}

// lineOf names an address and a code without keeping the code. The server takes it with and without dashes too.
func lineOf(join joinRequest) string {
	code := strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(join.code))
	sum := sha256.Sum256([]byte(join.address + "\n" + code))
	return hex.EncodeToString(sum[:])
}

func (w workerService) keepPending(pending joining) error {
	body, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	file := workerFile{path: w.pending(), data: body}
	if err := file.stage(true); err != nil {
		return errors.Join(err, file.finish(true))
	}
	err = w.rename(file.temp, file.path)
	file.replaced = err == nil
	return errors.Join(err, file.finish(err != nil))
}

// lockJoin lets one join at a time run on this computer. The lock ends with the process, also when that is killed.
func (w workerService) lockJoin() (func(), error) {
	path := filepath.Join(w.state, "factory", "worker-join.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another factory worker join is running on this computer; wait until it is done")
		}
		return nil, err
	}
	return func() { file.Close() }, nil
}

// joined returns the setup of a computer that joined with a code. Any other setup, or none, is not an error.
func (w workerService) joined() (restserver.RemoteWorkerConfig, []byte, bool, error) {
	secret, err := restserver.LoadWebhookSecret(w.secret)
	if err != nil || !isJoinedKey(secret.Value()) {
		return restserver.RemoteWorkerConfig{}, nil, false, nil
	}
	cfg, err := restserver.LoadRemoteWorkerConfig(w.config)
	if err != nil {
		return cfg, nil, false, fmt.Errorf("correct %s, or remove this computer's setup with factory worker uninstall and join again: %w", w.config, err)
	}
	return cfg, secret.Value(), cfg.SharedSecretFile == w.secret, nil
}

func (w workerService) join(join joinRequest) error {
	unlock, err := w.lockJoin()
	if err != nil {
		return err
	}
	defer unlock()
	// First of all, because the setup of a join that was stopped halfway can look like a complete one.
	before := w.pendingJoin()
	before.Writing = w.unfinished(before)
	var old restserver.RemoteWorkerConfig
	var key []byte
	var joined bool
	if !before.Writing {
		if old, key, joined, err = w.joined(); err != nil {
			return err
		}
	}
	if joined {
		ctx, cancel := context.WithTimeout(context.Background(), workerJoinTimeout)
		defer cancel()
		status, err := serverruntime.ProbeWorker(ctx, old, key)
		const wayOut = "nothing was changed. If that server is gone or has a new certificate, run factory worker uninstall and join again"
		switch {
		case err != nil:
			return fmt.Errorf("this computer already joined %s as %q, which does not answer now; %s", old.ControllerBaseURL, old.WorkerID, wayOut)
		case status == http.StatusNoContent:
			_ = os.Remove(w.pending())
			fmt.Fprintf(w.out, "This computer already joined %s as %q. Nothing was changed.\n", old.ControllerBaseURL, old.WorkerID)
			return nil
		case status != http.StatusUnauthorized:
			return fmt.Errorf("this computer already joined %s as %q, which answers with HTTP %d now; %s", old.ControllerBaseURL, old.WorkerID, status, wayOut)
		}
		fmt.Fprintf(w.out, "The key of this computer for %s does not work any more. It gets a new one, and its Worker files are replaced.\n", old.ControllerBaseURL)
	} else if !before.Writing {
		for _, path := range []string{w.config, w.secret, w.certificate()} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("this computer already has another Worker setup in %s; nothing was changed. Remove it with factory worker uninstall, or move the file away, and try again", path)
			}
		}
	}
	// All that can go wrong on this computer comes before the code, which works only once.
	if join.noSandbox {
		fmt.Fprintln(w.out, "Warning: without the sandbox, agents can read and change everything this account can.")
	}
	checkout := filepath.Join(w.state, "factory", "checkouts", "local")
	cfg := restserver.RemoteWorkerConfig{
		SourcePath: w.config, ControllerBaseURL: join.address, SharedSecretFile: w.secret, WorkerID: "computer", MaxConcurrentJobs: 1, RequireCredentials: true,
		Repositories: map[string]string{"local": checkout}, Limits: restserver.RemoteWorkerLimits{JobTimeout: "5m", HarnessOutputBytes: 1048576},
	}
	if join.certificate != "" {
		cfg.ServerCertificateFile = w.certificate()
	}
	if err := w.chooseAgents(&cfg, join.noSandbox); err != nil {
		if !join.noSandbox && strings.HasPrefix(err.Error(), "host sandbox") {
			return sandboxAdvice(runtime.GOOS, err)
		}
		return err
	}
	if err := makeCheckout(checkout); err != nil {
		return err
	}
	if join.code == "" {
		if join.code, err = readHiddenLine(w.in, w.out, "Code from Factory (it does not show while you type): "); err != nil {
			return err
		}
		if join.code == "" {
			return errors.New("there was no code. Type it when this command asks, or send it as one line of standard input")
		}
	}
	pending := before
	again := before.Line == lineOf(join) && isJoinedKey([]byte(before.Key))
	if !again {
		pending.Line, pending.Key = lineOf(join), string(newWorkerKey())
	}
	key = []byte(pending.Key)
	if err := w.saveJoined(cfg, key, nil, true); err != nil {
		return err
	}
	client, certificate, err := trustServer(join)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	if err := w.keepPending(pending); err != nil {
		return err
	}
	var lost bool
	if cfg.WorkerID, lost, err = w.sendJoin(client, join, key); err != nil {
		// The server may have this key from a try without an answer, so only a clear refusal ends it.
		if (again || lost) && !errors.Is(err, errCodeRefused) {
			return fmt.Errorf("%w. The server may have added this computer already, so run the same line again with the same code while that works", err)
		}
		switch {
		case !again && before.Key != "":
			// A mistyped code does not cost the key of the code before it.
			_ = w.keepPending(before)
		case !before.Writing:
			_ = os.Remove(w.pending())
		}
		if again || lost {
			return fmt.Errorf("%w. If an earlier try added this computer to Factory, an admin can remove it there", err)
		}
		return err
	}
	pending.Writing = true
	if err := w.keepPending(pending); err != nil {
		return w.notWritten(cfg, err)
	}
	if err := w.saveJoined(cfg, key, certificate, false); err != nil {
		pending.Writing = before.Writing // All is as it was before.
		return w.notWritten(cfg, errors.Join(err, w.keepPending(pending)))
	}
	_ = os.Remove(w.pending())
	fmt.Fprintf(w.out, "Joined %s as %q.\n\n", join.address, cfg.WorkerID)
	w.sayAgents(cfg)
	if runtime.GOOS == "linux" {
		if w.serviceRuns() {
			fmt.Fprintln(w.out, "\nThe Worker service of this computer is on, so it works for this server again, with the new key. Look at it with: factory worker status")
			return nil
		}
		fmt.Fprintln(w.out, "\nStart it now and after every restart: factory worker install")
	}
	fmt.Fprintf(w.out, "Start it only now: factory worker remote --config %s\n", restserver.ShellWord(w.config))
	return nil
}

// Only Linux can confine an agent, so elsewhere the way to the sandbox would lead nowhere.
func sandboxAdvice(system string, err error) error {
	if system != "linux" {
		return errors.New("this computer cannot confine agents to their own job. Add --no-sandbox to go on. Agents can then read and change everything this account can. See \"On a Mac\" in docs/features/add-a-computer.md")
	}
	return fmt.Errorf("%w. See \"Turn on the host sandbox\" in docs/features/add-a-computer.md, or add --no-sandbox to give agents full access to this account", err)
}

func (w workerService) notWritten(cfg restserver.RemoteWorkerConfig, err error) error {
	return fmt.Errorf("Factory knows this computer as %q now, but its files could not be written: %w. Correct that, and run the same line again with the same code while that works", cfg.WorkerID, err)
}

// serviceRuns reports whether systemd runs the Worker, or starts it again and again because its old key was refused.
func (w workerService) serviceRuns() bool {
	info, err := w.systemctl("show", "--property=ActiveState", workerUnit)
	return err == nil && slices.ContainsFunc(strings.Split(info, "\n"), func(line string) bool {
		return line == "ActiveState=active" || line == "ActiveState=activating" || line == "ActiveState=reloading"
	})
}

func (w workerService) sayAgents(cfg restserver.RemoteWorkerConfig) {
	// As the service does when the shell has not set them.
	if home, err := os.UserHomeDir(); err == nil {
		for name, folder := range map[string]string{"PI_CODING_AGENT_DIR": ".pi/agent", "CLAUDE_CONFIG_DIR": ".claude"} {
			if os.Getenv(name) == "" {
				_ = os.Setenv(name, filepath.Join(home, folder))
			}
		}
	}
	signedIn := serverruntime.SignedInAgents(cfg)
	for _, name := range slices.Sorted(maps.Keys(cfg.HarnessProfiles)) {
		needs := "needs a key. Save it in Factory under Users > Agents."
		switch {
		case signedIn[name]:
			needs = "ready, with the login on this computer."
		case name == "pi" && cfg.HostSandbox == nil:
			needs = "needs a login. Run pi and then /login on this computer."
		case name == "claude" && cfg.HostSandbox == nil:
			needs = "needs a login. Run claude on this computer, or save a key in Factory under Users > Agents."
		}
		fmt.Fprintf(w.out, "%s: %s\n", agentPrograms[name], needs)
	}
}

func newWorkerKey() []byte {
	random := make([]byte, 32)
	_, _ = rand.Read(random) // It never fails.
	return []byte(workerKeyPrefix + hex.EncodeToString(random))
}

// makeCheckout makes the Git repository that a ticket without a project works in.
func makeCheckout(path string) error {
	if info, err := os.Stat(filepath.Join(path, ".git")); err == nil && info.IsDir() {
		return nil
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s is not a Git repository; move it away and try again", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	// Made aside and then moved, so that one that was stopped halfway never counts.
	half, err := os.MkdirTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(half)
	if err := os.WriteFile(filepath.Join(half, "README.md"), []byte("# Factory local workspace\n\nFactory works here on a ticket without a project.\n"), 0600); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "--quiet", "--initial-branch=main"}, {"add", "README.md"},
		{"-c", "user.name=Factory", "-c", "user.email=factory@localhost", "-c", "commit.gpgsign=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false", "commit", "--quiet", "-m", "Initial commit"},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		output, err := exec.CommandContext(ctx, "git", append([]string{"-C", half}, args...)...).CombinedOutput()
		cancel()
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("git is not installed on this computer; install it and try again")
		}
		if err != nil {
			return fmt.Errorf("git could not make %s: %s", path, strings.TrimSpace(string(output)))
		}
	}
	return os.Rename(half, path)
}

// saveJoined writes the server's certificate, the config and the key, or only tries whether it can. The key is last: with it
// the setup counts, so one that was stopped halfway never does.
func (w workerService) saveJoined(cfg restserver.RemoteWorkerConfig, key, certificate []byte, try bool) (err error) {
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	files := []workerFile{{path: w.config, data: body}, {path: w.secret, data: key}}
	if cfg.ServerCertificateFile != "" {
		files = append([]workerFile{{path: w.certificate(), data: certificate}}, files...)
	}
	defer func() {
		rollback := err != nil
		for i := range files {
			err = errors.Join(err, files[i].finish(rollback))
		}
	}()
	for i := range files {
		if err := files[i].stage(true); err != nil {
			return err
		}
	}
	if _, err := restserver.LoadRemoteWorkerConfig(files[len(files)-2].temp); err != nil {
		return err
	}
	if try {
		return nil
	}
	for i := range files {
		if err := w.rename(files[i].temp, files[i].path); err != nil {
			return err
		}
		files[i].replaced = true
	}
	return nil
}

func joinClient(trust *tls.Config) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = trust
	return &http.Client{Transport: transport, Timeout: workerJoinTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// trustServer returns a client for the server, and the server's certificate when a fingerprint names it. Checking is never
// off: the first connection trusts no certificate at all, so it ends before anything is sent, and the error has the
// certificates that the server showed. The first is the server's own. When it has the fingerprint, the client trusts only that.
func trustServer(join joinRequest) (*http.Client, []byte, error) {
	if join.certificate == "" {
		return joinClient(&tls.Config{MinVersion: tls.VersionTLS12}), nil, nil
	}
	first := joinClient(&tls.Config{MinVersion: tls.VersionTLS12, RootCAs: x509.NewCertPool()})
	defer first.CloseIdleConnections()
	response, err := first.Get(join.address)
	if err == nil {
		response.Body.Close()
		return nil, nil, errors.New("the certificate of the server could not be checked; nothing was sent")
	}
	var shown *tls.CertificateVerificationError
	if !errors.As(err, &shown) {
		return nil, nil, notReached(join.address, err)
	}
	if certificates := shown.UnverifiedCertificates; len(certificates) > 0 && restserver.Fingerprint(certificates[0]) == join.certificate {
		return joinClient(restserver.PinnedTLS(certificates[0])), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificates[0].Raw}), nil
	}
	return nil, nil, fmt.Errorf("the certificate of %s is not the one in the line from Factory. Somebody could be between this computer and the server, or the certificate was renewed. Nothing was sent. Make a new line in Factory and try again", join.address)
}

// notReached says why there was no answer. The error of the request can have the address in it, but never the code.
func notReached(address string, err error) error {
	var shown *tls.CertificateVerificationError
	if errors.As(err, &shown) {
		reason := "this computer does not trust it"
		var wrongName x509.HostnameError
		var invalid x509.CertificateInvalidError
		if errors.As(err, &wrongName) {
			reason = "it is for another address"
		} else if errors.As(err, &invalid) && invalid.Reason == x509.Expired {
			reason = "its dates do not fit the clock of this computer"
		}
		return fmt.Errorf("the certificate of %s was refused: %s. The code was not sent. Copy the whole line from Factory with its --certificate, or add the certificate to those this computer trusts", address, reason)
	}
	var failed *url.Error
	if errors.As(err, &failed) {
		err = failed.Err
	}
	return fmt.Errorf("%s does not answer: %w. Check the address, and that this computer can reach the server", address, err)
}

// joinTries is how often the code is sent while no clear answer comes.
const joinTries = 4

// sendJoin trades the code for the key and returns the name this computer got. lost says that the server may have done so
// although no answer came: the same code with the same key then gives the same name.
func (w workerService) sendJoin(client *http.Client, join joinRequest, key []byte) (id string, lost bool, err error) {
	name, _ := os.Hostname()
	body, err := json.Marshal(map[string]string{"code": join.code, "key": string(key), "name": name[:min(len(name), 253)]})
	if err != nil {
		return "", false, err
	}
	for try := range joinTries {
		if try > 0 {
			if try == 1 {
				fmt.Fprintf(w.out, "%s gave no clear answer. Trying again.\n", join.address)
			}
			w.pause(time.Second << (try - 1))
		}
		var again bool
		id, again, err = postJoin(client, join.address, body)
		lost = lost || again
		if err == nil || !again && !(lost && notConnected(err)) {
			break
		}
	}
	return id, lost, err
}

// notConnected reports that a request could not be sent at all.
func notConnected(err error) bool {
	var failed *net.OpError
	return errors.As(err, &failed) && failed.Op == "dial"
}

var (
	errCodeRefused  = errors.New("the code is wrong, was already used, or is older than 15 minutes. Make a new one in Factory")
	errTooManyTries = errors.New("there were too many wrong codes. Wait 15 minutes, and then make a new one in Factory")
)

// postJoin sends the code once. again says that the server may have taken it although this is no answer.
func postJoin(client *http.Client, address string, body []byte) (id string, again bool, err error) {
	response, err := client.Post(address+"/v1/worker/join", "application/json", bytes.NewReader(body))
	if err != nil {
		var refused *tls.CertificateVerificationError
		return "", !errors.As(err, &refused) && !notConnected(err), notReached(address, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return "", true, notReached(address, err)
	}
	var answer struct {
		WorkerID string `json:"worker_id"`
		Error    struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	known := json.Unmarshal(data, &answer) == nil
	switch status := response.StatusCode; {
	case status == http.StatusOK && known && answer.WorkerID != "":
		return answer.WorkerID, false, nil
	case answer.Error.Code == "code_refused":
		return "", false, errCodeRefused
	case answer.Error.Code == "too_many_tries":
		return "", false, errTooManyTries
	case status == http.StatusBadGateway || status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout:
		return "", true, fmt.Errorf("%s is not ready now (HTTP %d)", address, status)
	default:
		return "", false, fmt.Errorf("%s answered with HTTP %d. It is no Factory server that takes computers, it is an older version, or its proxy does not let /v1/worker through", address, status)
	}
}
