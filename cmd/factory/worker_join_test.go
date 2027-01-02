package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/server"
	workerruntime "github.com/leehosanganson/factory/internal/worker/runtime"
)

const testJoinCode = "K7QM-2XPD-9HTV"

// ownCertificate makes a certificate that signs itself, as openssl req -x509 does. So it can sign others too.
func ownCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "factory"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "factory.crt")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, file
}

func serveOwnCertificate(t *testing.T, handler http.Handler) (address, file, fingerprint string) {
	t.Helper()
	certificate, file := ownCertificate(t)
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{certificate}}
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	fingerprint, err := restserver.CertificateFingerprint(file)
	if err != nil {
		t.Fatal(err)
	}
	return server.URL, file, fingerprint
}

type joinFixture struct {
	*workerFixture
	requests []string
	// answer is the error code of the next answer, and key the one key that works.
	answer, key string
	status      int
	join        joinRequest
	// lose is how often the server takes the code and its answer gets lost, and during runs in the middle of a join.
	lose   int
	during func()
	// code is the one that works.
	code   string
	pauses []time.Duration
}

func newJoinFixture(t *testing.T) *joinFixture {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("needs git")
	}
	f := &joinFixture{workerFixture: newWorkerFixture(t), code: testJoinCode}
	f.pause = func(wait time.Duration) { f.pauses = append(f.pauses, wait) }
	if err := os.Symlink(git, filepath.Join(f.bin, "git")); err != nil {
		t.Fatal(err)
	}
	address, _, fingerprint := serveOwnCertificate(t, http.HandlerFunc(f.serve))
	f.join = joinRequest{address: address, code: testJoinCode, certificate: fingerprint}
	return f
}

func (f *joinFixture) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.requests = append(f.requests, r.URL.Path+" "+string(body))
	if r.URL.Path == "/v1/worker/probe" {
		if f.key == "" || r.Header.Get("Authorization") != "Bearer "+f.key {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var asked struct{ Code, Key, Name string }
	if f.during != nil {
		f.during()
	}
	if f.status == 0 && json.Unmarshal(body, &asked) == nil && asked.Code == f.code {
		if f.key != "" && f.key != asked.Key {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":{"code":"code_refused","message":"no"}}`)
			return
		}
		f.key = asked.Key
		if f.lose > 0 {
			f.lose--
			w.WriteHeader([]int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout}[f.lose%3])
			return
		}
		fmt.Fprint(w, `{"worker_id":"desk-2","repositories":["local"]}`)
		return
	}
	w.WriteHeader(f.status)
	fmt.Fprintf(w, `{"error":{"code":%q,"message":"no"}}`, f.answer)
}

// files are the setup files that are there, with what is in them.
func (f *joinFixture) files(t *testing.T) string {
	t.Helper()
	var all strings.Builder
	for _, path := range []string{f.config, f.secret, f.certificate()} {
		if data, err := os.ReadFile(path); err == nil {
			all.WriteString(path + "\n" + string(data) + "\n")
		}
	}
	for _, dir := range []string{filepath.Dir(f.config), filepath.Dir(f.secret)} {
		for _, pattern := range []string{".install-*", ".new-*"} {
			if left, _ := filepath.Glob(filepath.Join(dir, pattern)); len(left) > 0 {
				t.Errorf("files left behind: %v", left)
			}
		}
	}
	return all.String()
}

