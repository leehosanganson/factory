package restjobs

import (
	"os/exec"
	"strings"
	"testing"
)

func TestProposedBranchName(t *testing.T) {
	const first = "a4600000-0000-4000-8000-000000000001"
	const second = "a4600000-0000-4000-8000-000000000002"
	const title = "Launcher: disk-full test!"
	for _, test := range []struct {
		name, kind, title, id, want string
	}{
		{"fix", "fix", title, first, "fix/launcher-disk-full-test-" + first},
		{"same title different job", "fix", title, second, "fix/launcher-disk-full-test-" + second},
		{"emoji", "feature", "🚀 Launch now", first, "feature/launch-now-" + first},
		{"non-Latin", "docs", "更新文档", first, "docs/job-" + first},
		{"missing kind", "", "Update guide", first, "chore/update-guide-" + first},
		{"unknown kind", "unsafe/path", "Update guide", first, "chore/update-guide-" + first},
		{"empty", "fix", "", first, "fix/job-" + first},
		{"punctuation", "fix", "?! 🚀", first, "fix/job-" + first},
		{"credential", "fix", "Rotate PASSWORD violet-orchard", first, "fix/job-" + first},
		{"opaque token", "fix", "Replace ghp_inventedExample1234", first, "fix/job-" + first},
		{"key prefix", "fix", "Replace sk-invented-example", first, "fix/job-" + first},
		{"path beyond limit", "fix", strings.Repeat("word ", 12) + "/tmp/hidden", first, "fix/job-" + first},
		{"path", "fix", "Read /tmp/hidden", first, "fix/job-" + first},
		{"windows", "fix", `Read C:\hidden\file`, first, "fix/job-" + first},
		{"double dot", "fix", "Read hidden..file", first, "fix/job-" + first},
		{"oversized word", "fix", strings.Repeat("w", 100), first, "fix/job-" + first},
		{"whole words", "fix", "Improve launcher diagnostics when the disk fills during startup", first, "fix/improve-launcher-diagnostics-when-the-disk-fills-" + first},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := ProposedBranchName(test.kind, test.title, test.id)
			if got != test.want || ProposedBranchName(test.kind, test.title, test.id) != got {
				t.Fatalf("expected stable branch %q, got %q", test.want, got)
			}
			if err := exec.Command("git", "check-ref-format", "--branch", got).Run(); err != nil {
				t.Fatalf("git rejected %q: %v", got, err)
			}
		})
	}
	if got := ProposedBranchName("fix", title, "../invalid"); got != "" {
		t.Fatalf("proposed %q for an invalid job ID", got)
	}
}
