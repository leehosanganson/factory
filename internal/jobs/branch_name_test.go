package restjobs

import (
	"os/exec"
	"strings"
	"testing"
)

func TestProposedBranchName(t *testing.T) {
	const first = "a4600000-0000-4000-8000-000000000001"
	const second = "b5700000-0000-4000-8000-000000000002"
	const samePrefix = "a4600000-0000-4000-8000-000000000002"
	const title = "Launcher: disk-full test!"
	for _, test := range []struct {
		name, kind, title, id, want string
	}{
		{"fix", "fix", title, first, "fix/launcher-disk-full-test-a4600000"},
		{"same title different job", "fix", title, second, "fix/launcher-disk-full-test-b5700000"},
		{"same title and ID prefix", "fix", title, samePrefix, "fix/launcher-disk-full-test-a4600000"},
		{"emoji", "feature", "🚀 Launch now", first, "feature/launch-now-a4600000"},
		{"non-Latin", "docs", "更新文档", first, "docs/job-a4600000"},
		{"missing kind", "", "Update guide", first, "chore/update-guide-a4600000"},
		{"unknown kind", "unsafe/path", "Update guide", first, "chore/update-guide-a4600000"},
		{"empty", "fix", "", first, "fix/job-a4600000"},
		{"punctuation", "fix", "?! 🚀", first, "fix/job-a4600000"},
		{"credential", "fix", "Rotate PASSWORD violet-orchard", first, "fix/job-a4600000"},
		{"opaque token", "fix", "Replace ghp_inventedExample1234", first, "fix/job-a4600000"},
		{"key prefix", "fix", "Replace sk-invented-example", first, "fix/job-a4600000"},
		{"path beyond limit", "fix", strings.Repeat("word ", 12) + "/tmp/hidden", first, "fix/job-a4600000"},
		{"path", "fix", "Read /tmp/hidden", first, "fix/job-a4600000"},
		{"windows", "fix", `Read C:\hidden\file`, first, "fix/job-a4600000"},
		{"double dot", "fix", "Read hidden..file", first, "fix/job-a4600000"},
		{"oversized word", "fix", strings.Repeat("w", 100), first, "fix/job-a4600000"},
		{"whole words", "fix", "Improve launcher diagnostics when the disk fills during startup", first, "fix/improve-launcher-diagnostics-when-the-disk-fills-a4600000"},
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
