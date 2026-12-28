package runtime

import (
	"context"
	"encoding/json"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	restserver "github.com/leehosanganson/factory/internal/server"
	"net/http"
	"strings"
	"testing"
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
	if _, absent := runDelivery(t.Context(), p, d, "worktree"); !absent || p.calls != 0 {
		t.Fatal("check wrote or missed absence")
	}
	d.Check = false
	runDelivery(t.Context(), p, d, "worktree")
	if p.calls != 1 || p.last.Commit != d.Commit || !strings.Contains(p.last.Summary, "My explanation") || p.last.Title != "My change" {
		t.Fatal(p.last)
	}
}
