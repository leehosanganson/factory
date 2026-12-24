package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestNewProviderPublisherBuildsTheConfiguredBackend(t *testing.T) {
	if publisher, err := newProviderPublisher(restserver.ProviderConfig{}); publisher != nil || err != nil {
		t.Fatalf("no backend = (%v, %v), want no publisher", publisher, err)
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(runtimeGitLabToken), 0o600); err != nil {
		t.Fatal(err)
	}
	github, err := newProviderPublisher(restserver.ProviderConfig{Backend: "github", TokenFile: tokenFile})
	if _, ok := github.(*restprovider.GitHubPublisher); err != nil || !ok {
		t.Fatalf("github backend = (%T, %v)", github, err)
	}
	fake := newRuntimeFakeGitLab(t)
	gitlab, err := newProviderPublisher(restserver.ProviderConfig{Backend: "gitlab", TokenFile: tokenFile, BaseURL: fake.server.URL + "/", CAFile: fake.caFile})
	if _, ok := gitlab.(*restprovider.GitLabPublisher); err != nil || !ok {
		t.Fatalf("gitlab backend = (%T, %v)", gitlab, err)
	}
	if err := gitlab.Ping(context.Background()); err != nil {
		t.Fatalf("GitLab publisher with ca_file Ping() = %v", err)
	}
	untrusted, err := newProviderPublisher(restserver.ProviderConfig{Backend: "gitlab", TokenFile: tokenFile, BaseURL: fake.server.URL})
	if err != nil || untrusted.Ping(context.Background()) == nil {
		t.Fatalf("GitLab publisher without ca_file trusted a private CA: %v", err)
	}
	notPEM := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, config := range map[string]restserver.ProviderConfig{
		"missing token": {Backend: "gitlab", TokenFile: filepath.Join(t.TempDir(), "missing")},
		"bad CA file":   {Backend: "gitlab", TokenFile: tokenFile, CAFile: notPEM},
		"missing CA":    {Backend: "gitlab", TokenFile: tokenFile, CAFile: filepath.Join(t.TempDir(), "missing.pem")},
		"unknown":       {Backend: "bitbucket", TokenFile: tokenFile},
	} {
		if publisher, err := newProviderPublisher(config); err == nil || publisher != nil {
			t.Errorf("%s: newProviderPublisher() = (%v, %v)", name, publisher, err)
		} else if strings.Contains(err.Error(), runtimeGitLabToken) {
			t.Errorf("%s: error leaked the token", name)
		}
	}
	if !strings.Contains(providerUnavailable("gitlab").Error(), "GitLab") || !strings.Contains(providerUnavailable("github").Error(), "GitHub") {
		t.Fatal("provider startup error does not name the backend")
	}
}

func TestConnectedGitHubProjectsAreOffWithGitLabBackend(t *testing.T) {
	config := restserver.Config{}
	config.WebUI.SetupDirectory = "/var/lib/factory/setup"
	if got := connectedGitHubFile(config, "/var/lib/factory/setup/model-keys.json", "projects.json"); got != "/var/lib/factory/setup/projects.json" {
		t.Fatalf("connected projects without a provider = %q", got)
	}
	config.Provider.Backend = "github"
	if got := connectedGitHubFile(config, "/var/lib/factory/setup/model-keys.json", "projects.json"); got == "" {
		t.Fatal("connected projects off with GitHub backend")
	}
	if got := connectedGitHubFile(config, "", "projects.json"); got != "" {
		t.Fatalf("connected projects without model keys = %q", got)
	}
	config.Provider.Backend = "gitlab"
	if got := connectedGitHubFile(config, "/var/lib/factory/setup/model-keys.json", "github-token.json"); got != "" {
		t.Fatalf("connected GitHub projects offered with GitLab backend: %q", got)
	}
}

type gitLabRemotePublisherFake struct{ calls int }

func (p *gitLabRemotePublisherFake) Ping(context.Context) error { return nil }
func (p *gitLabRemotePublisherFake) Publish(_ context.Context, request restprovider.PublishRequest) (restprovider.Outcome, error) {
	p.calls++
	return restprovider.Outcome{Provider: "gitlab", Repository: request.Repository, Branch: request.Branch, Commit: request.Commit, Number: 3, URL: "https://gitlab.example.com/" + request.Repository + "/-/merge_requests/3", State: "open"}, nil
}

func TestRemotePublicationAcceptsGitLabPolicyAndOutcome(t *testing.T) {
	publisher := &gitLabRemotePublisherFake{}
	policy := restjobs.RemotePublicationPolicy{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repository: "group/sub/project", BaseBranch: "main"}
	claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: "00000000-0000-4000-8000-000000000002"}}
	result, err := publishRemoteChanges(context.Background(), publisher, claim, "/worktree", strings.Repeat("a", 40), restprovider.Change{JobID: claim.Job.ID, Task: "add a widget"}, func(context.Context, string) error { return nil })
	if err != nil || result.Uncertain || result.Outcome == nil || result.Outcome.Provider != "gitlab" || result.Outcome.Repository != policy.Repository {
		t.Fatalf("GitLab remote publication = %+v %v", result, err)
	}
	github := &remotePublisherFake{}
	result, err = publishRemoteChanges(context.Background(), github, claim, "/worktree", strings.Repeat("a", 40), restprovider.Change{JobID: claim.Job.ID, Task: "add a widget"}, func(context.Context, string) error { return nil })
	if err == nil || result.Outcome != nil || !result.Uncertain {
		t.Fatalf("GitHub outcome accepted for a GitLab policy: %+v %v", result, err)
	}
}

