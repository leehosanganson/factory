package pi

import (
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

func TestMalformedUsagePreservesAnswer(t *testing.T) {
	for _, fields := range []string{`"model":{},"usage":{"input":1}`, `"model":"actual","usage":{"input":false}`} {
		var log harness.UsageLog
		var reply, failure string
		read := events(nil, &log, func(text, reason string) { reply, failure = text, reason })
		read([]byte(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"answer"}],` + fields + `}}`))
		if reply != "answer\n" || failure != "" {
			t.Errorf("answer %q failure %q", reply, failure)
		}
		read([]byte(`{"type":"message_end","message":{"role":"assistant","stopReason":"error","errorMessage":"failed",` + fields + `}}`))
		if reply != "" || failure != "failed" {
			t.Errorf("answer %q failure %q", reply, failure)
		}
	}
}

func TestModelUsage(t *testing.T) {
	var log harness.UsageLog
	read := events(nil, &log, func(string, string) {})
	read([]byte(`{"type":"message_end","message":{"role":"assistant","model":"actual","usage":{"input":5,"cacheRead":0,"output":1}}}`))
	read([]byte(`{"type":"message_end","message":{"role":"toolResult","usage":{"input":99}}}`))
	read([]byte(`{"type":"message_end","message":{"role":"assistant","model":"actual","usage":{"input":7,"cacheRead":0,"output":2}}}`))
	got := log.Report()
	if got == nil || got.Model != "actual" || got.Input == nil || *got.Input != 12 || got.Cached == nil || *got.Cached != 0 || got.Output == nil || *got.Output != 3 {
		t.Fatalf("usage: %+v", got)
	}
}
