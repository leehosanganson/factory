package restapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

// githubClaimStore is the remote Worker fake plus the publication-binding method
// the real store offers, so the handler can bind a project's policy.
type githubClaimStore struct {
	remoteWorkerStoreFake
	bound restjobs.RemotePublicationPolicy
}

func (s *githubClaimStore) BindRemotePublicationPolicy(_ restjobs.AttemptHandle, policy restjobs.RemotePublicationPolicy) (restjobs.RemotePublicationPolicy, error) {
	s.bound = policy
	return policy, nil
}

func projectClaimFor(repository string) restjobs.AttemptClaim {
	return restjobs.AttemptClaim{
		Job:     restjobs.Snapshot{ID: remoteTestJobID, Request: restjobs.Request{Repository: repository, Task: "inspect"}},
		Attempt: restjobs.AttemptHandle{JobID: remoteTestJobID, Generation: 1, OwnerToken: remoteTestToken, WorkerID: "worker-1", BootID: "boot-1"},
	}
}

func claimBody(projects bool) string {
	return fmt.Sprintf(`{"claim_id":"claim-1","worker_id":"worker-1","boot_id":"boot-1","repositories":["widget"],"github_projects":%t}`, projects)
}

func TestGitHubProjectClaimCarriesTokenIdentityAndBoundPolicy(t *testing.T) {
	fake := newFakeGitHub(t)
	store := &githubClaimStore{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: projectClaimFor("gadgets")}}
	h := newGitHubTestHandlerWith(t, fake.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	_, _, _, projects := h.github.snapshot()
	response := remoteRequest(h, "/v1/worker/claims", claimBody(true), remoteTestSecret)
	if response.Code != http.StatusOK {
		t.Fatalf("project claim: %d %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, want := range []string{`"github_project"`, `"alias":"gadgets"`, `"token":"` + githubTestToken + `"`, `"commit_name":"Octo User"`, `"commit_email":"4242+octo-user@users.noreply.github.com"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("project claim lacks %s: %s", want, body)
		}
	}
	if want := (restjobs.RemotePublicationPolicy{Provider: "github", Repository: "octo/gadgets", BaseBranch: projects[0].BaseBranch}); store.bound != want {
		t.Fatalf("bound policy = %+v, want %+v", store.bound, want)
	}
}

func TestWorkerWithoutProjectCapabilityIsNeverOfferedProjects(t *testing.T) {
	fake := newFakeGitHub(t)
	store := &githubClaimStore{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: projectClaimFor("widget")}}
	h := newGitHubTestHandlerWith(t, fake.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	response := remoteRequest(h, "/v1/worker/claims", claimBody(false), remoteTestSecret)
	if response.Code != http.StatusOK {
		t.Fatalf("static claim: %d %s", response.Code, response.Body.String())
	}
	if slices.Contains(store.claimRepositories, "gadgets") {
		t.Fatalf("Worker without github_projects was offered a project: %v", store.claimRepositories)
	}
	if strings.Contains(response.Body.String(), githubTestToken) || strings.Contains(response.Body.String(), `"github_project"`) {
		t.Fatalf("static claim carried project secrets: %s", response.Body.String())
	}
}

