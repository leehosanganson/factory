package main

import (
	"bytes"
	"context"
	"crypto/rand"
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
	"time"

	"github.com/leehosanganson/factory/internal/server"
	serverruntime "github.com/leehosanganson/factory/internal/server/runtime"
)

const (
	workerKeyPrefix   = "fwk_"
	workerJoinTimeout = 20 * time.Second
	joinUsage         = "usage: factory worker join <address> <code> [--certificate <fingerprint>] [--no-sandbox]"
)

var (
	fingerprintPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	agentPrograms      = map[string]string{"claude": "Claude Code", "codex": "Codex", "gemini": "Gemini CLI", "opencode": "OpenCode", "pi": "Pi"}
)

type joinRequest struct {
	address, code, certificate string
	noSandbox                  bool
}

func runWorkerJoin(args []string, out io.Writer) error {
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
	if len(plain) != 2 {
		return join, errors.New(joinUsage)
	}
	join.code = plain[1]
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

// joined returns the setup of a computer that joined with a code. Any other setup, or none, is not an error.
func (w workerService) joined() (restserver.RemoteWorkerConfig, []byte, bool, error) {
	secret, err := restserver.LoadWebhookSecret(w.secret)
	if err != nil || !isJoinedKey(secret.Value()) {
		return restserver.RemoteWorkerConfig{}, nil, false, nil
	}
	cfg, err := restserver.LoadRemoteWorkerConfig(w.config)
	if err != nil {
		return cfg, nil, false, fmt.Errorf("correct or delete %s: %w", w.config, err)
	}
	return cfg, secret.Value(), cfg.SharedSecretFile == w.secret, nil
}

func (w workerService) join(join joinRequest) error {
	old, key, joined, err := w.joined()
	if err != nil {
		return err
	}
	if joined {
		ctx, cancel := context.WithTimeout(context.Background(), workerJoinTimeout)
		defer cancel()
		status, err := serverruntime.ProbeWorker(ctx, old, key)
		switch {
		case err != nil:
			return fmt.Errorf("this computer already joined %s as %q, which does not answer now; nothing was changed", old.ControllerBaseURL, old.WorkerID)
		case status == http.StatusNoContent:
			fmt.Fprintf(w.out, "This computer already joined %s as %q. Nothing was changed.\n", old.ControllerBaseURL, old.WorkerID)
			return nil
		case status != http.StatusUnauthorized:
			return fmt.Errorf("this computer already joined %s as %q, which answers with HTTP %d now; nothing was changed", old.ControllerBaseURL, old.WorkerID, status)
		}
		fmt.Fprintf(w.out, "The key of this computer for %s does not work any more. It gets a new one, and its Worker files are replaced.\n", old.ControllerBaseURL)
	} else {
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
			return fmt.Errorf("%w. See \"Turn on the host sandbox\" in docs/features/add-a-computer.md, or add --no-sandbox to give agents full access to this account", err)
		}
		return err
	}
	if err := makeCheckout(checkout); err != nil {
		return err
	}
	key = newWorkerKey()
	if err := w.saveJoined(cfg, key, nil, true); err != nil {
		return err
	}
	client, certificate, err := trustServer(join)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	if cfg.WorkerID, err = sendJoin(client, join, key); err != nil {
		return err
	}
	if err := w.saveJoined(cfg, key, certificate, false); err != nil {
		return fmt.Errorf("Factory knows this computer as %q now, but its files could not be written: %w. Ask an admin to remove it, and join with a new code", cfg.WorkerID, err)
	}
	fmt.Fprintf(w.out, "Joined %s as %q.\n\n", join.address, cfg.WorkerID)
	w.sayAgents(cfg)
	if runtime.GOOS == "linux" {
		fmt.Fprintln(w.out, "\nStart it now and after every restart: factory worker install")
	}
	fmt.Fprintf(w.out, "Start it only now: factory worker remote --config %s\n", w.config)
	return nil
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

// saveJoined writes the config, the key and the server's certificate, or only tries whether it can.
func (w workerService) saveJoined(cfg restserver.RemoteWorkerConfig, key, certificate []byte, try bool) (err error) {
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	files := []workerFile{{path: w.secret, data: key}, {path: w.config, data: body}}
	if cfg.ServerCertificateFile != "" {
		files = append(files, workerFile{path: w.certificate(), data: certificate})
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
	if _, err := restserver.LoadRemoteWorkerConfig(files[1].temp); err != nil {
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

func joinClient(roots *x509.CertPool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	return &http.Client{Transport: transport, Timeout: workerJoinTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// trustServer returns a client for the server, and the server's certificate when a fingerprint names it. Checking is never
// off: the first connection trusts no certificate at all, so it ends before anything is sent, and the error has the
// certificates that the server showed. The one with the fingerprint is then the only one that the client trusts.
func trustServer(join joinRequest) (*http.Client, []byte, error) {
	if join.certificate == "" {
		return joinClient(nil), nil, nil
	}
	first := joinClient(x509.NewCertPool())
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
	for _, certificate := range shown.UnverifiedCertificates {
		if restserver.Fingerprint(certificate) == join.certificate {
			roots := x509.NewCertPool()
			roots.AddCert(certificate)
			return joinClient(roots), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate.Raw}), nil
		}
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

// sendJoin trades the code for the key and returns the name this computer got.
func sendJoin(client *http.Client, join joinRequest, key []byte) (string, error) {
	name, _ := os.Hostname()
	body, err := json.Marshal(map[string]string{"code": join.code, "key": string(key), "name": name[:min(len(name), 253)]})
	if err != nil {
		return "", err
	}
	var response *http.Response
	// The same code with the same key gives the same answer again, so a lost answer costs nothing.
	for try := range 2 {
		response, err = client.Post(join.address+"/v1/worker/join", "application/json", bytes.NewReader(body))
		var refused *tls.CertificateVerificationError
		if err == nil || errors.As(err, &refused) || try > 0 {
			break
		}
	}
	if err != nil {
		return "", notReached(join.address, err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	var answer struct {
		WorkerID string `json:"worker_id"`
		Error    struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	known := json.Unmarshal(data, &answer) == nil
	switch {
	case response.StatusCode == http.StatusOK && known && answer.WorkerID != "":
		return answer.WorkerID, nil
	case answer.Error.Code == "code_refused":
		return "", errors.New("the code is wrong, was already used, or is older than 15 minutes. Make a new one in Factory")
	case answer.Error.Code == "too_many_tries":
		return "", errors.New("there were too many wrong codes. Wait 15 minutes, or make a new one in Factory")
	case response.StatusCode == http.StatusServiceUnavailable:
		return "", fmt.Errorf("%s is not ready now. Try the same line again in a minute", join.address)
	default:
		return "", fmt.Errorf("%s answered with HTTP %d. It is no Factory server that takes computers, it is an older version, or its proxy does not let /v1/worker through", join.address, response.StatusCode)
	}
}
