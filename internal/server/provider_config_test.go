package restserver

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const gitLabServerConfig = `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["{system_prompt}","{task}"]},"api_key_file":"/run/key","provider":%s}`

func TestLoadConfigAcceptsGitLabProvider(t *testing.T) {
	for document, wantBaseURL := range map[string]string{
		`{"backend":"gitlab","token_file":"/run/secrets/gitlab","base_branch":"main","repositories":{"widget":"group/sub/project"}}`:                                                                            DefaultGitLabBaseURL,
		`{"backend":"gitlab","token_file":"/run/secrets/gitlab","base_url":"https://gitlab.example.com","ca_file":"/etc/factory/gitlab-ca.pem","base_branch":"main","repositories":{"widget":"group/project"}}`: "https://gitlab.example.com",
		`{"backend":"gitlab","token_file":"/run/secrets/gitlab","base_url":"https://gitlab.example.com:8443/","base_branch":"main","repositories":{"widget":"a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/r/s/t"}}`:        "https://gitlab.example.com:8443",
	} {
		config, err := LoadConfig(writeConfig(t, fmt.Sprintf(gitLabServerConfig, document)))
		if err != nil {
			t.Errorf("LoadConfig(%s) error = %v", document, err)
			continue
		}
		if config.Provider.Backend != ProviderBackendGitLab || config.Provider.GitLabBaseURL() != wantBaseURL {
			t.Errorf("LoadConfig(%s) provider = %+v, base %q", document, config.Provider, config.Provider.GitLabBaseURL())
		}
	}
}

func TestLoadConfigRejectsInvalidGitLabProvider(t *testing.T) {
	const valid = `"backend":"gitlab","token_file":"/run/secrets/gitlab","base_branch":"main"`
	twentyOne := strings.TrimSuffix(strings.Repeat("g/", 21), "/")
	for name, document := range map[string]string{
		"http base URL":        `{` + valid + `,"base_url":"http://gitlab.example.com","repositories":{"widget":"group/project"}}`,
		"userinfo base URL":    `{` + valid + `,"base_url":"https://user:pass@gitlab.example.com","repositories":{"widget":"group/project"}}`,
		"query base URL":       `{` + valid + `,"base_url":"https://gitlab.example.com?x=1","repositories":{"widget":"group/project"}}`,
		"fragment base URL":    `{` + valid + `,"base_url":"https://gitlab.example.com#x","repositories":{"widget":"group/project"}}`,
		"path base URL":        `{` + valid + `,"base_url":"https://example.com/gitlab","repositories":{"widget":"group/project"}}`,
		"no host base URL":     `{` + valid + `,"base_url":"https://","repositories":{"widget":"group/project"}}`,
		"relative CA file":     `{` + valid + `,"ca_file":"gitlab-ca.pem","repositories":{"widget":"group/project"}}`,
		"one segment":          `{` + valid + `,"repositories":{"widget":"project"}}`,
		"too many segments":    `{` + valid + `,"repositories":{"widget":"` + twentyOne + `"}}`,
		".git ending":          `{` + valid + `,"repositories":{"widget":"group/project.git"}}`,
		".atom ending":         `{` + valid + `,"repositories":{"widget":"group/project.atom"}}`,
		"dot dot":              `{` + valid + `,"repositories":{"widget":"group/../project"}}`,
		"percent":              `{` + valid + `,"repositories":{"widget":"group/sub%2Fproject"}}`,
		"alias mismatch":       `{` + valid + `,"repositories":{"other":"group/project"}}`,
		"relative token":       `{"backend":"gitlab","token_file":"token","base_branch":"main","repositories":{"widget":"group/project"}}`,
		"GitHub with base URL": `{"backend":"github","token_file":"/run/token","base_url":"https://gitlab.example.com","base_branch":"main","repositories":{"widget":"acme/widget"}}`,
		"GitHub with CA file":  `{"backend":"github","token_file":"/run/token","ca_file":"/etc/ca.pem","base_branch":"main","repositories":{"widget":"acme/widget"}}`,
		"GitHub nested path":   `{"backend":"github","token_file":"/run/token","base_branch":"main","repositories":{"widget":"group/sub/project"}}`,
		"no backend base URL":  `{"base_url":"https://gitlab.example.com"}`,
		"no backend CA file":   `{"ca_file":"/etc/ca.pem"}`,
		"unknown backend":      `{"backend":"bitbucket","token_file":"/run/token","base_branch":"main","repositories":{"widget":"group/project"}}`,
		"unknown field":        `{` + valid + `,"insecure_skip_verify":true,"repositories":{"widget":"group/project"}}`,
	} {
		if _, err := LoadConfig(writeConfig(t, fmt.Sprintf(gitLabServerConfig, document))); err == nil {
			t.Errorf("%s: LoadConfig accepted %s", name, document)
		}
	}
}

