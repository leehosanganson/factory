package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestDeliveryPollBeforeNextClaim(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var paths []string
	client := &remoteWorkerClient{secret: folderTestSecret, baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/v1/worker/claims" {
			cancel()
		}
		w.WriteHeader(204)
	})}}}
	client.delivery.Store(true)
	_ = runRemoteWorkerSlot(ctx, ctx, restserver.RemoteWorkerConfig{}, client)
	if strings.Join(paths, ",") != "/v1/worker/delivery,/v1/worker/claims" {
		t.Fatal(paths)
	}
}

func TestDeliveryAcknowledgementExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const id = "12345678-1234-4234-8234-123456789abc"
		policy := restserver.ProviderConfig{Backend: "github", Repositories: map[string]string{"widget": "acme/widget"}, BaseBranch: "main"}
		d := restjobs.DeliveryTask{OwnerToken: strings.Repeat("a", 64), JobID: id, Check: true, Policy: policy.RemotePublicationPolicy("widget")}
		d.Text, _ = json.Marshal(restprovider.Change{JobID: id})
		calls := 0
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if calls == 1 {
				_ = json.NewEncoder(w).Encode(map[string]any{"task": d, "alias": "widget", "thread_id": id})
				return
			}
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		client := &remoteWorkerClient{secret: folderTestSecret, baseURL: "http://controller.test", client: &http.Client{Transport: handlerTransport{h}}, publisher: new(lookupPublisher), publicationConfig: policy}
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		start := time.Now()
		client.takeDelivery(ctx, restserver.RemoteWorkerConfig{})
		if calls < 3 || time.Since(start) != 2*time.Minute {
			t.Fatalf("%d calls in %v", calls, time.Since(start))
		}
	})
}

type lookupPublisher struct{ remotePublisherFake }

func (p *lookupPublisher) Reconcile(_ context.Context, r restprovider.PublishRequest) (restprovider.Outcome, error) {
	p.last = r
	return restprovider.Outcome{}, restprovider.ErrPublicationAbsent
}
func TestDeliveryWorker(t *testing.T) {
	p := new(lookupPublisher)
	d := restjobs.DeliveryTask{JobID: "12345678-1234-4234-8234-123456789abc", Commit: strings.Repeat("a", 40), Policy: restjobs.RemotePublicationPolicy{Provider: "github", Repository: "acme/widget", BaseBranch: "main"}}
	c := restprovider.Change{JobID: d.JobID}
	c.SetPullRequest("# My change\n\nMy explanation")
	d.Text, _ = json.Marshal(c)
	d.Check = true
	if _, absent, reason := runDelivery(t.Context(), p, d, "worktree"); !absent || reason != "" || p.calls != 0 {
		t.Fatal("check wrote or missed absence")
	}
	d.Text = json.RawMessage(`{"digest":"missing"}`)
	p.last = restprovider.PublishRequest{}
	if _, absent, reason := runDelivery(t.Context(), p, d, "worktree"); !absent || reason != "" || p.calls != 0 || p.last.Commit != d.Commit || p.last.JobID != d.JobID || p.last.Title == "" {
		t.Error("did not check by identity without a description")
	}
	d.Text, _ = json.Marshal(c)
	d.Check = false
	if _, absent, denied := runDelivery(t.Context(), &remotePublisherFake{err: restprovider.ErrWorkflowPermission}, d, "worktree"); !absent || denied != restjobs.FailureWorkflowPermission {
		t.Fatal("retry lost workflow refusal")
	}
	runDelivery(t.Context(), p, d, "worktree")
	if p.calls != 1 || p.last.Commit != d.Commit || !strings.Contains(p.last.Summary, "My explanation") || p.last.Title != "My change" {
		t.Fatal(p.last)
	}
}
