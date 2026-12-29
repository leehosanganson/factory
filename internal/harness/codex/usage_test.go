package codex

import (
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

func TestIncompleteUsage(t *testing.T) {
	for _, counts := range []string{`"input_tokens":17`, `"input_tokens":1,"cached_input_tokens":2`} {
		var log harness.UsageLog
		recordUsage(&log, []byte(`{"type":"turn.completed","usage":{"output_tokens":3,`+counts+`}}`))
		if got := log.Report(); got == nil || got.Input != nil || got.Cached != nil || got.Output == nil || *got.Output != 3 {
			t.Errorf("%s: %+v", counts, got)
		}
	}
}

func TestModelUsage(t *testing.T) {
	var log harness.UsageLog
	recordUsage(&log, []byte(`{"type":"turn.completed","model":"actual","usage":{"input_tokens":17,"cached_input_tokens":5,"output_tokens":3}}`))
	got := log.Report()
	if got == nil || got.Model != "actual" || got.Input == nil || *got.Input != 12 || got.Cached == nil || *got.Cached != 5 || got.Output == nil || *got.Output != 3 {
		t.Fatalf("usage: %+v", got)
	}
}
