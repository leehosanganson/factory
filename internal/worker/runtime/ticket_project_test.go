package runtime

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func TestTicketNotebookResult(t *testing.T) {
	for _, test := range []struct{ name, build, check string }{
		{"edited", `echo built > pages/welcome.md`, `grep -qx built pages/welcome.md`},
		{"deleted", `rm pages/welcome.md`, `test ! -e pages/welcome.md`},
		{"picture", `printf '\211PNG\r\n\032\n\000' > pages/test.png; echo built > pages/welcome.md`, `printf '\211PNG\r\n\032\n\000' | cmp - pages/test.png; grep -qx built pages/welcome.md`},
		{"saved answer only", `echo answer`, `test -f pages/welcome.md`},
		{"no changes", `:`, `test -f pages/welcome.md`},
		{"missing result", `:`, `exit 1`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
			root, alias, _ := notebookTestFolder(t)
			results, err := ServerResultsBase()
			if err != nil {
				t.Fatal(err)
			}
			cfg := restserver.RemoteWorkerConfig{ProjectsFolder: root, Limits: restserver.RemoteWorkerLimits{HarnessOutputBytes: 4096}}
			built := runFolderTestJob(t, root, alias, notebookTestJobID, notebookTestJobID, 1, cfg, "", scriptAgent{script: test.build}, results)
			if built.Status != restjobs.StatusSucceeded {
				t.Fatalf("build: %s", built.Evidence.Failure)
			}
			claim := followupClaim(notebookCombineTestJobID, alias, notebookTestJobID, "Check the notes")
			claim.ProjectReply = &remoteWorkerProjectReply{ThreadID: notebookTestJobID}
			missing := test.name == "missing result"
			claim.Review = &restjobs.StepReview{Files: len(built.Evidence.Changes) > 0 || missing}
			if !claim.Review.Files {
				claim.NotebookFollowup = nil
			}
			dir := filepath.Join(root, alias)
			before := gitOutput(t, dir, "show-ref")
			for range 2 {
				var prompt string
				runner := scriptAgent{prompt: &prompt, script: test.check + `; mkdir -p pages; echo checker > pages/welcome.md; echo checked`}
				reply, _, _, err := runProjectReply(t.Context(), cfg, &remoteWorkerClient{}, claim, runner)
				if missing {
					if err == nil || prompt != "" {
						t.Fatal("checked the wrong notes")
					}
				} else if err != nil || !strings.Contains(reply.Text, "checked") {
					t.Fatalf("check: %v %q", err, reply.Text)
				}
			}
			if before != gitOutput(t, dir, "show-ref") || gitOutput(t, dir, "status", "--porcelain") != "" {
				t.Fatal("Check changed the notes")
			}
			if _, err := os.Stat(filepath.Join(results, AliasDirectory(alias), "replies", claim.Job.ID)); !os.IsNotExist(err) {
				t.Fatal("kept Check files")
			}
		})
	}
}
