package runtime

import (
	"regexp"
	"strings"
	"testing"

	restapi "github.com/leehosanganson/factory/internal/api"
	"github.com/leehosanganson/factory/internal/harness"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// askLine is new for each run.
var askLine = regexp.MustCompile(`FACTORY-ASK-[0-9a-f]+`)

// What an admin wrote about the agent comes before the notes and the work, and changes nothing else in the prompt.
func TestARunIsToldWhatItsAgentIsFor(t *testing.T) {
	root, notebook, site := notebookTestFolder(t)
	writeNote(t, root, notebook, "paint.md", "# Paint", 1)
	prompt := func(brief restjobs.AgentBrief, notes ...remoteWorkerNotebook) (got string) {
		claim := notesClaim(site, 1, notes...)
		claim.Harness = &restapi.WorkerHarnessReply{Brief: brief}
		runNotesClaim(t, root, resolvedTempDir(t), claim, runnerFunc(func(task harness.Task) error {
			got = askLine.ReplaceAllString(task.Prompt, "FACTORY-ASK")
			return nil
		}))
		return got
	}
	brief := restjobs.AgentBrief{Name: "Writer", Role: "Release notes", Instructions: "Be brief."}
	for _, notes := range [][]remoteWorkerNotebook{nil, {{notebook, "House"}}} {
		plain := prompt(restjobs.AgentBrief{Name: "Writer"}, notes...)
		if !strings.Contains(plain, "Draft the kitchen section") || strings.Contains(plain, "Writer") {
			t.Fatalf("without texts: %q", plain)
		}
		if got := prompt(brief, notes...); len(notes) == 0 && got != brief.Prompt()+plain || !strings.HasPrefix(got, brief.Prompt()) || !strings.Contains(got, "Draft the kitchen section") {
			t.Fatalf("with them: %q", got)
		}
	}
}

// A mentioned agent is told the same, with and without a copy of the project.
func TestAMentionedAgentIsToldWhatItIsFor(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	root, _, site := notebookTestFolder(t)
	brief := restjobs.AgentBrief{Name: "Writer", Role: "Release notes", Instructions: "Be brief."}
	config := restserver.RemoteWorkerConfig{ProjectsFolder: root, Limits: restserver.RemoteWorkerLimits{HarnessOutputBytes: 1024}}
	for _, inProject := range []bool{false, true} {
		var got string
		runner := runnerFunc(func(task harness.Task) error {
			got = task.Prompt
			return nil
		})
		claim := notesClaim(site, 1)
		claim.Harness = &restapi.WorkerHarnessReply{Brief: brief}
		claim.Job.Request.Reply = true
		claim.AgentPrompt = "\n\nSuccess criteria.\nopen line Draft"
		var err error
		if inProject {
			claim.ProjectReply = &remoteWorkerProjectReply{}
			_, _, _, err = runProjectReply(t.Context(), config, &remoteWorkerClient{folderProjects: true}, claim, runner)
		} else {
			_, err = runThreadReply(t.Context(), &remoteWorkerClient{}, runner, claim, 1024)
		}
		if err != nil || !strings.HasPrefix(got, brief.Prompt()) || !strings.HasSuffix(got, claim.Job.Request.Task+claim.AgentPrompt) {
			t.Errorf("in the project %v: %q, %v", inProject, got, err)
		}
	}
}