func TestRemoteWorkerConfigValidatesGitLabProvider(t *testing.T) {
	const config = `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/worker-secret","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{"adapter":"pi","executable":"/usr/bin/pi","repositories":["widget"]}},"limits":{"job_timeout":"1m","harness_output_bytes":4096},"commit_name":"Human Operator","commit_email":"human@example.test","provider":%s}`
	for document, valid := range map[string]bool{
		`{"backend":"gitlab","token_file":"/run/gitlab-token","base_branch":"main","repositories":{"widget":"group/sub/project"}}`:                                                                 true,
		`{"backend":"gitlab","token_file":"/run/gitlab-token","base_url":"https://gitlab.example.com","ca_file":"/etc/ca.pem","base_branch":"main","repositories":{"widget":"group/sub/project"}}`: true,
		`{"backend":"gitlab","token_file":"/run/gitlab-token","base_url":"http://gitlab.example.com","base_branch":"main","repositories":{"widget":"group/sub/project"}}`:                          false,
		`{"backend":"gitlab","token_file":"/run/gitlab-token","base_url":"https://gitlab.example.com/gitlab","base_branch":"main","repositories":{"widget":"group/sub/project"}}`:                  false,
		`{"backend":"gitlab","token_file":"/run/gitlab-token","base_url":"https://u@gitlab.example.com","base_branch":"main","repositories":{"widget":"group/sub/project"}}`:                       false,
		`{"backend":"gitlab","token_file":"/run/gitlab-token","ca_file":"ca.pem","base_branch":"main","repositories":{"widget":"group/sub/project"}}`:                                              false,
		`{"backend":"gitlab","token_file":"/run/gitlab-token","base_branch":"main","repositories":{"widget":"group/project.git"}}`:                                                                 false,
		`{"backend":"gitlab","token_file":"/run/gitlab-token","base_branch":"main","repositories":{"other":"group/project"}}`:                                                                      false,
		`{"backend":"github","token_file":"/run/github-token","base_url":"https://gitlab.example.com","base_branch":"main","repositories":{"widget":"acme/widget"}}`:                               false,
		`{"backend":"github","token_file":"/run/github-token","ca_file":"/etc/ca.pem","base_branch":"main","repositories":{"widget":"acme/widget"}}`:                                               false,
		`{"base_url":"https://gitlab.example.com"}`: false,
	} {
		path := filepath.Join(t.TempDir(), "worker.json")
		if err := os.WriteFile(path, fmt.Appendf(nil, config, document), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadRemoteWorkerConfig(path)
		if (err == nil) != valid {
			t.Errorf("LoadRemoteWorkerConfig(%s) error=%v, want valid=%v", document, err, valid)
		}
		if err == nil && loaded.Provider.Backend != ProviderBackendGitLab {
			t.Errorf("LoadRemoteWorkerConfig(%s) provider = %+v", document, loaded.Provider)
		}
	}
}

func testCAFile(t *testing.T, mode os.FileMode) string {
	t.Helper()
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadProviderCARequiresPrivatePEMFile(t *testing.T) {
	if pool, err := LoadProviderCA(testCAFile(t, 0o644)); err != nil || pool == nil {
		t.Fatalf("LoadProviderCA(valid) = (%v, %v)", pool, err)
	}
	dir := t.TempDir()
	notPEM := filepath.Join(dir, "not-pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.pem")
	if err := os.Symlink(testCAFile(t, 0o600), link); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(dir, "large.pem")
	if err := os.WriteFile(large, make([]byte, providerCAFileLimit+1), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"relative":        "ca.pem",
		"missing":         filepath.Join(dir, "missing.pem"),
		"directory":       dir,
		"not PEM":         notPEM,
		"symlink":         link,
		"world-writable":  testCAFile(t, 0o666),
		"group-writable":  testCAFile(t, 0o620),
		"over size limit": large,
	} {
		if _, err := LoadProviderCA(path); err == nil {
			t.Errorf("LoadProviderCA(%s) accepted", name)
		} else if strings.Contains(err.Error(), dir) {
			t.Errorf("LoadProviderCA(%s) error leaked the path: %v", name, err)
		}
	}
}

func TestCheckLocalPrerequisitesChecksGitLabTokenAndCAFile(t *testing.T) {
	root := t.TempDir()
	config := validConfig()
	config.Repositories = map[string]string{"widget": root}
	insecureToken := filepath.Join(root, "private-gitlab-token")
	if err := os.WriteFile(insecureToken, []byte("glpat-token"), 0o644); err != nil {
		t.Fatal(err)
	}
	// WriteFile applies the umask; set the mode explicitly so the test does not depend on it.
	if err := os.Chmod(insecureToken, 0o644); err != nil {
		t.Fatal(err)
	}
	badCA := filepath.Join(root, "private-gitlab-ca.pem")
	if err := os.WriteFile(badCA, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	config.Provider = ProviderConfig{Backend: ProviderBackendGitLab, TokenFile: insecureToken, CAFile: badCA, BaseBranch: "main", Repositories: map[string]string{"widget": "group/project"}}
	joined := strings.Join(CheckLocalPrerequisites(config), "\n")
	for _, want := range []string{"provider.token_file: unavailable or invalid", "provider.ca_file: unavailable or invalid"} {
		if !strings.Contains(joined, want) {
			t.Errorf("preflight omitted %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, root) || strings.Contains(joined, "glpat-token") {
		t.Fatalf("preflight leaked a path or token: %s", joined)
	}
	if err := os.Chmod(insecureToken, 0o600); err != nil {
		t.Fatal(err)
	}
	config.Provider.CAFile = testCAFile(t, 0o600)
	joined = strings.Join(CheckLocalPrerequisites(config), "\n")
	if strings.Contains(joined, "provider.") {
		t.Fatalf("preflight rejected a valid GitLab token and CA file: %s", joined)
	}
}
