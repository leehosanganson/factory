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
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/server"
)

const testJoinCode = "K7QM-2XPD-9HTV"

// ownCertificate makes a certificate that signs itself, as openssl req -x509 does.
func ownCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "factory"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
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
}

func newJoinFixture(t *testing.T) *joinFixture {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("needs git")
	}
	f := &joinFixture{workerFixture: newWorkerFixture(t)}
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
	if f.status == 0 && json.Unmarshal(body, &asked) == nil && asked.Code == testJoinCode {
		f.key = asked.Key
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
	if got, err := parseWorkerJoin([]string{"http://127.0.0.1:8080", testJoinCode}); err != nil || got.address != "http://127.0.0.1:8080" {
		t.Errorf("this computer without encryption: %+v, %v", got, err)
	}
	for want, line := range map[string][]string{
		"usage":                     {"https://factory.example"},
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
	for _, want := range []string{`Joined ` + f.join.address + ` as "desk-2".`, "Claude Code: needs a key. Save it in Factory under Users > Agents.", "Pi: ", "factory worker install", "factory worker remote --config " + f.config} {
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
		}, "host sandbox is not ready: bwrap is missing. See", false},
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
