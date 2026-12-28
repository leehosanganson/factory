package runtime

import (
	"context"
	"encoding/json"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restprovider "github.com/leehosanganson/factory/internal/provider"
	"strings"
	"testing"
)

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