func TestJoinReadsTheLineFromFactory(t *testing.T) {
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	want := joinRequest{address: "https://factory.example", code: testJoinCode, certificate: fingerprint, noSandbox: true}
	for _, line := range [][]string{
		{"https://factory.example/", testJoinCode, "--certificate", fingerprint, "--no-sandbox"},
		{"--no-sandbox", "--certificate=" + strings.ToUpper(fingerprint), "https://factory.example", testJoinCode},
	} {
		if got, err := parseWorkerJoin(line); err != nil || got != want {
			t.Errorf("%v: %+v, %v", line, got, err)
		}
	}
	if got, err := parseWorkerJoin([]string{"https://factory.example"}); err != nil || got != (joinRequest{address: "https://factory.example"}) {
		t.Errorf("without the code: %+v, %v", got, err)
	}
	if got, err := parseWorkerJoin([]string{"http://127.0.0.1:8080", testJoinCode}); err != nil || got.address != "http://127.0.0.1:8080" {
		t.Errorf("this computer without encryption: %+v, %v", got, err)
	}
	for want, line := range map[string][]string{
		"usage":                     {"--no-sandbox"},
		"usage: ":                   {"https://factory.example", testJoinCode, "more"},
		"usage: factory":            {"https://factory.example", testJoinCode, "--insecure"},
		"usage: factory worker":     {"https://factory.example", testJoinCode, "--certificate"},
		"is not the address":        {"factory.example", testJoinCode},
		"factory.example/ui is not": {"https://factory.example/ui", testJoinCode},
		"has no encryption":         {"http://factory.example", testJoinCode},
		"needs an https address":    {"http://127.0.0.1", testJoinCode, "--certificate", fingerprint},
		"and a fingerprint":         {"https://factory.example", testJoinCode, "--certificate", "sha256:12"},
	} {
		_, err := parseWorkerJoin(line)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), testJoinCode) {
			t.Errorf("%v: %v, want %q", line, err, want)
		}
	}
}

