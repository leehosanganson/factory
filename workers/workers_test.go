package workers

import "testing"

func TestAgentVersion(t *testing.T) {
	for _, test := range []struct{ agent, output, want string }{
		{"Claude Code", "2.1.358 (Claude Code)\n", "2.1.358"},
		{"Claude Code", "2.1.358\n", ""},
		{"Codex", "codex-cli 0.180.0\r\n", "0.180.0"},
		{"Codex", "0.180.0", ""},
		{"Gemini CLI", "0.73.0", "0.73.0"},
		{"OpenCode", "v1.19.6", "1.19.6"},
		{"OpenCode", "opencode v2.4.1\n", "2.4.1"},
		{"Pi", "1.13.0-beta.1", "1.13.0"},
		{"Pi", "connected to 10.20.30.40\n1.3.0\n", "1.3.0"},
		{"Codex", "proxy 10.20.30.40\ncodex-cli 0.1.2\n", "0.1.2"},
		{"Pi", "10.20.30.40", ""},
		{"Pi", "pi 1.3.0", ""},
		{"Pi", "1.3", ""},
		{"Pi", "1234567.1.2", ""},
		{"Pi", "1.3.0\n1.3.0", "1.3.0"},
		{"Pi", "9.9.9\n1.3.0", ""},
		{"Pi", "hello", ""},
	} {
		if got := AgentVersion(test.agent, test.output); got != test.want {
			t.Errorf("AgentVersion(%s, %q) = %q, want %q", test.agent, test.output, got, test.want)
		}
	}
}

func TestOlder(t *testing.T) {
	for _, test := range []struct {
		a, b string
		want bool
	}{
		{"1.9.0", "1.10.0", true}, {"1.10.0", "1.9.0", false}, {"1.3.0", "1.3.0", false},
		{"1.3", "1.3.0", false}, {"1.3", "1.3.1", true}, {"2.0.0", "1.99.99", false},
	} {
		if got := Older(test.a, test.b); got != test.want {
			t.Errorf("Older(%s, %s) = %v", test.a, test.b, got)
		}
	}
}
