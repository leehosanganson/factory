package restjobs

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidGitLabProjectPath(t *testing.T) {
	twenty := strings.TrimSuffix(strings.Repeat("g/", 20), "/")
	for _, path := range []string{"group/project", "group/sub/project", "Group_1/sub-team/my.project", twenty, "_group/project"} {
		if !ValidGitLabProjectPath(path) {
			t.Errorf("ValidGitLabProjectPath(%q) = false, want true", path)
		}
	}
	for _, path := range []string{"", "project", twenty + "/g", "group//project", "/group/project", "group/project/", "group/../project", "group/pro..ject", "group/project.git", "group/project.GIT", "group/sub.atom/project", "group/%2e%2e", "group/pro%20ject", "group/-project", "group/.project", "group/pro ject", "group\\project", strings.Repeat("a", 300) + "/project"} {
		if ValidGitLabProjectPath(path) {
			t.Errorf("ValidGitLabProjectPath(%q) = true, want false", path)
		}
	}
	if !ValidProviderRepository(ProviderGitLab, "group/sub/project") || ValidProviderRepository(ProviderGitHub, "group/sub/project") || ValidProviderRepository("bitbucket", "group/project") {
		t.Fatal("ValidProviderRepository is not backend-aware")
	}
}

func TestProviderOutcomeAcceptsOnlyCanonicalGitLabMergeRequestURL(t *testing.T) {
	valid := ProviderOutcome{Provider: ProviderGitLab, Repository: "group/sub/project", Number: 7, URL: "https://gitlab.example.com:8443/group/sub/project/-/merge_requests/7", Branch: "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", Commit: "abc1234", State: "open"}
	if err := validateProviderOutcome(valid); err != nil {
		t.Fatalf("valid GitLab outcome rejected: %v", err)
	}
	for name, mutate := range map[string]func(*ProviderOutcome){
		"http": func(o *ProviderOutcome) { o.URL = "http://gitlab.example.com/group/sub/project/-/merge_requests/7" },
		"userinfo": func(o *ProviderOutcome) {
			o.URL = "https://user@gitlab.example.com/group/sub/project/-/merge_requests/7"
		},
		"query":           func(o *ProviderOutcome) { o.URL = valid.URL + "?x=1" },
		"empty query":     func(o *ProviderOutcome) { o.URL = valid.URL + "?" },
		"fragment":        func(o *ProviderOutcome) { o.URL = valid.URL + "#top" },
		"other project":   func(o *ProviderOutcome) { o.URL = "https://gitlab.example.com/group/other/-/merge_requests/7" },
		"other number":    func(o *ProviderOutcome) { o.URL = "https://gitlab.example.com/group/sub/project/-/merge_requests/8" },
		"escaped path":    func(o *ProviderOutcome) { o.URL = "https://gitlab.example.com/group%2Fsub/project/-/merge_requests/7" },
		"pull path":       func(o *ProviderOutcome) { o.URL = "https://gitlab.example.com/group/sub/project/pull/7" },
		"no host":         func(o *ProviderOutcome) { o.URL = "https:///group/sub/project/-/merge_requests/7" },
		"github provider": func(o *ProviderOutcome) { o.Provider = ProviderGitHub },
		"unknown":         func(o *ProviderOutcome) { o.Provider = "bitbucket" },
		"state opened":    func(o *ProviderOutcome) { o.State = "opened" },
		"bad path": func(o *ProviderOutcome) {
			o.Repository, o.URL = "group/project.git", "https://gitlab.example.com/group/project.git/-/merge_requests/7"
		},
	} {
		outcome := valid
		mutate(&outcome)
		if err := validateProviderOutcome(outcome); err == nil {
			t.Errorf("%s: invalid GitLab outcome accepted: %+v", name, outcome)
		}
	}
	github := ProviderOutcome{Provider: ProviderGitHub, Repository: "acme/widget", Number: 5, URL: "https://github.com/acme/widget/pull/5", Branch: "factory/job/2c9131bb-2cde-4c9d-aaf3-bcc675e482bb", Commit: "abc1234", State: "open"}
	if err := validateProviderOutcome(github); err != nil {
		t.Fatalf("GitHub outcome rejected: %v", err)
	}
	github.URL = "https://github.com/acme/widget/-/merge_requests/5"
	if err := validateProviderOutcome(github); err == nil {
		t.Fatal("GitHub outcome with a GitLab URL accepted")
	}
}

