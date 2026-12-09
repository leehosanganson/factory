package restapi

import (
	"encoding/json"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

func TestOwnerRecordedProgressAllowlist(t *testing.T) {
	for _, stage := range []string{"requirements", "implement", "review", "document", "private/path"} {
		for _, state := range []string{"started", "completed", "failed", "secret transcript"} {
			t.Run(stage+"/"+state, func(t *testing.T) {
				source := &restjobs.ProgressSummary{Stage: stage, State: state}
				response := projectSubmitterDashboardJob(restjobs.Snapshot{Progress: source}, nil)
				encoded, err := json.Marshal(response)
				if err != nil {
					t.Fatal(err)
				}
				want := stage != "private/path" && state != "secret transcript"
				if strings.Contains(string(encoded), "recorded_progress") != want {
					t.Fatalf("projection=%s, want progress=%v", encoded, want)
				}
				if strings.Contains(string(encoded), "private/path") || strings.Contains(string(encoded), "secret transcript") {
					t.Fatalf("unsafe projection: %s", encoded)
				}
			})
		}
	}
}
