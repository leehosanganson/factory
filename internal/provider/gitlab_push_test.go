package restprovider

import (
	"context"
	"encoding/pem"
	"io"
	"log"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakeGitLabGit serves git smart HTTP over TLS with a private CA. It asks for
// Basic credentials and accepts only oauth2 with the test token, the way
// GitLab accepts an access token.
type fakeGitLabGit struct {
	server   *httptest.Server
	caFile   string
	bare     string
	mu       sync.Mutex
	requests []string
	auth     []string
	redirect string
}

func newFakeGitLabGit(t *testing.T) *fakeGitLabGit {
	t.Helper()
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git exec path unavailable")
	}
	backend := filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend unavailable")
	}
	root := t.TempDir()
	fake := &fakeGitLabGit{bare: filepath.Join(root, "group", "sub", "project.git")}
	runGit(t, root, "init", "-q", "--bare", fake.bare)
	cgiHandler := &cgi.Handler{Path: backend, Root: "/", Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=oauth2"}}
	fake.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		fake.mu.Lock()
		fake.requests = append(fake.requests, r.Method+" "+r.URL.RequestURI())
		if ok {
			fake.auth = append(fake.auth, user+":"+password)
		}
		redirect := fake.redirect
		fake.mu.Unlock()
		if redirect != "" {
			http.Redirect(w, r, redirect+r.URL.RequestURI(), http.StatusFound)
			return
		}
		if !ok || user != "oauth2" || password != gitLabTestToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="GitLab"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		cgiHandler.ServeHTTP(w, r)
	}))
	fake.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	fake.server.StartTLS()
	t.Cleanup(fake.server.Close)
	fake.caFile = filepath.Join(t.TempDir(), "gitlab-ca.pem")
	if err := os.WriteFile(fake.caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: fake.server.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	return fake
}

func (f *fakeGitLabGit) seen() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...), append([]string(nil), f.auth...)
}

func (f *fakeGitLabGit) remote(caFile string) GitLabRemote {
	return GitLabRemote{BaseURL: f.server.URL, CAFile: caFile}
}

