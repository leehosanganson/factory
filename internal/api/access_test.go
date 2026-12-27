package restapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
)

// CanOpen is the only rule about a person and a project, so a person it refuses gets nothing from any
// read of the gate. alice holds everything here; only her role makes CanOpen refuse her.
func TestAPersonWhoMayOpenNoProjectReadsNothing(t *testing.T) {
	handler, manager := ticketHandler(t)
	thread, _, err := manager.AdmitThreadAs("one", "alice", restjobs.Request{Repository: "widget", Task: "Paint", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	job := thread.Jobs[0].ID
	goal, err := manager.CreateGoal("alice", restjobs.GoalInput{Repository: "widget", Name: "Ship"})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.SetThreadGoal("alice", thread.Thread.ID, goal.ID, "widget", false); err != nil {
		t.Fatal(err)
	}
	template, err := manager.CreateRequestTemplate("alice", restjobs.RequestTemplateInput{Repository: "widget", Name: "Paint", Task: "Paint"})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	handler.folders = newFolderRegistry(func() time.Time { return clock })
	handler.folders.sync(folderSyncRequest{WorkerID: "worker-one", BootID: "boot-one", Projects: []FolderProject{{Name: "plan", State: "ready", Versioned: true, Kind: "notebook", Title: "Plan"}}})
	ctx := context.Background()

	open := func(role string) map[string]bool {
		person := handler.viewer(httptest.NewRequest("GET", "/", nil), restserver.Principal{ID: "alice", Role: role})
		person.teammate = true
		found := map[string]bool{}
		read := func(name string, err error) {
			if err != nil && !errors.Is(err, restjobs.ErrNotFound) {
				t.Errorf("%s as %s: %v, want ErrNotFound", name, role, err)
			}
			found[name] = err == nil
		}
		_, _, err := person.Thread(thread.Thread.ID)
		read("Thread", err)
		_, err = person.OwnThread(thread.Thread.ID)
		read("OwnThread", err)
		_, err = person.Discussion(thread.Thread.ID)
		read("Discussion", err)
		own, _ := person.OwnThreads(ctx, 0, 0, 10)
		found["OwnThreads"] = len(own.Threads) > 0
		held, _ := person.HeldThreads(ctx, 0, 0, 10)
		found["HeldThreads"] = len(held.Threads) > 0
		work, err := person.Work(ctx, "", "codex", 10, 10)
		read("Work", err)
		found["Work"] = len(work.Working.Threads) > 0
		project, _ := person.ProjectThreads(ctx, 0, 0, 10)
		found["ProjectThreads"] = len(project.Threads) > 0
		found["SeesThreads"] = person.SeesThreads()(restjobs.ThreadReaders{Submitter: "alice", Repository: "widget"})
		_, err = person.Job(job)
		read("Job", err)
		_, err = person.JobDetail(job)
		read("JobDetail", err)
		_, err = person.JobHistory(job)
		read("JobHistory", err)
		_, _, err = person.JobStream(ctx, job)
		read("JobStream", err)
		_, err = person.DownloadJob(job)
		read("DownloadJob", err)
		_, err = person.Goal(goal.ID)
		read("Goal", err)
		_, err = person.ThreadGoal(thread.Thread.ID)
		read("ThreadGoal", err)
		goals, _ := person.Goals("")
		found["Goals"] = len(goals) > 0
		threads, _ := person.GoalThreads(goal.ID)
		found["GoalThreads"] = len(threads) > 0
		_, err = person.Template(template.ID)
		read("Template", err)
		templates, _ := person.Templates("")
		found["Templates"] = len(templates) > 0
		found["Notebooks"] = len(person.NotebookNames()) > 0
		answer := json.RawMessage(`{"results": [{"file":"a.md","title":"A","snippet":"","notebook":"plan","notebook_title":"Plan"}], "truncated":false}`)
		found["OpenPages"] = string(person.OpenPages(answer)) == string(answer)
		groups := person.projectGroups(restjobs.ProjectAccessState{AllOpen: true}, []restjobs.ProjectGroup{{ID: "one", CreatedBy: "alice"}, {ID: "two", Main: "widget"}})
		found["projectGroups"] = len(groups) > 0
		found["Projects"] = len(person.Projects()) > 0
		found["CanStartIn"] = person.CanStartIn("widget")
		found["ReadsProject"] = person.ReadsProject("widget")
		names, folder, _, _ := handler.ProjectNames(person.caller)
		found["ProjectNames"] = len(names) > 0
		found["ProjectNames of the folder"] = len(folder) > 0
		return found
	}
	for name, ok := range open("submitter") {
		if !ok {
			t.Errorf("a submitter cannot use %s on their own work", name)
		}
	}
	for name, ok := range open("nobody") {
		if ok {
			t.Errorf("%s answers a person CanOpen refuses", name)
		}
	}
}

func TestASearchAnswerThatCannotBeReadShowsNoPage(t *testing.T) {
	handler, _ := ticketHandler(t)
	person := handler.viewer(httptest.NewRequest("GET", "/", nil), restserver.Principal{ID: "alice", Role: "submitter"})
	if got := string(person.OpenPages(json.RawMessage(`{"results":"secret plan"}`))); got != `{"results":[],"truncated":true}` {
		t.Fatalf("answer = %s, want no page", got)
	}
}
