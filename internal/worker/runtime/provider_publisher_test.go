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
