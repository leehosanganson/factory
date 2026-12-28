package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/hostsandbox"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// severalClaudeAgents is a Worker whose agents all run one stand-in for Claude Code. It answers with the session it was
// asked to start or resume.
func severalClaudeAgents(t *testing.T) markerWorker {
	w := newMarkerWorker(t, "claude")
	executable := w.config.HarnessProfiles["agent"].Executable
	mustWrite(t, executable, `#!/bin/sh
while [ $# -gt 0 ]; do case "$1" in --session-id) said="start $2";; --resume) said="resume $2";; esac; shift; done
if [ -n "$CLAUDE_CONFIG_DIR" ] && [ "${said%% *}" = start ]; then
  mkdir -p "$CLAUDE_CONFIG_DIR/projects/p"; echo '{}' > "$CLAUDE_CONFIG_DIR/projects/p/${said#* }.jsonl"
fi
touch "$0.started" 2>/dev/null
sleep 0.4
printf '{"type":"result","result":"%s"}\n' "$said"
`, 0o700)
	w.config.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{}
	for _, name := range []string{"claude", "reviewer", "writer"} {
		w.config.HarnessProfiles[name] = restserver.RemoteHarnessConfig{Adapter: "claude", Executable: executable, Repositories: []string{"widget"}}
	}
	return w
}

var sessionReply = regexp.MustCompile(`^(start|resume) ([0-9a-f-]{36})$`)

// A ticket can go from one agent to another of the same program and back. The other agent starts its own conversation in
// the same files, and each agent later finds its own again.
func TestATicketMovesBetweenAgentsOfOneProgram(t *testing.T) {
	for _, confined := range []bool{false, true} {
		t.Run(fmt.Sprintf("confined=%t", confined), func(t *testing.T) {
			var host *hostsandbox.Sandbox
			if confined {
				host = requireHostSandbox(t, hostsandbox.Config{Home: t.TempDir()})
			}
			w := severalClaudeAgents(t)
			run := func(agent string, number int) (how, session string) {
				t.Helper()
				w.agent = agent
				reply := w.run(t, host, fmt.Sprintf("00000000-0000-4000-8000-0000000000%02d", number), "do work").finished.Evidence.Reply
				match := sessionReply.FindStringSubmatch(reply)
				if match == nil {
					t.Fatalf("%s answered %q", agent, reply)
				}
				return match[1], match[2]
			}
			how, first := run("claude", 41)
			if how != "start" {
				t.Fatalf("the first run was a %s", how)
			}
			w.thread = "00000000-0000-4000-8000-000000000041"
			how, second := run("reviewer", 42)
			if how != "start" || second == first {
				t.Fatalf("reviewer: %s %s after claude's %s, want a conversation of its own", how, second, first)
			}
			if how, session := run("claude", 43); how != "resume" || session != first {
				t.Fatalf("claude: %s %s, want its own %s again", how, session, first)
			}
			if how, session := run("reviewer", 44); how != "resume" || session != second {
				t.Fatalf("reviewer: %s %s, want its own %s again", how, session, second)
			}
		})
	}
}

// Two agents of one program can work at once, as with max_concurrent_jobs 2.
func TestAgentsOfOneProgramWorkAtOnceInFoldersOfTheirOwn(t *testing.T) {
	w := severalClaudeAgents(t)
	replies, started := make([]string, 2), w.config.HarnessProfiles["claude"].Executable+".started"
	var wait sync.WaitGroup
	for i, agent := range []string{"claude", "reviewer"} {
		mine, controller := w, &agentGitController{}
		mine.agent = agent
		if i > 0 {
			// Git can fail to make two worktrees of one checkout in the same moment, which is not what this test is about.
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				if _, err := os.Stat(started); err == nil || time.Now().After(deadline) {
					break
				}
			}
		}
		wait.Go(func() {
			mine.attempt(t, controller, nil, fmt.Sprintf("00000000-0000-4000-8000-00000000005%d", i), "do work")
			if replies[i] = controller.finished.Evidence.Reply; replies[i] == "" {
				t.Errorf("%s finished %s", agent, controller.finishBody)
			}
		})
	}
	wait.Wait()
	for i, agent := range []string{"claude", "reviewer"} {
		match := sessionReply.FindStringSubmatch(replies[i])
		found, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "factory/rest-server/*/threads", fmt.Sprintf("00000000-0000-4000-8000-00000000005%d", i), "state/agents/*/*"))
		if match == nil || !slices.ContainsFunc(found, func(path string) bool {
			data, _ := os.ReadFile(path)
			return strings.TrimSpace(string(data)) == match[2]
		}) {
			t.Errorf("%s answered %q, and its session is not in %v", agent, replies[i], found)
		}
		for _, path := range found {
			if filepath.Base(filepath.Dir(path)) != agent {
				t.Errorf("the ticket of %s has %s", agent, path)
			}
		}
	}
}

// Agents an admin made of the Worker's only setup work beside the setup's own agent, each with a conversation of its own.
func TestMadeAgentsOfOneSetupKeepTheirOwnState(t *testing.T) {
	w := severalClaudeAgents(t)
	w.config.HarnessProfiles = map[string]restserver.RemoteHarnessConfig{"claude": w.config.HarnessProfiles["claude"]}
	const ticket = "00000000-0000-4000-8000-000000000061"
	sessions := map[string]string{}
	for i, agent := range []string{"claude", "agent-aaaa", "agent-bbbb", "claude", "agent-aaaa"} {
		if w.agent, w.setup = agent, "claude"; agent == "claude" {
			w.setup = ""
		}
		reply := w.run(t, nil, fmt.Sprintf("00000000-0000-4000-8000-00000000006%d", i+1), "do work").finished.Evidence.Reply
		w.thread = ticket
		match := sessionReply.FindStringSubmatch(reply)
		if match == nil {
			t.Fatalf("%s answered %q", agent, reply)
		}
		before, worked := sessions[agent]
		if worked != (match[1] == "resume") || worked && match[2] != before {
			t.Fatalf("run %d of %s: %q, its session before was %q", i, agent, reply, before)
		}
		for other, session := range sessions {
			if other != agent && session == match[2] {
				t.Fatalf("%s and %s share a conversation", agent, other)
			}
		}
		sessions[agent] = match[2]
	}
}