func TestJoinWritesItsFilesAndChangesNothingTheSecondTime(t *testing.T) {
	f := newJoinFixture(t)
	f.agent(t, "claude")
	workerFixtureWrite(t, filepath.Join(os.Getenv("HOME"), ".pi", "agent", "auth.json"), `{"anthropic":{"type":"api_key","key":"not-real"}}`)
	if err := f.workerService.join(f.join); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^fwk_[0-9a-f]{64}$`).MatchString(f.key) || workerFixtureRead(t, f.secret) != f.key {
		t.Fatal("the key in the file is not the key that the server knows")
	}
	for _, path := range []string{f.config, f.secret, f.certificate()} {
		if info, err := os.Lstat(path); err != nil || info.Mode() != 0600 {
			t.Errorf("%s: %v %v", path, info, err)
		}
	}
	cfg, err := restserver.LoadRemoteWorkerConfig(f.config)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WorkerID != "desk-2" || cfg.ControllerBaseURL != f.join.address || cfg.ServerCertificateFile != f.certificate() || cfg.HostSandbox == nil || len(cfg.HarnessProfiles) != 2 || strings.Contains(workerFixtureRead(t, f.config), f.key) {
		t.Errorf("config %+v", cfg)
	}
	if out, err := exec.Command("git", "-C", cfg.Repositories["local"], "rev-parse", "HEAD").Output(); err != nil || len(out) < 40 {
		t.Errorf("the repository local has no commit: %s %v", out, err)
	}
	said := f.output.String()
	for _, want := range []string{`Joined ` + f.join.address + ` as "desk-2".`, "Claude Code: needs a key. Save it in Factory under Users > Agents.", "Pi: ", "factory worker install", "factory worker remote --config " + restserver.ShellWord(f.config)} {
		if !strings.Contains(said, want) {
			t.Errorf("it does not say %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, f.key) || strings.Contains(said, testJoinCode) {
		t.Error("the code or the key is on the screen")
	}

	before, asked := f.files(t), len(f.requests)
	f.output.Reset()
	if err := f.workerService.join(f.join); err != nil {
		t.Fatal(err)
	}
	if got := f.output.String(); got != `This computer already joined `+f.join.address+` as "desk-2". Nothing was changed.`+"\n" {
		t.Errorf("the second time it says %q", got)
	}
	if f.files(t) != before || len(f.requests) != asked+1 || !strings.HasPrefix(f.requests[asked], "/v1/worker/probe") {
		t.Errorf("the second time changed something: %q", f.requests[asked:])
	}

	// An admin removed it. It can join again, and says that it replaces the files.
	old := f.key
	f.key = ""
	f.output.Reset()
	if err := f.workerService.join(f.join); err != nil {
		t.Fatal(err)
	}
	if f.key == old || workerFixtureRead(t, f.secret) != f.key || !strings.Contains(f.output.String(), "It gets a new one, and its Worker files are replaced.") {
		t.Errorf("after the removal: %s", f.output.String())
	}
}

func TestJoinLeavesAllAsItWasWhenItFails(t *testing.T) {
	_, _, otherFingerprint := serveOwnCertificate(t, http.NotFoundHandler())
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	nobody := "https://" + closed.Addr().String()
	closed.Close()
	refused := func(status int, code string) func(*testing.T, *joinFixture) {
		return func(_ *testing.T, f *joinFixture) { f.status, f.answer = status, code }
	}
	for _, test := range []struct {
		name    string
		prepare func(*testing.T, *joinFixture)
		want    string
		// sent says whether the server may have seen the code.
		sent bool
	}{
		{"nobody at the address", func(_ *testing.T, f *joinFixture) { f.join.address = nobody }, nobody + " does not answer", false},
		{"nobody, and no fingerprint", func(_ *testing.T, f *joinFixture) { f.join.address, f.join.certificate = nobody, "" }, nobody + " does not answer", false},
		{"a certificate that nobody trusts", func(_ *testing.T, f *joinFixture) { f.join.certificate = "" }, "was refused: this computer does not trust it. The code was not sent", false},
		{"another certificate", func(_ *testing.T, f *joinFixture) { f.join.certificate = otherFingerprint }, "is not the one in the line from Factory", false},
		{"the certificate of another address", func(_ *testing.T, f *joinFixture) {
			f.join.address = strings.Replace(f.join.address, "127.0.0.1", "localhost", 1)
		}, "it is for another address. The code was not sent", false},
		{"a wrong, used or old code", refused(403, "code_refused"), "the code is wrong, was already used, or is older than 15 minutes", true},
		{"too many wrong codes", refused(429, "too_many_tries"), "too many wrong codes. Wait 15 minutes", true},
		{"a server that is not ready", refused(503, "not_ready"), "is not ready now", true},
		{"no Factory server", refused(404, "not_found"), "answered with HTTP 404", true},
		{"a server that sends it elsewhere", refused(302, ""), "answered with HTTP 302", true},
		{"no sandbox", func(_ *testing.T, f *joinFixture) {
			f.sandbox = func(context.Context, restserver.RemoteWorkerConfig) error { return errors.New("bwrap is missing") }
		}, sandboxAdvice(runtime.GOOS, errors.New("host sandbox is not ready: bwrap is missing")).Error(), false},
		{"no agent", func(t *testing.T, f *joinFixture) {
			if err := os.Remove(filepath.Join(f.bin, "pi")); err != nil {
				t.Fatal(err)
			}
		}, "no supported agent found", false},
		{"no git", func(t *testing.T, f *joinFixture) {
			if err := os.Remove(filepath.Join(f.bin, "git")); err != nil {
				t.Fatal(err)
			}
		}, "git is not installed", false},
		{"a Worker for Compose", func(t *testing.T, f *joinFixture) { workerFixtureWrite(t, f.secret, testWorkerKey) }, "already has another Worker setup", false},
		{"a config that somebody wrote", func(t *testing.T, f *joinFixture) { workerFixtureWrite(t, f.config, "{}") }, "already has another Worker setup", false},
		{"a link instead of the key file", func(t *testing.T, f *joinFixture) {
			workerFixtureWrite(t, filepath.Join(f.dir, "mine"), "mine")
			if err := errors.Join(os.MkdirAll(filepath.Dir(f.secret), 0700), os.Symlink(filepath.Join(f.dir, "mine"), f.secret)); err != nil {
				t.Fatal(err)
			}
		}, "already has another Worker setup", false},
		{"a link to nothing", func(t *testing.T, f *joinFixture) {
			if err := errors.Join(os.MkdirAll(filepath.Dir(f.config), 0700), os.Symlink(filepath.Join(f.dir, "nothing"), f.config)); err != nil {
				t.Fatal(err)
			}
		}, "already has another Worker setup", false},
		{"a linked folder for the key", func(t *testing.T, f *joinFixture) {
			elsewhere := filepath.Join(f.dir, "elsewhere")
			if err := errors.Join(os.MkdirAll(elsewhere, 0700), os.MkdirAll(filepath.Dir(filepath.Dir(f.secret)), 0700), os.Symlink(elsewhere, filepath.Dir(f.secret))); err != nil {
				t.Fatal(err)
			}
		}, "need a private directory", false},
		{"a file where the repository goes", func(t *testing.T, f *joinFixture) {
			workerFixtureWrite(t, filepath.Join(f.state, "factory", "checkouts", "local"), "mine")
		}, "is not a Git repository", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newJoinFixture(t)
			test.prepare(t, f)
			before := f.files(t)
			err := f.workerService.join(f.join)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %v, want %q", err, test.want)
			}
			if said := err.Error() + f.output.String(); strings.Contains(said, testJoinCode) || strings.Contains(said, workerKeyPrefix) {
				t.Errorf("the code or the key is in %q", said)
			}
			if f.files(t) != before {
				t.Errorf("the files changed to %q", f.files(t))
			}
			if sent := strings.Contains(strings.Join(f.requests, ""), testJoinCode); sent != test.sent {
				t.Errorf("the code was sent: %v", f.requests)
			}
			// The key is only kept when the server may know it.
			if _, err := os.Lstat(f.pending()); (err == nil) != (f.status == 503) {
				t.Errorf("the key for another try: %v", err)
			}
		})
	}
}

func TestAJoinedComputerAsAService(t *testing.T) {
	f := newJoinFixture(t)
	if err := f.workerService.join(f.join); err != nil {
		t.Fatal(err)
	}
	before := f.files(t)
	if err := f.run([]string{"install", "--no-sandbox"}); err == nil || !strings.Contains(err.Error(), "without options") {
		t.Fatalf("install with options: %v", err)
	}
	if err := f.run([]string{"install"}); err != nil {
		t.Fatal(err)
	}
	if f.files(t) != before || !f.running {
		t.Error("the install changed the files, or did not start the service")
	}
	f.output.Reset()
	if err := f.run([]string{"status"}); err != nil {
		t.Errorf("status: %v\n%s", err, f.output.String())
	}
	f.key = "" // An admin removed it.
	if err := f.run([]string{"status"}); err == nil {
		t.Error("the status of a removed computer is connected")
	}
	f.output.Reset()
	if err := f.run([]string{"uninstall"}); err != nil {
		t.Fatal(err)
	}
	if left := f.files(t); left != "" || !strings.Contains(f.output.String(), "Ask an admin to remove the computer from Factory too.") {
		t.Errorf("after the uninstall: %q %s", left, f.output.String())
	}
}

// sentKeys are the keys that came with the code.
func (f *joinFixture) sentKeys() (keys []string) {
	for _, request := range f.requests {
		if _, body, found := strings.Cut(request, "/v1/worker/join "); found {
			var asked struct{ Key string }
			_ = json.Unmarshal([]byte(body), &asked)
			keys = append(keys, asked.Key)
		}
	}
	return keys
}

func TestJoinSurvivesALostAnswer(t *testing.T) {
	for lost, want := range map[int][]time.Duration{1: {time.Second}, 3: {time.Second, 2 * time.Second, 4 * time.Second}} {
		f := newJoinFixture(t)
		f.lose = lost
		if err := f.workerService.join(f.join); err != nil {
			t.Fatalf("%d lost: %v", lost, err)
		}
		if keys := f.sentKeys(); len(keys) != lost+1 || slices.ContainsFunc(keys, func(key string) bool { return key != workerFixtureRead(t, f.secret) }) || !slices.Equal(f.pauses, want) {
			t.Errorf("%d lost: %d tries, waited %v", lost, len(keys), f.pauses)
		}
	}

	f := newJoinFixture(t)
	f.lose = joinTries
	before := f.files(t)
	err := f.workerService.join(f.join)
	if err == nil || !strings.Contains(err.Error(), "run the same line again") || strings.Contains(err.Error(), testJoinCode) || strings.Contains(err.Error(), f.key) || f.files(t) != before {
		t.Fatalf("all answers lost: %v", err)
	}
	if info, err := os.Lstat(f.pending()); err != nil || info.Mode() != 0600 || strings.Contains(workerFixtureRead(t, f.pending()), testJoinCode) {
		t.Fatalf("the kept key: %v %v", info, err)
	}
	// Another code gets another key, because the server may have the first one.
	other := f.join
	other.code = "2222-2222-2222"
	f.status, f.answer = 403, "code_refused"
	first := f.sentKeys()[0]
	if err := f.workerService.join(other); err == nil {
		t.Fatal("the other code worked")
	}
	if keys := f.sentKeys(); keys[len(keys)-1] == first {
		t.Error("two codes came with the same key")
	}

	f = newJoinFixture(t)
	f.lose = joinTries
	if f.workerService.join(f.join) == nil {
		t.Fatal("no answer, and it joined")
	}
	if err := f.workerService.join(f.join); err != nil {
		t.Fatalf("the same line again: %v", err)
	}
	if workerFixtureRead(t, f.secret) != f.key || len(slices.Compact(f.sentKeys())) != 1 {
		t.Error("the same line sent another key")
	}
	if _, err := os.Lstat(f.pending()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the kept key is still there: %v", err)
	}
}

// The server took the key and its answers got lost. Nothing that happens then but a clear answer may cost that key.
func TestJoinKeepsTheKeyUntilTheServerAnswers(t *testing.T) {
	for name, next := range map[string]func(f *joinFixture, away func()){
		"the server cannot be reached": func(f *joinFixture, away func()) { away() },
		"something else answers":       func(f *joinFixture, _ func()) { f.status = 404 },
		"too many wrong codes":         func(f *joinFixture, _ func()) { f.status, f.answer = 429, "too_many_tries" },
		"a mistyped code": func(f *joinFixture, _ func()) {
			f.join.code, f.status, f.answer = "2222-2222-2222", 403, "code_refused"
		},
		"a mistyped code, and no server": func(f *joinFixture, away func()) { f.join.code = "2222-2222-2222"; away() },
	} {
		t.Run(name, func(t *testing.T) {
			f := newJoinFixture(t)
			// Without a fingerprint the first connection is the one with the code.
			server := httptest.NewServer(http.HandlerFunc(f.serve))
			t.Cleanup(func() { server.Close() })
			f.join.address, f.join.certificate = server.URL, ""
			right := f.join
			f.lose = joinTries
			if f.workerService.join(f.join) == nil {
				t.Fatal("no answer, and it joined")
			}
			key, gone := f.key, false
			next(f, func() { server.Close(); gone = true })
			if err := f.workerService.join(f.join); err == nil {
				t.Fatal("it joined")
			}
			if gone {
				listener, err := net.Listen("tcp", strings.TrimPrefix(right.address, "http://"))
				if err != nil {
					t.Fatal(err)
				}
				server = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
				_ = server.Listener.Close()
				server.Listener = listener
				server.Start()
			}
			f.join, f.status, f.answer = right, 0, ""
			f.join.code = strings.ToLower(strings.ReplaceAll(right.code, "-", "")) // Typed in another way.
			f.code = f.join.code
			if err := f.workerService.join(f.join); err != nil || workerFixtureRead(t, f.secret) != key {
				t.Errorf("the right code again: %v", err)
			}
		})
	}
}

// A computer joined, an admin removed it, and its next join was killed while the files were replaced. The old key is still
// there, so the setup looks complete although it is made of two.
func TestASecondJoinThatWasKilledTrapsNobody(t *testing.T) {
	for _, before := range []int{3, 4, 5} { // The certificate, the config and the key.
		for _, next := range []string{"the same line", "a new code", "uninstall"} {
			t.Run(fmt.Sprintf("%s, killed before file %d", next, before), func(t *testing.T) {
				f := newJoinFixture(t)
				if err := f.workerService.join(f.join); err != nil {
					t.Fatal(err)
				}
				f.key = ""
				f.join.address, _, f.join.certificate = serveOwnCertificate(t, http.HandlerFunc(f.serve))
				f.killedJoin(t, before)
				half := f.files(t)
				if err := f.run([]string{"install"}); err == nil || !strings.Contains(err.Error(), "factory worker uninstall") || f.files(t) != half || f.running {
					t.Errorf("install: %v", err)
				}
				switch next {
				case "a new code":
					f.code, f.join.code, f.key = "3333-3333-3333", "3333-3333-3333", ""
				case "uninstall":
					if err := f.run([]string{"uninstall"}); err != nil || f.files(t) != "" {
						t.Fatalf("uninstall: %v, left %s", err, f.files(t))
					}
					f.key = ""
				}
				if err := f.workerService.join(f.join); err != nil {
					t.Fatal(err)
				}
				cfg, key, joined, err := f.joined()
				if err != nil || !joined || string(key) != f.key || cfg.ControllerBaseURL != f.join.address {
					t.Errorf("afterwards: %+v %v %v", cfg, joined, err)
				}
				if status, err := workerruntime.ProbeWorker(t.Context(), cfg, key); err != nil || status != http.StatusNoContent {
					t.Errorf("the Worker: %d %v", status, err)
				}
			})
		}
	}
}

func TestJoinAsksForTheCode(t *testing.T) {
	f := newJoinFixture(t)
	f.join.code = ""
	input := strings.NewReader("  " + testJoinCode + "\r\nthe rest")
	f.in = input
	if err := f.workerService.join(f.join); err != nil {
		t.Fatal(err)
	}
	if rest, _ := io.ReadAll(input); string(rest) != "the rest" || strings.Contains(f.output.String(), "Code from Factory") || strings.Contains(f.output.String(), testJoinCode) {
		t.Errorf("left %q, said %s", rest, f.output.String())
	}
	// A computer that already joined needs no code.
	f.in = strings.NewReader("")
	if err := f.workerService.join(f.join); err != nil || !strings.Contains(f.output.String(), "Nothing was changed.") {
		t.Errorf("again: %v", err)
	}

	f = newJoinFixture(t)
	f.join.code, f.in = "", strings.NewReader("\n")
	if err := f.workerService.join(f.join); err == nil || !strings.Contains(err.Error(), "there was no code") || len(f.requests) != 0 || f.files(t) != "" {
		t.Errorf("no code: %v", err)
	}
}

func TestJoinSaysWhatTheServiceDoes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("there is no service")
	}
	for state, runs := range map[string]bool{"active": true, "activating": true, "inactive": false, "failed": false} {
		f := newJoinFixture(t)
		f.command = func(name string, args ...string) (string, error) {
			if name != "systemctl" || !slices.Contains(args, "show") || !slices.Contains(args, workerUnit) {
				t.Errorf("unexpected command %s %v", name, args)
			}
			return "ActiveState=" + state + "\n", nil
		}
		if err := f.workerService.join(f.join); err != nil {
			t.Fatal(err)
		}
		said := f.output.String()
		if again, start := strings.Contains(said, "it works for this server again, with the new key"), strings.Contains(said, "Start it "); again != runs || start == runs {
			t.Errorf("%s: %s", state, said)
		}
	}
}

func TestOnlyOneJoinRunsAtATime(t *testing.T) {
	f := newJoinFixture(t)
	second := f.workerService
	second.out = io.Discard
	var refused error
	f.during = func() { f.during = nil; refused = second.join(f.join) }
	if err := f.workerService.join(f.join); err != nil {
		t.Fatal(err)
	}
	if refused == nil || !strings.Contains(refused.Error(), "another factory worker join is running") || len(f.sentKeys()) != 1 {
		t.Errorf("the second join: %v, %d codes sent", refused, len(f.sentKeys()))
	}
	if err := second.join(f.join); err != nil {
		t.Errorf("afterwards: %v", err)
	}
}

// killedJoin stops a join before it renames a file for the nth time, as if its process had been killed there.
func (f *joinFixture) killedJoin(t *testing.T, before int) {
	t.Helper()
	working, renames := f.rename, 0
	defer func() {
		f.rename = working
		if recover() == nil {
			t.Fatalf("there are only %d renames", renames)
		}
	}()
	f.rename = func(from, to string) error {
		if renames++; renames == before {
			panic("killed")
		}
		return working(from, to)
	}
	_ = f.workerService.join(f.join)
}

func TestAJoinThatWasKilledTrapsNobody(t *testing.T) {
	for before := 1; before <= 5; before++ {
		f := newJoinFixture(t)
		f.killedJoin(t, before)
		if err := f.workerService.join(f.join); err != nil {
			t.Fatalf("killed before file %d, then the same line: %v", before, err)
		}
		if workerFixtureRead(t, f.secret) != f.key {
			t.Errorf("killed before file %d: the key is not the one of the server", before)
		}

		f = newJoinFixture(t)
		f.killedJoin(t, before)
		left := filepath.Join(filepath.Dir(f.secret), ".install-1")
		workerFixtureWrite(t, left, "a key")
		if before > 2 {
			if err := f.run([]string{"install"}); err == nil || !strings.Contains(err.Error(), "factory worker uninstall") {
				t.Errorf("killed before file %d, then install: %v", before, err)
			}
		}
		f.command = func(string, ...string) (string, error) { return "", errors.New("there is no systemd") }
		if err := f.run([]string{"uninstall"}); err != nil {
			t.Fatalf("killed before file %d, then uninstall: %v", before, err)
		}
		if _, err := os.Lstat(filepath.Dir(f.secret)); f.files(t) != "" || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("killed before file %d: uninstall left %s %v", before, f.files(t), err)
		}
		f.key = "" // The admin removed it, and made a new code.
		if err := f.workerService.join(f.join); err != nil {
			t.Errorf("killed before file %d, then from the start: %v", before, err)
		}
	}

	// What does not work any more names the way out.
	f := newJoinFixture(t)
	if err := f.workerService.join(f.join); err != nil {
		t.Fatal(err)
	}
	f.status = 404
	config := workerFixtureRead(t, f.config)
	for name, change := range map[string]string{"no config": "", "a server that is gone": strings.ReplaceAll(config, f.join.address, "https://127.0.0.1:1")} {
		workerFixtureWrite(t, f.config, change)
		if err := f.workerService.join(f.join); err == nil || !strings.Contains(err.Error(), "factory worker uninstall") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// signedBy makes a certificate for a server, signed by another one.
func signedBy(t *testing.T, issuer tls.Certificate) tls.Certificate {
	t.Helper()
	parent, err := x509.ParseCertificate(issuer.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "server"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, issuer.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der, issuer.Certificate[0]}, PrivateKey: key}
}

func TestJoinTrustsOnlyTheCertificateOfTheServerItself(t *testing.T) {
	authority, _ := ownCertificate(t)
	leaf := signedBy(t, authority)
	fingerprint := func(certificate tls.Certificate) string {
		parsed, err := x509.ParseCertificate(certificate.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return restserver.Fingerprint(parsed)
	}
	// serve shows a certificate that can change from one connection to the next.
	serve := func(t *testing.T, shown func() *tls.Certificate) *joinFixture {
		f := newJoinFixture(t)
		server := httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
		server.TLS = &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return shown(), nil }}
		server.Config.ErrorLog = log.New(io.Discard, "", 0)
		server.StartTLS()
		server.TLS.Certificates = nil
		t.Cleanup(server.Close)
		f.join.address = server.URL
		return f
	}

	t.Run("one that a private authority signed", func(t *testing.T) {
		f := serve(t, func() *tls.Certificate { return &leaf })
		f.join.certificate = fingerprint(leaf)
		if err := f.workerService.join(f.join); err != nil {
			t.Fatal(err)
		}
		f.output.Reset()
		if err := f.workerService.join(f.join); err != nil || !strings.Contains(f.output.String(), "Nothing was changed.") {
			t.Errorf("the Worker itself: %v %s", err, f.output.String())
		}
	})
	t.Run("the authority is not enough", func(t *testing.T) {
		f := serve(t, func() *tls.Certificate { return &leaf })
		f.join.certificate = fingerprint(authority)
		if err := f.workerService.join(f.join); err == nil || !strings.Contains(err.Error(), "is not the one in the line") || len(f.requests) != 0 {
			t.Errorf("%v, sent %v", err, f.requests)
		}
	})
	t.Run("another one before the code is sent", func(t *testing.T) {
		connections := 0
		f := serve(t, func() *tls.Certificate {
			if connections++; connections == 1 {
				return &authority
			}
			return &leaf
		})
		f.join.certificate = fingerprint(authority)
		if err := f.workerService.join(f.join); err == nil || !strings.Contains(err.Error(), "The code was not sent") || len(f.requests) != 0 {
			t.Errorf("%v, sent %v", err, f.requests)
		}
	})
	t.Run("another one after the computer joined", func(t *testing.T) {
		shown := &authority
		f := serve(t, func() *tls.Certificate { return shown })
		f.join.certificate = fingerprint(authority)
		if err := f.workerService.join(f.join); err != nil {
			t.Fatal(err)
		}
		shown, f.requests = &leaf, nil
		if err := f.workerService.join(f.join); err == nil || len(f.requests) != 0 {
			t.Errorf("the key was sent: %v, %v", err, f.requests)
		}
	})
}

// A shell must read each shown command as one address and one path.
func TestShownCommandsCanBePasted(t *testing.T) {
	for _, word := range []string{"/Users/ada/Library/Application Support/factory/host-worker/worker.json", "https://[::1]:8443", "https://factory.example", `it's "100%" $HOME`} {
		for _, shell := range []string{"/bin/sh", "/bin/zsh", "/usr/bin/zsh"} {
			if _, err := os.Stat(shell); err != nil {
				continue
			}
			if got, err := exec.Command(shell, "-c", "printf '<%s>' "+restserver.ShellWord(word)).CombinedOutput(); err != nil || string(got) != "<"+word+">" {
				t.Errorf("%s reads %s as %s: %v", shell, restserver.ShellWord(word), got, err)
			}
		}
	}
	if got := restserver.ShellWord("https://factory.example:8443"); got != "https://factory.example:8443" {
		t.Errorf("a plain address became %s", got)
	}
}

func TestAMacIsNotSentToTheLinuxSandbox(t *testing.T) {
	cause := errors.New("host sandbox is not ready")
	if got := sandboxAdvice("darwin", cause).Error(); !strings.Contains(got, "--no-sandbox") || !strings.Contains(got, "On a Mac") || strings.Contains(got, "Turn on") {
		t.Errorf("on a Mac: %s", got)
	}
	if got := sandboxAdvice("linux", cause); !errors.Is(got, cause) || !strings.Contains(got.Error(), "Turn on the host sandbox") {
		t.Errorf("on Linux: %v", got)
	}
}
