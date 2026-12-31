package restprovider

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNormalizeGitLinkURLAcceptsPublicHTTPSLinks(t *testing.T) {
	cases := map[string]string{
		"https://gitlab.com/group/project":           "https://gitlab.com/group/project",
		"https://gitlab.com/group/sub/project.git":   "https://gitlab.com/group/sub/project.git",
		"  https://gitlab.com/group/project/  ":      "https://gitlab.com/group/project",
		"https://GitLab.COM/group/project":           "https://gitlab.com/group/project",
		"https://gitlab.com:443/group/project":       "https://gitlab.com/group/project",
		"https://code.example.org/team/website.git/": "https://code.example.org/team/website.git",
	}
	for input, want := range cases {
		got, ok := NormalizeGitLinkURL(input)
		if !ok || got != want {
			t.Errorf("NormalizeGitLinkURL(%q) = %q, %v; want %q", input, got, ok, want)
		}
	}
}

func TestNormalizeGitLinkURLRefusesUnsafeLinks(t *testing.T) {
	inputs := []string{
		"",
		"http://gitlab.com/group/project",
		"ssh://git@gitlab.com/group/project",
		"git@gitlab.com:group/project.git",
		"git://gitlab.com/group/project",
		"file:///etc/passwd",
		"ext::sh -c touch% /tmp/x",
		"https://user:secret@gitlab.com/group/project",
		"https://gitlab.com/group/project?token=1",
		"https://gitlab.com/group/project#frag",
		"https://gitlab.com:8443/group/project",
		"https://127.0.0.1/group/project",
		"https://169.254.169.254/latest",
		"https://[::1]/group/project",
		"https://localhost/group/project",
		"https://intranet/group/project",
		"https://gitlab.com/../secret",
		"https://gitlab.com/group//project",
		"https://gitlab.com/group/./project",
		"https://gitlab.com/-upload-pack=evil",
		"https://-evil.example.com/project",
		"https://gitlab.com/group/project%2e",
		"https://gitlab.com/group with space",
		"https://gitlab.com/group\nproject",
		"https://gitlab.com/" + strings.Repeat("a", 600),
		"https://gitlab.com/",
		"--upload-pack=touch /tmp/x",
	}
	for _, input := range inputs {
		if got, ok := NormalizeGitLinkURL(input); ok {
			t.Errorf("NormalizeGitLinkURL(%q) accepted as %q; want refused", input, got)
		}
	}
}

func TestGitLinkAddressAllowedRefusesNonPublicAddresses(t *testing.T) {
	refused := []string{
		"127.0.0.1", "127.1.2.3", "10.0.0.5", "172.16.4.4", "192.168.1.9", "169.254.169.254",
		"100.64.0.1", "0.0.0.0", "224.0.0.1", "240.0.0.1", "192.0.2.10", "198.18.0.1",
		"::1", "::", "fe80::1", "fc00::1", "ff02::1", "::ffff:127.0.0.1", "::ffff:10.1.2.3",
		"64:ff9b::7f00:1", "2002:7f00:1::1",
	}
	for _, text := range refused {
		addr := netip.MustParseAddr(text)
		if gitLinkAddressAllowed(addr) {
			t.Errorf("address %s allowed; want refused", text)
		}
	}
	for _, text := range []string{"93.184.216.34", "140.82.112.3", "2606:2800:220:1:248:1893:25c8:1946"} {
		if !gitLinkAddressAllowed(netip.MustParseAddr(text)) {
			t.Errorf("public address %s refused", text)
		}
	}
}

func TestGitLinkCloneArgsAreHardened(t *testing.T) {
	args, env := GitLinkCloneArgs("https://gitlab.com/group/project", "/work/repository")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"protocol.allow=never", "protocol.https.allow=always", "http.followRedirects=false",
		"core.hooksPath=/dev/null", "credential.helper=", "submodule.recurse=false", "maintenance.auto=false",
		"--depth=1", "--single-branch", "--no-tags", "--no-recurse-submodules",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("clone args %q lack %q", joined, want)
		}
	}
	if idx := slices.Index(args, "--"); idx < 0 || args[idx+1] != "https://gitlab.com/group/project" {
		t.Errorf("clone args %q do not pass the URL after --", joined)
	}
	for _, want := range []string{"GIT_ALLOW_PROTOCOL=https", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_GLOBAL=/dev/null"} {
		if !slices.Contains(env, want) {
			t.Errorf("clone env lacks %s", want)
		}
	}
}

// publicResolver answers every host with a public address, so the clone test
// reaches the git step.
func publicResolver(t *testing.T) {
	t.Helper()
	previous := gitLinkResolver
	gitLinkResolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	t.Cleanup(func() { gitLinkResolver = previous })
}