func TestRemoteWorkerRefusesPolicyForAnotherProviderBackend(t *testing.T) {
	const jobID = "00000000-0000-4000-8000-000000000002"
	for _, tc := range []struct {
		policy restjobs.RemotePublicationPolicy
		valid  bool
	}{
		{restjobs.RemotePublicationPolicy{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repository: "group/sub/project", BaseBranch: "main"}, true},
		{restjobs.RemotePublicationPolicy{Provider: "gitlab", BaseURL: "https://other.example.com", Repository: "group/sub/project", BaseBranch: "main"}, false},
		{restjobs.RemotePublicationPolicy{Provider: "github", Repository: "group/sub/project", BaseBranch: "main"}, false},
		{restjobs.RemotePublicationPolicy{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repository: "group/other/project", BaseBranch: "main"}, false},
		{restjobs.RemotePublicationPolicy{Provider: "gitlab", BaseURL: "https://gitlab.example.com", Repository: "group/sub/project", BaseBranch: "develop"}, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			policy := tc.policy
			claim := remoteWorkerClaim{Publication: &policy, Job: remoteWorkerJob{ID: jobID}, Attempt: remoteWorkerAttempt{JobID: jobID, Generation: 1, OwnerToken: strings.Repeat("a", 64), WorkerID: "worker-a", BootID: "boot-a"}}
			claim.Job.Request.Repository, claim.Job.Request.Task = "widget", "add a widget"
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(claim); err != nil {
				t.Error(err)
			}
		}))
		client := &remoteWorkerClient{baseURL: server.URL, workerID: "worker-a", bootID: "boot-a", repositories: []string{"widget"}, client: server.Client(), secret: "test-secret", publisher: &gitLabRemotePublisherFake{}, publicationConfig: restserver.ProviderConfig{Backend: "gitlab", BaseURL: "https://gitlab.example.com/", BaseBranch: "main", Repositories: map[string]string{"widget": "group/sub/project"}}}
		claim, err := client.claim(context.Background(), "claim-a")
		server.Close()
		if (err == nil && claim != nil) != tc.valid {
			t.Errorf("policy %+v: claim=%v err=%v, want valid=%v", tc.policy, claim != nil, err, tc.valid)
		}
	}
}

func TestServerSecretsAreHidden(t *testing.T) {
	folder := t.TempDir()
	secretFile := func(name string) string {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte("made-up-"+name+"-0123456789abcdef0123456789"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	config := restserver.Config{
		APIKeyFile:      secretFile("api-key"),
		Provider:        restserver.ProviderConfig{Backend: restserver.ProviderBackendGitHub, TokenFile: secretFile("provider")},
		GitHubWebhook:   restserver.GitHubWebhookConfig{SecretFile: secretFile("webhook")},
		RemoteWorkerAPI: &restserver.RemoteWorkerAPIConfig{SecretFile: secretFile("worker")},
		WebUI: restserver.WebUIConfig{ModelKeySecretFile: secretFile("model-key"), SignInProviders: &restserver.SignInProvidersConfig{
			Google: &restserver.SignInProviderConfig{ClientSecretFile: secretFile("google")},
			GitHub: &restserver.SignInProviderConfig{ClientSecretFile: secretFile("github")},
		}},
	}
	redact := redactServerSecrets(config)
	for _, name := range []string{"api-key", "provider", "webhook", "worker", "model-key", "google", "github"} {
		if got := redact("made-up-" + name + "-0123456789abcdef0123456789 ok"); got != "[redacted] ok" {
			t.Errorf("%s: %q", name, got)
		}
	}
	for _, tc := range []struct{ name, dsn, text, want string }{
		{"password before the host", "postgres://factory:long-password@db/factory", "long-password for factory", "[redacted] for factory"},
		{"password as a parameter", "postgres://factory@db/factory?password=long-password", "long-password for factory", "[redacted] for factory"},
		{"escaped before the host", "postgres://factory:long%2Fpass+word@db/factory", "long/pass+word long%2Fpass+word", "[redacted] [redacted]"},
		{"escaped as a parameter", "postgres://factory@db/factory?password=long%2Fpass%2Bword", "long/pass+word long%2Fpass%2Bword", "[redacted] [redacted]"},
		{"a password that is a common word", "postgres://factory:factory@db/factory", "factory tests", "factory tests"},
		{"no password", "postgres://factory@db/factory", "factory tests", "factory tests"},
	} {
		if got := redactServerSecrets(restserver.Config{Persistence: restserver.PersistenceConfig{DSN: tc.dsn}})(tc.text); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
