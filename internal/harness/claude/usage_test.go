package claude

import (
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

func TestModelUsage(t *testing.T) {
	var log harness.UsageLog
	var answer string
	read := events(nil, &log, func(s string) { answer = s })
	read([]byte(`{"type":"assistant","message":{"usage":{"input_tokens":99}}}`))
	read([]byte(`{"type":"result","result":"ok","modelUsage":{"actual":{}},"usage":{"input_tokens":12,"cache_read_input_tokens":0,"output_tokens":3}}`))
	if answer != "ok" {
		t.Fatal(answer)
	}
	got := log.Report()
	if got == nil || got.Model != "actual" || got.Input == nil || *got.Input != 12 || got.Cached == nil || *got.Cached != 0 || got.Output == nil || *got.Output != 3 {
		t.Fatalf("usage: %+v", got)
	}
}