// fakeGit installs a git stand-in on PATH. body runs as the shell script's
// remaining lines; argvLog receives the arguments of each call.
func fakeGit(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	argvLog := filepath.Join(dir, "argv.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + argvLog + "\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argvLog
}

func TestCloneGitLinkRefusesNonPublicHostBeforeGit(t *testing.T) {
	previous := gitLinkResolver
	gitLinkResolver = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.20.30.40")}, nil
	}
	t.Cleanup(func() { gitLinkResolver = previous })
	argvLog := fakeGit(t, "exit 0")
	dest := filepath.Join(t.TempDir(), "repository")
	err := CloneGitLink(context.Background(), "https://gitlab.example.com/group/project", dest)
	if !errors.Is(err, ErrGitLinkRefused) {
		t.Fatalf("CloneGitLink error = %v; want ErrGitLinkRefused", err)
	}
	if _, statErr := os.Stat(argvLog); statErr == nil {
		t.Fatal("git ran for a non-public host")
	}
}

func TestCloneGitLinkRunsFilteredHardenedClone(t *testing.T) {
	publicResolver(t)
	argvLog := fakeGit(t, `case " $* " in *' clone '*) for d; do :; done; mkdir -p "$d"; printf 'x' > "$d/file.txt";; esac`)
	dest := filepath.Join(t.TempDir(), "repository")
	if err := CloneGitLink(context.Background(), "https://gitlab.example.com/group/project.git", dest); err != nil {
		t.Fatalf("CloneGitLink error = %v", err)
	}
	logged, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(logged)), "\n")
	for _, want := range []string{"--filter=blob:none", "--no-tags", "credential.helper=", "protocol.allow=never", "--"} {
		if !slices.Contains(args, want) {
			t.Errorf("git argv %q lacks %q", args, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "file.txt")); err != nil {
		t.Fatalf("clone output missing: %v", err)
	}
}