// gitLabPushWorktree makes a committed worktree with no origin, like a job's
// private workspace.
func gitLabPushWorktree(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	runGit(t, root, "init", "-q")
	if err := os.WriteFile(filepath.Join(root, "file"), []byte("change"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit(t, root, "add", "file")
	runGit(t, root, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit", "-qm", "change")
	return root, strings.TrimSpace(string(gitOutputForTest(t, root, "rev-parse", "HEAD")))
}

func remoteBranch(t *testing.T, bare string) string {
	t.Helper()
	output, err := exec.Command("git", "--git-dir", bare, "rev-parse", "--verify", "-q", "refs/heads/"+JobBranch(testJobID)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

// recordGitArgv puts a git wrapper first on PATH that logs each argv and then
// runs the real git.
func recordGitArgv(t *testing.T, beforeExec string) string {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "argv.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> '" + logPath + "'\n" + beforeExec + "\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func TestGitPushBranchToGitLabPushesWithTokenOnlyThroughCredentialHelper(t *testing.T) {
	fake := newFakeGitLabGit(t)
	worktree, commit := gitLabPushWorktree(t)
	hookMarker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(worktree, ".git", "hooks", "pre-push")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch '"+hookMarker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	runGit(t, worktree, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "commit", "--allow-empty", "-qm", "later HEAD")
	argvLog := recordGitArgv(t, `case " $* " in
  *' push --porcelain '*) ;;
  *) test -z "$FACTORY_GITLAB_TOKEN" || exit 1 ;;
esac`)
	if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err != nil {
		t.Fatalf("GitPushBranchToGitLab() error = %v", err)
	}
	if got := remoteBranch(t, fake.bare); got != commit {
		t.Fatalf("remote branch = %q, want %q", got, commit)
	}
	requests, auth := fake.seen()
	if len(auth) == 0 {
		t.Fatalf("push sent no credentials; requests %v", requests)
	}
	for _, credential := range auth {
		if credential != "oauth2:"+gitLabTestToken {
			t.Errorf("credential = %q, want user oauth2 with the token", credential)
		}
	}
	for _, request := range requests {
		if !strings.Contains(request, "/group/sub/project.git/") || strings.Contains(request, gitLabTestToken) {
			t.Errorf("unexpected push request %q", request)
		}
	}
	if _, err := os.Stat(hookMarker); !os.IsNotExist(err) {
		t.Fatal("pre-push hook ran during publication")
	}
	argv, err := os.ReadFile(argvLog)
	if err != nil || len(argv) == 0 {
		t.Fatalf("git argv not recorded: %v", err)
	}
	if !strings.Contains(string(argv), "-c push.gpgSign=false") {
		t.Error("push signing not explicitly disabled")
	}
	if strings.Contains(string(argv), gitLabTestToken) {
		t.Fatalf("token appeared in git argv: %s", argv)
	}
	if !strings.Contains(string(argv), " "+fake.server.URL+"/group/sub/project.git "+commit+":refs/heads/"+JobBranch(testJobID)) {
		t.Fatalf("push did not use the plain configured project URL: %s", argv)
	}
	config, err := os.ReadFile(filepath.Join(worktree, ".git", "config"))
	if err != nil || strings.Contains(string(config), gitLabTestToken) || strings.Contains(string(config), "oauth2") {
		t.Fatalf("token or credential stored in repository config: %s %v", config, err)
	}
}

func TestGitPushBranchToGitLabRequiresRecordedCommit(t *testing.T) {
	fake := newFakeGitLabGit(t)
	worktree, commit := gitLabPushWorktree(t)
	blob := strings.TrimSpace(string(gitOutputForTest(t, worktree, "rev-parse", "HEAD:file")))
	runGit(t, worktree, "-c", "user.name=Factory", "-c", "user.email=factory@localhost", "tag", "-a", "release", "-m", "release")
	tag := strings.TrimSpace(string(gitOutputForTest(t, worktree, "rev-parse", "refs/tags/release")))
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	for _, invalid := range []string{"HEAD", commit[:12], strings.Repeat("a", len(commit)), blob, tag} {
		if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), invalid); err == nil {
			t.Fatalf("accepted invalid commit %q", invalid)
		}
	}
	if requests, _ := fake.seen(); len(requests) != 0 {
		t.Fatal("invalid commit reached the server")
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Fatalf("temporary push repositories left behind: %v, %v", entries, err)
	}
}

func TestGitPushBranchToGitLabIgnoresHostileHome(t *testing.T) {
	fake := newFakeGitLabGit(t)
	worktree, commit := gitLabPushWorktree(t)
	home := t.TempDir()
	marker := filepath.Join(home, "ran")
	config := filepath.Join(home, ".gitconfig")
	runGit(t, home, "config", "--file", config, "http.proxy", "http://127.0.0.1:1")
	runGit(t, home, "config", "--file", config, "filter.hostile.clean", "touch '"+marker+"'")
	attrs := filepath.Join(home, ".config", "git", "attributes")
	if err := os.MkdirAll(filepath.Dir(attrs), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attrs, []byte("* filter=hostile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	// Git need not invoke a clean filter during push. Check the boundary too.
	recordGitArgv(t, `if test -n "$FACTORY_GITLAB_TOKEN"; then
  test -d "$HOME" && test "$(dirname "$HOME")" = "$2" || exit 1
  case "$XDG_CONFIG_HOME" in "$HOME"/*) ;; *) exit 1 ;; esac
  case " $* " in *' -c core.attributesFile=/dev/null '*) ;; *) exit 1 ;; esac
fi`)
	if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err != nil {
		t.Fatal(err)
	}
	if remoteBranch(t, fake.bare) != commit {
		t.Fatal("commit was not pushed")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("home filter ran during publication")
	}
}

func TestGitPushBranchToGitLabAlternates(t *testing.T) {
	for _, name := range []string{"chained", "relative", "not a directory"} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeGitLabGit(t)
			worktree, commit := gitLabPushWorktree(t)
			objects := filepath.Join(worktree, ".git", "objects")
			donor := filepath.Join(worktree, "donor.git")
			alternate := filepath.Join(donor, "objects")
			if err := os.Mkdir(donor, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(objects, alternate); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(worktree, "ran")
			runGit(t, worktree, "config", "--file", filepath.Join(donor, "config"), "credential.helper", "!touch '"+marker+"'")
			link := func(from, to string) {
				t.Helper()
				info := filepath.Join(from, "info")
				if err := os.MkdirAll(info, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(to+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			switch name {
			case "chained":
				middle := filepath.Join(worktree, "middle")
				link(objects, middle)
				link(middle, alternate)
			case "relative":
				link(objects, "../../donor.git/objects")
			case "not a directory":
				if err := os.WriteFile(objects, []byte(alternate), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			leak := filepath.Join(t.TempDir(), "token-leak")
			log := recordGitArgv(t, `case " $* " in
  *' push --porcelain '*) ;;
  *) test -z "$FACTORY_GITLAB_TOKEN" || touch '`+leak+`' ;;
esac`)
			err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit)
			if name == "not a directory" {
				if requests, _ := fake.seen(); err == nil || strings.Contains(err.Error(), gitLabTestToken) || len(requests) != 0 {
					t.Fatal("invalid object store did not fail closed")
				}
			} else if err != nil || remoteBranch(t, fake.bare) != commit {
				t.Fatal("alternate commit was not pushed")
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatal("alternate credential helper ran")
			}
			if _, err := os.Stat(leak); !os.IsNotExist(err) {
				t.Fatal("token reached a git command other than the push")
			}
			if argv, err := os.ReadFile(log); err != nil || strings.Contains(string(argv), gitLabTestToken) {
				t.Fatal("cannot verify token-free git arguments")
			}
		})
	}
}

func TestGitPushBranchToGitLabUsesHTTPSForSSHOrigin(t *testing.T) {
	fake := newFakeGitLabGit(t)
	worktree, commit := gitLabPushWorktree(t)
	runGit(t, worktree, "remote", "add", "origin", "git@127.0.0.1:"+gitLabTestProject+".git")
	if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err != nil {
		t.Fatal(err)
	}
	if remoteBranch(t, fake.bare) != commit {
		t.Fatal("matching SSH origin was not pushed over HTTPS")
	}
}

func TestGitPushBranchToGitLabIgnoresWorktreeSettings(t *testing.T) {
	fake := newFakeGitLabGit(t)
	root, commit := gitLabPushWorktree(t)
	worktree := filepath.Join(t.TempDir(), "linked")
	runGit(t, root, "worktree", "add", "--detach", worktree, commit)
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script := filepath.Join(dir, "pre-push")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	included := filepath.Join(dir, "included")
	runGit(t, dir, "config", "--file", included, "http."+fake.server.URL+"/.sslCAInfo", filepath.Join(dir, "missing"))
	runGit(t, worktree, "config", "include.path", included)
	runGit(t, worktree, "config", "http."+fake.server.URL+"/.sslVerify", "false")
	runGit(t, worktree, "config", "push.gpgSign", "true")
	runGit(t, worktree, "config", "gpg.program", script)
	runGit(t, worktree, "config", "core.hooksPath", dir)
	runGit(t, worktree, "config", "extensions.worktreeConfig", "true")
	runGit(t, worktree, "config", "--worktree", "core.fsmonitor", script)
	if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("worktree program ran during publication")
	}
	if remoteBranch(t, fake.bare) != commit {
		t.Fatal("linked worktree commit was not pushed")
	}
}

func TestGitPushBranchToGitLabIgnoresLateConfigChange(t *testing.T) {
	fake, other := newFakeGitLabGit(t), newFakeGitLabGit(t)
	worktree, commit := gitLabPushWorktree(t)
	config := filepath.Join(worktree, ".git", "config")
	// Change the URL after validation, immediately before the real git push.
	recordGitArgv(t, `case " $* " in
  *' push --porcelain '*)
    printf '%s\n' '[url "`+other.server.URL+`/"]' 'insteadOf = `+fake.server.URL+`/' >> '`+config+`' ;;
esac`)
	if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(config)
	if err != nil || !strings.Contains(string(data), other.server.URL) {
		t.Fatal("test did not change the worktree config")
	}
	if requests, _ := other.seen(); len(requests) != 0 || remoteBranch(t, fake.bare) != commit {
		t.Fatal("late config change redirected publication")
	}
}

func TestGitPushBranchToGitLabNeedsCAFileForPrivateCA(t *testing.T) {
	t.Setenv("GIT_SSL_NO_VERIFY", "1")
	fake := newFakeGitLabGit(t)
	worktree, commit := gitLabPushWorktree(t)
	runGit(t, worktree, "config", "http."+fake.server.URL+"/.sslVerify", "false")
	if err := GitPushBranchToGitLab(context.Background(), fake.remote(""), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err == nil || strings.Contains(err.Error(), gitLabTestToken) {
		t.Fatal("push trusted a private CA without ca_file")
	}
	if requests, _ := fake.seen(); len(requests) != 0 || remoteBranch(t, fake.bare) != "" {
		t.Fatalf("push reached the server without a trusted certificate: %v", requests)
	}
	if env := strings.Join(gitLabEnvironment("gitlab.example.com", "token", "/etc/factory/ca.pem"), "\n"); !strings.Contains(env, "GIT_SSL_CAINFO=/etc/factory/ca.pem") {
		t.Fatalf("ca_file not passed to git: %s", env)
	}
	if env := strings.Join(gitLabEnvironment("gitlab.example.com", "token", ""), "\n"); strings.Contains(env, "GIT_SSL_CAINFO") {
		t.Fatalf("GIT_SSL_CAINFO set without ca_file: %s", env)
	}
}

func TestGitPushBranchToGitLabDoesNotFollowRedirects(t *testing.T) {
	other := newFakeGitLabGit(t)
	fake := newFakeGitLabGit(t)
	fake.mu.Lock()
	fake.redirect = other.server.URL
	fake.mu.Unlock()
	worktree, commit := gitLabPushWorktree(t)
	if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err == nil {
		t.Fatal("push followed a redirect")
	}
	if requests, auth := other.seen(); len(requests) != 0 || len(auth) != 0 {
		t.Fatalf("redirect target received %v with credentials %v", requests, auth)
	}
	if _, auth := fake.seen(); len(auth) != 0 {
		t.Fatalf("credentials sent to a redirecting server: %v", auth)
	}
}

func TestGitPushBranchToGitLabRefusesForeignRemotesAndRewrites(t *testing.T) {
	fake := newFakeGitLabGit(t)
	for name, setup := range map[string]func(worktree string){
		"other SSH project": func(w string) { runGit(t, w, "remote", "add", "origin", "git@127.0.0.1:group/other.git") },
		"other host": func(w string) {
			runGit(t, w, "remote", "add", "origin", "https://gitlab.evil.test/group/sub/project.git")
		},
		"other project": func(w string) { runGit(t, w, "remote", "add", "origin", fake.server.URL+"/group/other/project.git") },
		"http origin": func(w string) {
			runGit(t, w, "remote", "add", "origin", strings.Replace(fake.server.URL, "https://", "http://", 1)+"/group/sub/project.git")
		},
		"userinfo origin": func(w string) {
			runGit(t, w, "remote", "add", "origin", strings.Replace(fake.server.URL, "https://", "https://user@", 1)+"/group/sub/project.git")
		},
		"escaped origin": func(w string) { runGit(t, w, "remote", "add", "origin", fake.server.URL+"/group%2Fsub/project.git") },
		"two push URLs": func(w string) {
			runGit(t, w, "remote", "add", "origin", fake.server.URL+"/group/sub/project.git")
			runGit(t, w, "remote", "set-url", "--add", "--push", "origin", fake.server.URL+"/group/sub/project.git")
			runGit(t, w, "remote", "set-url", "--add", "--push", "origin", "https://gitlab.evil.test/group/sub/project.git")
		},
		"insteadOf": func(w string) { runGit(t, w, "config", "url.https://gitlab.evil.test/.insteadOf", fake.server.URL+"/") },
		"pushInsteadOf": func(w string) {
			runGit(t, w, "config", "url.https://gitlab.evil.test/.pushInsteadOf", fake.server.URL+"/")
		},
	} {
		t.Run(name, func(t *testing.T) {
			worktree, commit := gitLabPushWorktree(t)
			setup(worktree)
			if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err == nil {
				t.Fatal("push accepted")
			}
		})
	}
	if requests, _ := fake.seen(); len(requests) != 0 {
		t.Fatalf("refused pushes reached the server: %v", requests)
	}
	worktree, commit := gitLabPushWorktree(t)
	runGit(t, worktree, "remote", "add", "origin", fake.server.URL+"/group/sub/project")
	if err := GitPushBranchToGitLab(context.Background(), fake.remote(fake.caFile), gitLabTestToken, gitLabTestProject, worktree, JobBranch(testJobID), commit); err != nil {
		t.Fatalf("matching origin refused: %v", err)
	}
	if remoteBranch(t, fake.bare) != commit {
		t.Fatal("matching origin was not pushed")
	}
}

func TestGitPushBranchToGitLabRejectsInvalidRequests(t *testing.T) {
	worktree, commit := gitLabPushWorktree(t)
	valid := GitLabRemote{BaseURL: "https://gitlab.example.com"}
	for name, call := range map[string]func() error{
		"http base": func() error {
			return GitPushBranchToGitLab(context.Background(), GitLabRemote{BaseURL: "http://gitlab.example.com"}, "t", gitLabTestProject, worktree, JobBranch(testJobID), commit)
		},
		"path base": func() error {
			return GitPushBranchToGitLab(context.Background(), GitLabRemote{BaseURL: "https://gitlab.example.com/gitlab"}, "t", gitLabTestProject, worktree, JobBranch(testJobID), commit)
		},
		"relative CA": func() error {
			return GitPushBranchToGitLab(context.Background(), GitLabRemote{BaseURL: valid.BaseURL, CAFile: "ca.pem"}, "t", gitLabTestProject, worktree, JobBranch(testJobID), commit)
		},
		"no token": func() error {
			return GitPushBranchToGitLab(context.Background(), valid, "", gitLabTestProject, worktree, JobBranch(testJobID), commit)
		},
		"bad project": func() error {
			return GitPushBranchToGitLab(context.Background(), valid, "t", "group/../x", worktree, JobBranch(testJobID), commit)
		},
		"other branch": func() error {
			return GitPushBranchToGitLab(context.Background(), valid, "t", gitLabTestProject, worktree, "main", commit)
		},
		"relative tree": func() error {
			return GitPushBranchToGitLab(context.Background(), valid, "t", gitLabTestProject, "worktree", JobBranch(testJobID), commit)
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// The GitLab helper answers only for HTTPS and the configured host, port included.
func TestGitLabCredentialHelperAnswersOnlyTheConfiguredHTTPSHost(t *testing.T) {
	const token = "gitlab-credential-test-token"
	cases := map[string]bool{
		"protocol=https\nhost=gitlab.example.com:8443\n\n":           true,
		"protocol=http\nhost=gitlab.example.com:8443\n\n":            false,
		"protocol=https\nhost=gitlab.example.com\n\n":                false,
		"protocol=https\nhost=gitlab.example.com:8443.evil.test\n\n": false,
		"protocol=https\nhost=github.com\n\n":                        false,
	}
	for input, answered := range cases {
		for _, host := range []string{"gitlab.example.com:8443", ""} {
			cmd := exec.Command("git", append(gitLabCredentialArgs(), "credential", "fill")...)
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
			cmd.Env = append(cmd.Env, gitLabEnvironment(host, token, "")...)
			cmd.Stdin = strings.NewReader(input)
			output, _ := cmd.CombinedOutput()
			got := strings.Contains(string(output), "password="+token)
			if want := answered && host != ""; got != want {
				t.Fatalf("host %q input %q: helper answered=%v, want %v", host, input, got, want)
			}
			if got && !strings.Contains(string(output), "username=oauth2") {
				t.Fatalf("helper did not use user oauth2: %s", output)
			}
		}
	}
	if args := strings.Join(gitLabCredentialArgs(), " "); !strings.Contains(args, "http.followRedirects=false") || !strings.Contains(args, "core.hooksPath=/dev/null") || strings.Contains(args, "gitlab.example.com") {
		t.Fatalf("credential arguments = %s", args)
	}
}

func TestMatchesGitLabRepository(t *testing.T) {
	const base = "https://gitlab.example.com:8443"
	for _, raw := range []string{base + "/group/sub/project.git", base + "/group/sub/project", "git@gitlab.example.com:group/sub/project.git"} {
		if !MatchesGitLabRepository(raw, base, gitLabTestProject) {
			t.Errorf("%q rejected", raw)
		}
	}
	for _, raw := range []string{"https://gitlab.example.com/group/sub/project.git", base + "/group/sub/project.git/", base + "/group/sub/project.git?x", base + "/group/sub/project.git#x", base + "/Group/sub/project.git", "https://token@gitlab.example.com:8443/group/sub/project.git", "git@gitlab.evil.test:group/sub/project.git", base + "/group/sub/../sub/project.git"} {
		if MatchesGitLabRepository(raw, base, gitLabTestProject) {
			t.Errorf("%q accepted", raw)
		}
	}
}
