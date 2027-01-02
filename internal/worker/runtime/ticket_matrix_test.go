package runtime

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// Use local Git roots in place of network clones. Run the real harness and
// reply preparation with an agent that leaves a marker only on the first run.
func TestTicketProjectPreparation(t *testing.T) {
	for _, project := range []string{"folder", "public Git", "GitHub"} {
		t.Run(project, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", resolvedTempDir(t))
			results, err := ServerResultsBase()
			if err != nil {
				t.Fatal(err)
			}
			cfg := restserver.RemoteWorkerConfig{CommitName: folderCommitName, CommitEmail: folderCommitEmail, Limits: restserver.RemoteWorkerLimits{JobTimeout: "30s", HarnessOutputBytes: 4096}}
			controller := &folderTestController{}
			server := httptest.NewServer(controller)
			defer server.Close()
			client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret", workerID: "folder-worker", bootID: "folder-boot", folderProjects: true}
			claim := remoteWorkerClaim{FolderProject: &remoteWorkerFolderProject{Alias: "site"}, Job: remoteWorkerJob{ID: notebookTestJobID, ThreadID: notebookTestJobID}, Attempt: remoteWorkerAttempt{Generation: 1, OwnerToken: strings.Repeat("bb", 32), WorkerID: "folder-worker", BootID: "folder-boot"}}
			claim.Job.Request.Repository = "site"
			var root string
			switch project {
			case "folder":
				cfg.ProjectsFolder, root = folderTestRoot(t)
			default:
				_, root = projectRemote(t)
				claim.FolderProject = nil
				if project == "GitHub" {
					github := testProject("site")
					claim.GitHubProject = &github
				} else {
					claim.GitProject = &remoteWorkerGitLinkProject{Alias: "site", URL: "https://example.invalid/site.git"}
				}
			}
			for i, job := range []struct {
				name  string
				check bool
			}{
				{"Build", false}, {"Check", true}, {"Check again", true}, {"answer to Check", true}, {"Stop and send during Check", true},
				{"correction", false}, {"ordinary work", false}, {"answer", false}, {"Stop and send during Build", false}, {"after skip", false},
			} {
				t.Run(job.name, func(t *testing.T) {
					id := notebookTestJobID
					if i > 0 {
						id = fmt.Sprintf("%08x", i) + id[8:]
					}
					claim.Job.ID, claim.Attempt.JobID, claim.Job.ThreadPosition, claim.Job.Request.Task = id, id, i+1, job.name
					claim.Review, claim.ProjectReply = nil, nil
					ctx := t.Context()
					script := `grep -qx built marker.md`
					if job.check {
						claim.Review = &restjobs.StepReview{Files: true}
						claim.ProjectReply = &remoteWorkerProjectReply{ThreadID: claim.Job.ThreadID}
						source := claim.ticketStart().Source()
						reply, _, _, err := replyInProject(ctx, cfg, client, claim, scriptAgent{script: script + `; echo checker > marker.md; echo checked`}, root, source)
						if err != nil || !strings.Contains(reply.Text, "checked") {
							t.Fatalf("check: %v %q", err, reply.Text)
						}
						return
					}
					if i == 0 {
						script = `echo built > marker.md`
					}
					heartbeat := make(chan remoteHeartbeatResult, 1)
					heartbeat <- remoteHeartbeatResult{}
					controller.finished = remoteWorkerFinish{}
					if err := runRemoteHarnessAttempt(ctx, ctx, func() {}, heartbeat, cfg, client, claim, scriptAgent{script: script}, root, results, nil, ""); err != nil {
						t.Fatal(err)
					}
					if controller.finished.Status != restjobs.StatusSucceeded {
						t.Fatalf("job failed: %s", controller.finished.Evidence.Failure)
					}
				})
			}
		})
	}
}