func TestRemotePublicationPolicyAcceptsGitLabProjectPaths(t *testing.T) {
	for _, policy := range []RemotePublicationPolicy{{}, {Provider: ProviderGitHub, Repository: "acme/widget", BaseBranch: "main"}, {Provider: ProviderGitLab, BaseURL: "https://gitlab.com", Repository: "group/sub/project", BaseBranch: "main"}} {
		if !policy.valid() {
			t.Errorf("policy %+v rejected", policy)
		}
	}
	for _, policy := range []RemotePublicationPolicy{{Provider: ProviderGitHub, Repository: "group/sub/project", BaseBranch: "main"}, {Provider: ProviderGitLab, BaseURL: "https://gitlab.com", Repository: "group/project.git", BaseBranch: "main"}, {Provider: "bitbucket", Repository: "group/project", BaseBranch: "main"}} {
		if policy.valid() {
			t.Errorf("policy %+v accepted", policy)
		}
	}
}

func TestRemotePublicationPolicyBindsGitLabServer(t *testing.T) {
	policy := RemotePublicationPolicy{Provider: ProviderGitLab, BaseURL: "https://one.example:8443", Repository: "group/project", BaseBranch: "main"}
	outcome := ProviderOutcome{Provider: policy.Provider, Repository: policy.Repository, Number: 7, URL: policy.BaseURL + "/group/project/-/merge_requests/7"}
	if !policy.valid() || !policy.matchesOutcome(outcome) {
		t.Fatal("matching GitLab server refused")
	}
	for _, origin := range []string{"https://two.example:8443", "https://one.example"} {
		outcome.URL = origin + "/group/project/-/merge_requests/7"
		if policy.matchesOutcome(outcome) {
			t.Errorf("accepted outcome from %s", origin)
		}
	}
	for _, origin := range []string{"", "http://one.example", "https://one.example/path"} {
		policy.BaseURL = origin
		if policy.valid() {
			t.Errorf("accepted origin %q", origin)
		}
	}
}

func TestSQLiteStoresGitLabProviderAttemptAndOutcome(t *testing.T) {
	store, err := OpenSQLiteStore(filepath.Join(privateSQLiteDir(t), "gitlab-provider.db"), testConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	job, _, err := store.Admit("gitlab-provider", Request{Repository: "widget", Task: "task"})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimNextAttempt()
	if err != nil {
		t.Fatal(err)
	}
	attempt := ProviderAttempt{Generation: claim.Attempt.Generation, Provider: ProviderGitLab, Repository: "group/sub/project", Branch: "factory/job/" + job.ID, Commit: "abc1234"}
	if err := store.RecordProviderAttemptForAttempt(claim.Attempt, attempt); err != nil {
		t.Fatalf("record GitLab provider attempt: %v", err)
	}
	outcome := ProviderOutcome{Provider: ProviderGitLab, Repository: "group/sub/project", Number: 3, URL: "https://gitlab.example.com/group/sub/project/-/merge_requests/3", Branch: attempt.Branch, Commit: attempt.Commit, State: "open"}
	if err := store.RecordProviderOutcomeForAttempt(claim.Attempt, outcome); err != nil {
		t.Fatalf("record GitLab provider outcome: %v", err)
	}
	if err := store.FinishAttempt(claim.Attempt, StatusSucceeded); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(job.ID)
	if err != nil || got.Provider == nil || !got.Provider.Equal(outcome) {
		t.Fatalf("stored GitLab outcome = %+v, %v", got.Provider, err)
	}
	bad := outcome
	bad.URL = "https://gitlab.example.com/group/sub/project/pull/3"
	if !errors.Is(validateProviderOutcome(bad), ErrInvalidInput) {
		t.Fatal("pull-request style GitLab URL accepted")
	}
}