func TestCloneGitLinkHistory(t *testing.T) {
	publicResolver(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	runGit(t, source, "init", "-q", "-b", "main")
	for _, text := range []string{"old", "new"} {
		if err := os.WriteFile(filepath.Join(source, "file"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		runGit(t, source, "add", "file")
		runGit(t, source, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-qm", text)
	}
	oldBlob, err := exec.Command(realGit, "-C", source, "rev-parse", "HEAD^:file").Output()
	if err != nil {
		t.Fatal(err)
	}
	const link = "https://gitlab.example.com/group/project"
	for _, filter := range []string{"false", "true"} {
		t.Run("filter="+filter, func(t *testing.T) {
			runGit(t, source, "config", "uploadpack.allowFilter", filter)
			fakeGit(t, `export GIT_ALLOW_PROTOCOL=file
exec "`+realGit+`" -c "url.file://`+source+`.insteadOf=`+link+`" "$@"`)
			dest := filepath.Join(t.TempDir(), "repository")
			if err := CloneGitLink(context.Background(), link, dest); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(filepath.Join(dest, "file")); err != nil || string(data) != "new" {
				t.Fatalf("checkout = %q, %v", data, err)
			}
			shallow, err := exec.Command(realGit, "-C", dest, "rev-parse", "--is-shallow-repository").Output()
			if err != nil || (strings.TrimSpace(string(shallow)) == "true") != (filter == "false") {
				t.Errorf("unexpected shallow state: %q, %v", shallow, err)
			}
			if err := exec.Command(realGit, "-C", dest, "rev-parse", "--verify", "HEAD^").Run(); (err == nil) != (filter == "true") {
				t.Errorf("unexpected parent availability: %v", err)
			}
			if err := exec.Command(realGit, "-C", dest, "--no-lazy-fetch", "cat-file", "-e", strings.TrimSpace(string(oldBlob))).Run(); err == nil {
				t.Error("downloaded historical blob")
			}
		})
	}
}

func TestGitLinkKeepsShallowCheckout(t *testing.T) {
	publicResolver(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	source, _ := gitLabPushWorktree(t)
	runGit(t, source, "branch", "-M", "main")
	runGit(t, source, "config", "uploadpack.allowFilter", "true")
	message := filepath.Join(t.TempDir(), "message")
	var history strings.Builder
	for history.Len() < 256<<10 {
		history.WriteString(rand.Text())
	}
	if err := os.WriteFile(message, []byte(history.String()), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-F", message}, {"-m", "tip"}} {
		runGit(t, source, append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--allow-empty", "-q"}, args...)...)
	}
	const link = "https://gitlab.example.com/group/project"
	for _, mode := range []string{"size", "refused", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			var warning strings.Builder
			previous := log.Writer()
			log.SetOutput(&warning)
			t.Cleanup(func() { log.SetOutput(previous) })
			var before string
			switch mode {
			case "size":
				limit := gitLinkMaxBytes
				gitLinkMaxBytes = 96 << 10
				t.Cleanup(func() { gitLinkMaxBytes = limit })
			case "refused":
				before = `case " $* " in *' --filter=blob:none '*) exit 128;; esac`
			case "timeout":
				limit := gitLinkCloneTimeout
				gitLinkCloneTimeout = time.Second
				t.Cleanup(func() { gitLinkCloneTimeout = limit })
				before = `case " $* " in *' --unshallow '*) exec sleep 10;; esac`
			}
			fakeGit(t, before+`
export GIT_ALLOW_PROTOCOL=file
exec "`+git+`" -c "url.file://`+source+`.insteadOf=`+link+`" "$@"`)
			dest := filepath.Join(t.TempDir(), "repository")
			if err := CloneGitLink(t.Context(), link, dest); err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(filepath.Join(dest, "file")); err != nil || string(data) != "change" {
				t.Fatalf("checkout = %q, %v", data, err)
			}
			if size, err := directorySize(dest); err != nil || size > gitLinkMaxBytes || string(gitOutputForTest(t, dest, "rev-parse", "--is-shallow-repository")) != "true\n" {
				t.Fatalf("expected only a shallow checkout, size %d, %v", size, err)
			}
			if !strings.Contains(warning.String(), "history is unavailable") || strings.Contains(warning.String(), link) {
				t.Fatalf("unexpected warning: %q", warning.String())
			}
		})
	}
}

func TestCloneGitLinkFailureReturnsFixedMessage(t *testing.T) {
	publicResolver(t)
	fakeGit(t, "echo 'fatal: secret token detail https://gitlab.example.com/group/project' >&2; exit 128")
	dest := filepath.Join(t.TempDir(), "repository")
	err := CloneGitLink(context.Background(), "https://gitlab.example.com/group/project", dest)
	if !errors.Is(err, ErrGitLinkRefused) {
		t.Fatalf("CloneGitLink error = %v; want ErrGitLinkRefused", err)
	}
	if strings.Contains(err.Error(), "gitlab.example.com") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error text leaks link or git output: %q", err)
	}
	if _, statErr := os.Stat(dest); statErr == nil {
		t.Fatal("failed clone left its destination behind")
	}
}

func TestCloneGitLinkStopsAtSizeCap(t *testing.T) {
	publicResolver(t)
	previous := gitLinkMaxBytes
	gitLinkMaxBytes = 1 << 20
	t.Cleanup(func() { gitLinkMaxBytes = previous })
	fakeGit(t, `for d; do :; done; mkdir -p "$d"; head -c 4000000 /dev/zero > "$d/big.bin"; sleep 10`)
	dest := filepath.Join(t.TempDir(), "repository")
	start := time.Now()
	err := CloneGitLink(context.Background(), "https://gitlab.example.com/group/project", dest)
	if !errors.Is(err, ErrGitLinkRefused) {
		t.Fatalf("CloneGitLink error = %v; want ErrGitLinkRefused", err)
	}
	if time.Since(start) > 8*time.Second {
		t.Fatalf("size cap did not stop the clone promptly: %s", time.Since(start))
	}
	if _, statErr := os.Stat(dest); statErr == nil {
		t.Fatal("oversized clone left its destination behind")
	}
}

func TestCloneGitLinkStopsAtTimeout(t *testing.T) {
	publicResolver(t)
	previous := gitLinkCloneTimeout
	gitLinkCloneTimeout = 300 * time.Millisecond
	t.Cleanup(func() { gitLinkCloneTimeout = previous })
	fakeGit(t, "sleep 20")
	dest := filepath.Join(t.TempDir(), "repository")
	start := time.Now()
	err := CloneGitLink(context.Background(), "https://gitlab.example.com/group/project", dest)
	if !errors.Is(err, ErrGitLinkRefused) {
		t.Fatalf("CloneGitLink error = %v; want ErrGitLinkRefused", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("timeout did not stop the clone: %s", time.Since(start))
	}
}

// Git makes and removes files while the size is counted. A file that is gone by then does not count.
func TestDirectorySizeWhileFilesDisappear(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kept"), []byte("1234"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				for i := range 20 {
					_ = os.WriteFile(filepath.Join(dir, fmt.Sprint("lock", i)), nil, 0o600)
				}
				for i := range 20 {
					_ = os.Remove(filepath.Join(dir, fmt.Sprint("lock", i)))
				}
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for range 2000 {
		if size, err := directorySize(dir); err != nil || size != 4 {
			t.Fatalf("size %d, %v", size, err)
		}
	}
}
