package restjobs

import (
	"os"
	"strings"
	"testing"
)

// The dashboard recognises a finished notebook job by this limitation text, so its copy must match.
func TestNotebookChecksSkippedMatchesDashboard(t *testing.T) {
	source, err := os.ReadFile("../../frontend/src/notebook-api.ts")
	if err != nil {
		t.Fatalf("read dashboard source: %v", err)
	}
	want := "export const notebookChecksSkippedLimitation = '" + LimitationNotebookChecksSkipped + "';"
	if !strings.Contains(string(source), want) {
		t.Fatalf("frontend/src/notebook-api.ts must declare %s", want)
	}
}