func TestDisconnectOrRemovalStopsProjectClaimsAndHandsOutNoToken(t *testing.T) {
	for name, revoke := range map[string]func(h *Handler) *httptest.ResponseRecorder{
		"disconnect": func(h *Handler) *httptest.ResponseRecorder {
			return githubCall(h, http.MethodDelete, "/v1/github", "")
		},
		"removal": func(h *Handler) *httptest.ResponseRecorder {
			return githubCall(h, http.MethodDelete, "/v1/github/projects/gadgets", "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeGitHub(t)
			store := &githubClaimStore{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: projectClaimFor("gadgets")}}
			h := newGitHubTestHandlerWith(t, fake.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
			connectGitHub(t, h, githubTestToken)
			if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
				t.Fatalf("add: %d %s", response.Code, response.Body.String())
			}
			if response := revoke(h); response.Code != http.StatusOK {
				t.Fatalf("revoke: %d %s", response.Code, response.Body.String())
			}
			response := remoteRequest(h, "/v1/worker/claims", claimBody(true), remoteTestSecret)
			if slices.Contains(store.claimRepositories, "gadgets") {
				t.Fatalf("revoked project offered to Worker: %v", store.claimRepositories)
			}
			if response.Code == http.StatusOK || strings.Contains(response.Body.String(), githubTestToken) {
				t.Fatalf("revoked project handed out a claim or token: %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestStaticClaimsNeverCarryProjectSecrets(t *testing.T) {
	fake := newFakeGitHub(t)
	store := &githubClaimStore{remoteWorkerStoreFake: remoteWorkerStoreFake{claim: projectClaimFor("widget")}}
	h := newGitHubTestHandlerWith(t, fake.URL, &RemoteWorkerAPIConfig{Secret: []byte(remoteTestSecret), Store: store}, true)
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	response := remoteRequest(h, "/v1/worker/claims", claimBody(true), remoteTestSecret)
	if response.Code != http.StatusOK {
		t.Fatalf("static claim: %d %s", response.Code, response.Body.String())
	}
	var decoded map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if _, ok := decoded["github_project"]; ok || strings.Contains(response.Body.String(), githubTestToken) {
		t.Fatalf("static claim leaked project data: %s", response.Body.String())
	}
}

func TestDisconnectAndRemovalCancelQueuedProjectJobsOnly(t *testing.T) {
	for name, revoke := range map[string]func(h *Handler) *httptest.ResponseRecorder{
		"disconnect": func(h *Handler) *httptest.ResponseRecorder {
			return githubCall(h, http.MethodDelete, "/v1/github", "")
		},
		"removal": func(h *Handler) *httptest.ResponseRecorder {
			return githubCall(h, http.MethodDelete, "/v1/github/projects/gadgets", "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeGitHub(t)
			h := newGitHubTestHandler(t, fake.URL)
			connectGitHub(t, h, githubTestToken)
			if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
				t.Fatalf("add: %d %s", response.Code, response.Body.String())
			}
			submit := func(repository, key string) string {
				response := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodPost, "/v1/jobs", strings.NewReader(fmt.Sprintf(`{"repository":%q,"task":"make a change"}`, repository)))
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Idempotency-Key", key)
				h.ServeAsDashboardOperator(response, request)
				if response.Code != http.StatusAccepted {
					t.Fatalf("submit %s: %d %s", repository, response.Code, response.Body.String())
				}
				var created struct {
					Job struct {
						ID string `json:"id"`
					} `json:"job"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil || created.Job.ID == "" {
					t.Fatalf("submit response: %s", response.Body.String())
				}
				return created.Job.ID
			}
			projectJob := submit("gadgets", "key-project-"+name)
			staticJob := submit("widget", "key-static-"+name)
			if response := revoke(h); response.Code != http.StatusOK {
				t.Fatalf("revoke: %d %s", response.Code, response.Body.String())
			}
			job, err := h.manager.Get(projectJob)
			if err != nil || job.Status != restjobs.StatusCanceled {
				t.Fatalf("queued project job status = %v, %v; want canceled", job.Status, err)
			}
			static, err := h.manager.Get(staticJob)
			if err != nil || static.Status != restjobs.StatusQueued {
				t.Fatalf("static job status = %v, %v; want queued", static.Status, err)
			}
		})
	}
}

func TestProjectDuplicateDetectionIsCaseInsensitive(t *testing.T) {
	fake := newFakeGitHub(t)
	h := newGitHubTestHandler(t, fake.URL)
	connectGitHub(t, h, githubTestToken)
	if response := addGitHubProject(h, "octo/gadgets"); response.Code != http.StatusCreated {
		t.Fatalf("add: %d %s", response.Code, response.Body.String())
	}
	if response := addGitHubProject(h, "Octo/Gadgets"); response.Code != http.StatusConflict {
		t.Fatalf("case-variant duplicate: %d %s", response.Code, response.Body.String())
	}
}
