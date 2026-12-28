package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateImplementationPlanEnforcesDAGAndNonOverlappingBoundedScopes(t *testing.T) {
	valid := `{"subtasks":[{"id":"model","task":"Implement the model","files":["internal/model.go"],"depends_on":[]},{"id":"tests","task":"Add model tests","files":["internal/model_test.go"],"depends_on":["model"]},{"id":"docs","task":"Document behavior","files":["docs/model.md"],"depends_on":[]}]}`
	plan, err := validateImplementationPlan([]byte(valid))
	if err != nil {
		t.Fatalf("valid dependency plan rejected: %v", err)
	}
	waves, err := implementationWaves(plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(waves) != 2 || len(waves[0]) != 2 || len(waves[1]) != 1 || waves[1][0] != 1 {
		t.Fatalf("dependency waves = %v, want docs/model together then tests", waves)
	}

	for _, tc := range []struct {
		name string
		json string
		want string
	}{
		{"cycle", `{"subtasks":[{"id":"a","task":"A","files":["a.go"],"depends_on":["b"]},{"id":"b","task":"B","files":["b.go"],"depends_on":["a"]}]}`, "cycle"},
		{"unknown dependency", `{"subtasks":[{"id":"a","task":"A","files":["a.go"],"depends_on":["missing"]},{"id":"b","task":"B","files":["b.go"],"depends_on":[]}]}`, "unknown"},
		{"overlap", `{"subtasks":[{"id":"a","task":"A","files":["pkg/a.go"],"depends_on":[]},{"id":"b","task":"B","files":["pkg/a.go"],"depends_on":[]}]}`, "overlaps"},
		{"case-only overlap", `{"subtasks":[{"id":"a","task":"A","files":["Config.go"],"depends_on":[]},{"id":"b","task":"B","files":["config.go"],"depends_on":[]}]}`, "case-insensitive"},
		{"case-insensitive directory overlap", `{"subtasks":[{"id":"a","task":"A","files":["Pkg"],"depends_on":[]},{"id":"b","task":"B","files":["pkg/a.go"],"depends_on":[]}]}`, "case-insensitive"},
		{"directory overlap", `{"subtasks":[{"id":"a","task":"A","files":["pkg"],"depends_on":[]},{"id":"b","task":"B","files":["pkg/a.go"],"depends_on":[]}]}`, "overlap"},
		{"path traversal", `{"subtasks":[{"id":"a","task":"A","files":["../outside"],"depends_on":[]},{"id":"b","task":"B","files":["b.go"],"depends_on":[]}]}`, "path"},
		{"extra fields", `{"subtasks":[{"id":"a","task":"A","files":["a.go"],"depends_on":[],"command":"rm -rf /"},{"id":"b","task":"B","files":["b.go"],"depends_on":[]}]}`, "unknown field"},
		{"duplicate JSON keys", `{"subtasks":[{"id":"a","task":"A","files":["a.go"],"files":["escape.go"],"depends_on":[]},{"id":"b","task":"B","files":["b.go"],"depends_on":[]}]}`, "duplicate"},
		{"too many", oversizedPlanJSON(), "2 to 8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateImplementationPlan([]byte(tc.json)); err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
				t.Fatalf("invalid plan error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestValidateImplementationPlanRejectsPathsAliasingOnCaseInsensitiveFilesystem(t *testing.T) {
	root := t.TempDir()
	upper := filepath.Join(root, "Config.go")
	lower := filepath.Join(root, "config.go")
	if err := os.WriteFile(upper, []byte("probe"), 0o600); err != nil {
		t.Fatal(err)
	}
	upperInfo, err := os.Stat(upper)
	if err != nil {
		t.Fatal(err)
	}
	lowerInfo, err := os.Stat(lower)
	if os.IsNotExist(err) {
		t.Skip("temporary filesystem is case-sensitive")
	}
	if err != nil {
		t.Fatalf("stat case-aliased path: %v", err)
	}
	if !os.SameFile(upperInfo, lowerInfo) {
		t.Fatalf("case-variant paths unexpectedly refer to different files on this filesystem")
	}

	plan := `{"subtasks":[{"id":"a","task":"A","files":["Config.go"],"depends_on":[]},{"id":"b","task":"B","files":["config.go"],"depends_on":[]}]}`
	if _, err := validateImplementationPlan([]byte(plan)); err == nil || !strings.Contains(err.Error(), "case-insensitive") {
		t.Fatalf("aliased plan error = %v, want case-insensitive collision rejection", err)
	}
}

func oversizedPlanJSON() string {
	var subtasks []plannedSubtask
	for i := 0; i < maxParallelSubtasks+1; i++ {
		subtasks = append(subtasks, plannedSubtask{ID: fmt.Sprintf("task-%d", i), Task: "do work", Files: []string{fmt.Sprintf("file-%d.go", i)}})
	}
	data, _ := json.Marshal(implementationPlan{Subtasks: subtasks})
	return string(data)
}

func TestApplyStagedSubtaskFilesRollsBackEarlierFilesWhenLaterSourceIsMissing(t *testing.T) {
	targetRoot := t.TempDir()
	stagingRoot := t.TempDir()
	firstTarget := filepath.Join(targetRoot, "a", "existing.txt")
	if err := os.MkdirAll(filepath.Dir(firstTarget), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(firstTarget, []byte("original"), 0o640); err != nil {
		t.Fatal(err)
	}
	// WriteFile applies the umask; set the mode explicitly so the test does not depend on it.
	if err := os.Chmod(firstTarget, 0o640); err != nil {
		t.Fatal(err)
	}
	firstStaged := filepath.Join(stagingRoot, "a", "existing.txt")
	if err := os.MkdirAll(filepath.Dir(firstStaged), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(firstStaged, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	unrelated := filepath.Join(targetRoot, "unrelated.txt")
	if err := os.WriteFile(unrelated, []byte("untouched"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := applyStagedSubtaskFiles(targetRoot, stagingRoot, map[string]string{
		"a/existing.txt": "first-digest",
		"z/missing.txt":  "second-digest",
	})
	if err == nil || !strings.Contains(err.Error(), "z/missing.txt") {
		t.Fatalf("staged application error = %v; want missing later source error", err)
	}
	if data, readErr := os.ReadFile(firstTarget); readErr != nil || string(data) != "original" {
		t.Errorf("earlier target = %q, %v; want original bytes", data, readErr)
	}
	if info, statErr := os.Stat(firstTarget); statErr != nil || info.Mode().Perm() != 0o640 {
		t.Errorf("earlier target mode = %v, %v; want 0640", info, statErr)
	}
	if _, statErr := os.Lstat(filepath.Join(targetRoot, "z")); !os.IsNotExist(statErr) {
		t.Errorf("new parent directory remains after rollback: %v", statErr)
	}
	if data, readErr := os.ReadFile(unrelated); readErr != nil || string(data) != "untouched" {
		t.Errorf("unrelated target = %q, %v; want unchanged", data, readErr)
	}
	if data, readErr := os.ReadFile(firstStaged); readErr != nil || string(data) != "replacement" {
		t.Errorf("staged source = %q, %v; want retained", data, readErr)
	}
}

func TestApplyStagedSubtaskFilesRejectsSymlinkedTargetParent(t *testing.T) {
	targetRoot := t.TempDir()
	externalRoot := t.TempDir()
	stagingRoot := t.TempDir()
	sentinelPath := filepath.Join(externalRoot, "sentinel.txt")
	if err := os.WriteFile(sentinelPath, []byte("preserve me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(externalRoot, filepath.Join(targetRoot, "linked")); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	stagedPath := filepath.Join(stagingRoot, "linked", "output.txt")
	if err := os.MkdirAll(filepath.Dir(stagedPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stagedPath, []byte("staged output"), 0o600); err != nil {
		t.Fatal(err)
	}
	safeStagedPath := filepath.Join(stagingRoot, "a-safe-output.txt")
	if err := os.WriteFile(safeStagedPath, []byte("safe staged output"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := applyStagedSubtaskFiles(targetRoot, stagingRoot, map[string]string{
		"a-safe-output.txt": "safe-digest",
		"linked/output.txt": "linked-digest",
	})
	if err == nil || !strings.Contains(err.Error(), "unsafe parent directory") {
		t.Fatalf("staged application error = %v; want unsafe symlink-parent rejection", err)
	}

	if data, readErr := os.ReadFile(sentinelPath); readErr != nil || string(data) != "preserve me" {
		t.Errorf("external sentinel = %q, %v; want unchanged sentinel", data, readErr)
	}
	if _, statErr := os.Lstat(filepath.Join(externalRoot, "output.txt")); !os.IsNotExist(statErr) {
		t.Errorf("external output was created: %v", statErr)
	}
	if _, statErr := os.Lstat(filepath.Join(targetRoot, "a-safe-output.txt")); !os.IsNotExist(statErr) {
		t.Errorf("partial target output was created: %v", statErr)
	}
	if data, readErr := os.ReadFile(stagedPath); readErr != nil || string(data) != "staged output" {
		t.Errorf("staged source = %q, %v; want it retained unchanged", data, readErr)
	}
}

func TestParallelImplementationRecognizesSymlinkedTemporaryRoot(t *testing.T) {
	realRoot := initTestGitRepo(t)
	alias := filepath.Join(t.TempDir(), "repo-alias")
	if err := os.Symlink(realRoot, alias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}

	root, eligible, err := parallelImplementationEligible(alias)
	if err != nil || !eligible || !sameResolvedTestPath(t, root, alias) {
		t.Fatalf("symlinked Git root eligibility = %q, %v, %v; want eligible resolved root", root, eligible, err)
	}
}

func TestParallelImplementationRequiresCleanGitRootAndFallsBackOtherwise(t *testing.T) {
	dir := initTestGitRepo(t)
	root, eligible, err := parallelImplementationEligible(dir)
	if err != nil || !eligible || !sameResolvedTestPath(t, root, dir) {
		t.Fatalf("clean git repository eligibility = %q, %v, %v; want eligible root", root, eligible, err)
	}
	if _, eligible, err := parallelImplementationEligible(filepath.Dir(dir)); err != nil || eligible {
		t.Fatalf("parent directory eligibility = %v, %v; want fallback", eligible, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("external work"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, eligible, err := parallelImplementationEligible(dir); err != nil || eligible {
		t.Fatalf("dirty repository eligibility = %v, %v; want fallback", eligible, err)
	}
	if _, eligible, err := parallelImplementationEligible(t.TempDir()); err != nil || eligible {
		t.Fatalf("non-Git directory eligibility = %v, %v; want fallback", eligible, err)
	}
}

func TestWorkflowParallelImplementationUsesIsolatedWorktreesAndPersistsOutcomes(t *testing.T) {
	dir := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	agent := &parallelWorkflowAgent{}
	workflow := Workflow{
		Agent: agent, Config: Config{StateDir: stateDir, ParallelImplementation: &ParallelImplementationConfig{Enabled: true, MaxConcurrency: 2}},
		In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"},
	}
	if err := workflow.Run("implement two independent changes"); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&agent.maxActive); got != 2 {
		t.Fatalf("maximum simultaneous implementation agents = %d, want bounded parallelism of 2", got)
	}
	if got := atomic.LoadInt32(&agent.plannerCalls); got != 1 {
		t.Fatalf("planner called %d times, want one structured plan", got)
	}
	for path, want := range map[string]string{"feature-one.txt": "one", "feature-two.txt": "two"} {
		data, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil || string(data) != want {
			t.Fatalf("integrated file %s = %q, %v; want %q", path, data, err, want)
		}
	}
	state := workflowRunState(t, stateDir)
	if state.SubtaskPlanStatus != "completed" || len(state.Subtasks) != 2 {
		t.Fatalf("persisted plan status/subtasks = %q/%+v", state.SubtaskPlanStatus, state.Subtasks)
	}
	for _, record := range state.Subtasks {
		if record.Status != "integrated" || record.StartedAt.IsZero() || record.EndedAt.IsZero() || record.Log == "" || record.Worktree == "" {
			t.Errorf("subtask outcome not fully persisted: %+v", record)
		}
		if _, err := os.Stat(record.Worktree); !os.IsNotExist(err) {
			t.Errorf("isolated worktree was not removed: %s, err=%v", record.Worktree, err)
		}
	}
	for _, event := range []string{"subtask.plan", "subtask.started", "subtask.completed", "subtask.integrated"} {
		data, err := os.ReadFile(filepath.Join(stateDir, "runs", state.ID, "workflow-events.jsonl"))
		if err != nil || !strings.Contains(string(data), `"type":"`+event+`"`) {
			t.Errorf("persisted events missing %s: %v", event, err)
		}
	}
}

func TestParallelImplementationDependencyWaitsForIntegration(t *testing.T) {
	dir := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	agent := &parallelWorkflowAgent{dependencyPlan: true}
	workflow := Workflow{
		Agent: agent, Config: Config{StateDir: stateDir, ParallelImplementation: &ParallelImplementationConfig{Enabled: true}},
		In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"},
	}
	if err := workflow.Run("implement dependent changes"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "feature-two.txt"))
	if err != nil || string(data) != "derived from one" {
		t.Fatalf("dependent output = %q, %v; dependency output was not integrated first", data, err)
	}
	if got := atomic.LoadInt32(&agent.maxActive); got != 1 {
		t.Fatalf("dependent subtasks ran with %d simultaneous agents, want sequential dependency waves", got)
	}
}

func TestParallelImplementationFallsBackToSingleAgentForDirtyRepository(t *testing.T) {
	dir := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "preexisting.txt"), []byte("user work"), 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(t.TempDir(), "state")
	agent := &parallelWorkflowAgent{}
	workflow := Workflow{
		Agent: agent, Config: Config{StateDir: stateDir, ParallelImplementation: &ParallelImplementationConfig{Enabled: true}},
		In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"},
	}
	if err := workflow.Run("task"); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&agent.plannerCalls) != 0 {
		t.Fatal("planner ran in dirty checkout instead of preserving single-agent fallback")
	}
	if got := atomic.LoadInt32(&agent.singleCalls); got != 1 {
		t.Fatalf("single-agent implementation calls = %d, want 1", got)
	}
	if state := workflowRunState(t, stateDir); len(state.Subtasks) != 0 {
		t.Fatalf("dirty checkout unexpectedly persisted subtasks: %+v", state.Subtasks)
	}
}

func TestParallelImplementationRejectsUndeclaredChangesBeforeIntegration(t *testing.T) {
	dir := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	agent := &parallelWorkflowAgent{writeUndeclared: true}
	workflow := Workflow{
		Agent: agent, Config: Config{StateDir: stateDir, ParallelImplementation: &ParallelImplementationConfig{Enabled: true}},
		In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"},
	}
	if err := workflow.Run("do scoped changes"); err == nil || !strings.Contains(err.Error(), "undeclared file") {
		t.Fatalf("undeclared path workflow error = %v, want scope rejection", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agent-escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("undeclared agent output was integrated: err=%v", err)
	}
	state := workflowRunState(t, stateDir)
	if state.Status != "failed" || state.SubtaskPlanStatus != "failed" {
		t.Fatalf("scope violation status/plan status = %q/%q", state.Status, state.SubtaskPlanStatus)
	}
}

func TestParallelImplementationBoundsConcurrencyAcrossFourTasks(t *testing.T) {
	dir := initTestGitRepo(t)
	agent := &parallelWorkflowAgent{fourTaskPlan: true}
	workflow := Workflow{Agent: agent, Config: Config{StateDir: filepath.Join(t.TempDir(), "state"), ParallelImplementation: &ParallelImplementationConfig{Enabled: true, MaxConcurrency: 2}}, In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"}}
	if err := workflow.Run("implement four changes"); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&agent.maxActive); got != 2 {
		t.Fatalf("maximum simultaneous workers = %d, want exactly configured cap 2 with four ready tasks", got)
	}
}

func TestParallelImplementationRejectsIgnoredUndeclaredOutput(t *testing.T) {
	dir := initTestGitRepo(t)
	agent := &parallelWorkflowAgent{writeIgnored: true}
	workflow := Workflow{Agent: agent, Config: Config{StateDir: filepath.Join(t.TempDir(), "state"), ParallelImplementation: &ParallelImplementationConfig{Enabled: true}}, In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"}}
	if err := workflow.Run("do scoped changes"); err == nil || !strings.Contains(err.Error(), "ignored output") {
		t.Fatalf("ignored output error = %v, want ignored output rejection", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "feature-one.txt")); !os.IsNotExist(err) {
		t.Fatalf("target changed despite ignored-output failure: %v", err)
	}
}

func TestParallelImplementationRejectsUnsafeDeclaredTypes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		create func(string) error
	}{
		{name: "symlink", create: func(path string) error { return os.Symlink("README.md", path) }},
		{name: "directory", create: func(path string) error { return os.Mkdir(path, 0o700) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "output")
			if err := tc.create(path); err != nil {
				t.Fatal(err)
			}
			if err := stageSubtaskFiles(t.TempDir(), root, []string{"output"}); err == nil {
				t.Fatal("unsafe declared type was staged")
			}
		})
	}
}

func TestParallelImplementationPreservesModeChanges(t *testing.T) {
	dir := initTestGitRepo(t)
	agent := &parallelWorkflowAgent{modeChange: true}
	workflow := Workflow{Agent: agent, Config: Config{StateDir: filepath.Join(t.TempDir(), "state"), ParallelImplementation: &ParallelImplementationConfig{Enabled: true}}, In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"}}
	if err := workflow.Run("make the first output executable"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "feature-one.txt"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("integrated mode = %v, %v; want 0755", info, err)
	}
}

func TestParallelImplementationObserverFailureAfterIntegrationRollsBackTarget(t *testing.T) {
	dir := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	before := gitWorktreeSnapshot(t, dir)
	observerErr := errors.New("integration observer failed")
	observerCalls := 0
	workflow := Workflow{
		Agent:  &parallelWorkflowAgent{},
		Config: Config{StateDir: stateDir, ParallelImplementation: &ParallelImplementationConfig{Enabled: true}},
		In:     strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"},
		Observer: WorkflowObserverFunc(func(event WorkflowEvent) error {
			if event.Type == "subtask.integrated" {
				observerCalls++
				return observerErr
			}
			return nil
		}),
	}

	if err := workflow.Run("rollback after integration observer failure"); err == nil || !strings.Contains(err.Error(), observerErr.Error()) {
		t.Fatalf("workflow error = %v, want observer error", err)
	}
	if observerCalls != 1 {
		t.Fatalf("integration observer calls = %d, want 1", observerCalls)
	}
	if after := gitWorktreeSnapshot(t, dir); after != before {
		t.Fatalf("target changed after integration observer failure: before %q, after %q", before, after)
	}
	state := workflowRunState(t, stateDir)
	if state.Status != "failed" || state.SubtaskPlanStatus != "failed" {
		t.Fatalf("persisted workflow/plan status = %q/%q, want failed/failed", state.Status, state.SubtaskPlanStatus)
	}
	for _, record := range state.Subtasks {
		if record.Status != "rolled_back" || record.Outcome == "" || len(record.Outcome) > evaluatorOutputLimit {
			t.Errorf("persisted subtask outcome after target rollback = %+v, want bounded rolled_back outcome", record)
		}
	}
	events, err := os.ReadFile(filepath.Join(stateDir, "runs", state.ID, "workflow-events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(events), `"type":"subtask.rolled_back"`); got != len(state.Subtasks) {
		t.Fatalf("persisted subtask rollback events = %d, want %d", got, len(state.Subtasks))
	}
	if !strings.HasSuffix(strings.TrimSpace(string(events)), `"type":"workflow.transition","stage":"implement","message":"failed"}`) {
		t.Fatalf("final persisted event does not identify workflow failure: %s", events)
	}
}

func TestParallelImplementationPersistsRollbackFailureAfterObserverError(t *testing.T) {
	dir := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	observerErr := errors.New("integration observer failed")
	workflow := Workflow{
		Agent:  &parallelWorkflowAgent{},
		Config: Config{StateDir: stateDir, ParallelImplementation: &ParallelImplementationConfig{Enabled: true}},
		In:     strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"},
		Observer: WorkflowObserverFunc(func(event WorkflowEvent) error {
			if event.Type != "subtask.integrated" {
				return nil
			}
			output := filepath.Join(dir, "feature-one.txt")
			if err := os.Remove(output); err != nil {
				return fmt.Errorf("prepare rollback failure: %w", err)
			}
			if err := os.Mkdir(output, 0o700); err != nil {
				return fmt.Errorf("prepare rollback failure: %w", err)
			}
			if err := os.WriteFile(filepath.Join(output, "sentinel"), []byte("retain"), 0o600); err != nil {
				return fmt.Errorf("prepare rollback failure: %w", err)
			}
			return observerErr
		}),
	}

	err := workflow.Run("rollback failure after integration observer error")
	if err == nil || !strings.Contains(err.Error(), observerErr.Error()) || !strings.Contains(err.Error(), filepath.Join(dir, "feature-one.txt")) {
		t.Fatalf("workflow error = %v, want observer and rollback failures", err)
	}
	if data, readErr := os.ReadFile(filepath.Join(dir, "feature-one.txt", "sentinel")); readErr != nil || string(data) != "retain" {
		t.Fatalf("rollback-failure sentinel = %q, %v; want retained fixture proving restoration failed", data, readErr)
	}

	state := workflowRunState(t, stateDir)
	if state.Status != "failed" || state.SubtaskPlanStatus != "failed" {
		t.Fatalf("persisted workflow/plan status = %q/%q, want failed/failed", state.Status, state.SubtaskPlanStatus)
	}
	for _, record := range state.Subtasks {
		if record.Status != "rollback_failed" || !strings.Contains(record.Outcome, "rollback failed") || len(record.Outcome) > evaluatorOutputLimit {
			t.Errorf("persisted subtask outcome after failed restoration = %+v, want bounded rollback_failed outcome", record)
		}
	}

	events, readErr := os.ReadFile(filepath.Join(stateDir, "runs", state.ID, "workflow-events.jsonl"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	rollbackEvent := strings.Index(string(events), `"type":"subtask.rollback_failed"`)
	failedTransition := strings.LastIndex(string(events), `"type":"workflow.transition"`)
	if rollbackEvent < 0 || failedTransition < 0 || rollbackEvent >= failedTransition {
		t.Fatalf("rollback failure event must precede final workflow transition: %s", events)
	}
	if !strings.HasSuffix(strings.TrimSpace(string(events)), `"type":"workflow.transition","stage":"implement","message":"failed"}`) {
		t.Fatalf("final persisted event does not identify workflow failure: %s", events)
	}
}

func TestParallelImplementationLaterWaveFailureLeavesTargetUnchanged(t *testing.T) {
	dir := initTestGitRepo(t)
	before := gitWorktreeSnapshot(t, dir)
	agent := &parallelWorkflowAgent{laterFail: true}
	workflow := Workflow{Agent: agent, Config: Config{StateDir: filepath.Join(t.TempDir(), "state"), ParallelImplementation: &ParallelImplementationConfig{Enabled: true}}, In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"}}
	if err := workflow.Run("fail in second wave"); err == nil {
		t.Fatal("later wave failure unexpectedly succeeded")
	}
	if after := gitWorktreeSnapshot(t, dir); after != before {
		t.Fatalf("target changed on failed later wave: before %q, after %q", before, after)
	}
}

func TestParallelImplementationDoesNotApplyAfterCancellationBeforeIntegration(t *testing.T) {
	dir := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	workflow := Workflow{
		Agent: &parallelWorkflowAgent{}, Config: Config{StateDir: stateDir, ParallelImplementation: &ParallelImplementationConfig{Enabled: true}},
		In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"},
		Observer: WorkflowObserverFunc(func(event WorkflowEvent) error {
			if event.Type == "subtask.staged" {
				cancel()
			}
			return nil
		}),
	}
	if err := workflow.RunContext(ctx, "cancel after work is staged"); err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("canceled workflow error = %v, want context cancellation", err)
	}
	for _, path := range []string{"feature-one.txt", "feature-two.txt"} {
		if _, err := os.Lstat(filepath.Join(dir, path)); !os.IsNotExist(err) {
			t.Errorf("canceled staged output %q was applied to target: %v", path, err)
		}
	}
}

func TestSubtaskBaselineCapturesAndVerifiesTrackedSymlinkWithoutFollowingIt(t *testing.T) {
	dir := initTestGitRepo(t)
	if err := os.Symlink("missing-target", filepath.Join(dir, "tracked-link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	cmd := exec.Command("git", "-C", dir, "add", "tracked-link")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add tracked symlink: %v: %s", err, output)
	}
	cmd = exec.Command("git", "-C", dir, "commit", "-q", "-m", "add tracked symlink")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("commit tracked symlink: %v: %s", err, output)
	}
	baseline, err := captureSubtaskBaseline(dir, dir)
	if err != nil {
		t.Fatalf("capture tracked symlink baseline: %v", err)
	}
	if err := verifySubtaskBaseline(dir, dir, baseline); err != nil {
		t.Fatalf("verify unchanged tracked symlink baseline: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "tracked-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("different-target", filepath.Join(dir, "tracked-link")); err != nil {
		t.Fatal(err)
	}
	if err := verifySubtaskBaseline(dir, dir, baseline); err == nil {
		t.Fatal("changed symlink unexpectedly matched the captured baseline")
	}
}

func TestParallelImplementationPersistsCanceledWorkerWaveOutcomes(t *testing.T) {
	dir := initTestGitRepo(t)
	stateDir := filepath.Join(t.TempDir(), "state")
	before := gitWorktreeSnapshot(t, dir)
	siblingStarted := make(chan struct{})
	siblingCanceled := make(chan struct{})
	agent := &parallelWorkflowAgent{
		cancelSibling:       true,
		cancellationBarrier: true,
		siblingStarted:      siblingStarted,
		siblingCanceledCh:   siblingCanceled,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	workflow := Workflow{
		Agent: agent, Config: Config{StateDir: stateDir, ParallelImplementation: &ParallelImplementationConfig{Enabled: true, MaxConcurrency: 2}},
		In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"},
	}
	if err := workflow.RunContext(ctx, "persist canceled worker wave outcomes"); err == nil || !strings.Contains(err.Error(), "wave failed") {
		t.Fatalf("workflow error = %v, want worker-wave failure", err)
	}
	select {
	case <-siblingCanceled:
	default:
		t.Fatal("sibling did not exit after wave cancellation")
	}
	if after := gitWorktreeSnapshot(t, dir); after != before {
		t.Fatalf("target changed after failed worker wave: before %q, after %q", before, after)
	}

	state := workflowRunState(t, stateDir)
	if state.Status != "failed" || len(state.Stages) != 1 || state.Stages[0].Status != "failed" || state.SubtaskPlanStatus != "failed" {
		t.Fatalf("persisted workflow/stage/plan outcome = %q/%+v/%q, want failed/failed/failed", state.Status, state.Stages, state.SubtaskPlanStatus)
	}
	outcomes := make(map[string]SubtaskRecord, len(state.Subtasks))
	for _, record := range state.Subtasks {
		outcomes[record.ID] = record
	}
	if len(outcomes) != 2 || outcomes["one"].Status != "failed" || outcomes["one"].Outcome != "deliberate worker failure" {
		t.Fatalf("initiating worker outcome = %+v, want failed with its deliberate error", outcomes["one"])
	}
	if outcomes["two"].Status != "failed" || outcomes["two"].Outcome != context.Canceled.Error() {
		t.Fatalf("canceled sibling outcome = %+v, want failed with cancellation cause", outcomes["two"])
	}
	if outcomes["one"].EndedAt.IsZero() || outcomes["two"].EndedAt.IsZero() {
		t.Fatalf("worker-wave outcomes lack end timestamps: %+v", outcomes)
	}

	data, err := os.ReadFile(filepath.Join(stateDir, "runs", state.ID, "workflow-events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var failedEvents []WorkflowEventRecord
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var event WorkflowEventRecord
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatalf("decode persisted workflow event %q: %v", line, err)
		}
		if event.Type == "subtask.failed" {
			failedEvents = append(failedEvents, event)
		}
	}
	if len(failedEvents) != 2 || failedEvents[0].Message != "one: failed" || failedEvents[1].Message != "two: failed" {
		t.Fatalf("persisted failed-subtask events = %+v, want events correlated to initiating and canceled records", failedEvents)
	}
}

func TestParallelImplementationCancelsSiblingOnWorkerError(t *testing.T) {
	dir := initTestGitRepo(t)
	agent := &parallelWorkflowAgent{
		cancelSibling:       true,
		cancellationBarrier: true,
		siblingStarted:      make(chan struct{}),
		siblingCanceledCh:   make(chan struct{}),
	}
	workflow := Workflow{Agent: agent, Config: Config{StateDir: filepath.Join(t.TempDir(), "state"), ParallelImplementation: &ParallelImplementationConfig{Enabled: true, MaxConcurrency: 2}}, In: strings.NewReader(""), Out: ioDiscard{}, Workdir: dir, Stages: []string{"implement"}}
	if err := workflow.Run("cancel sibling after first failure"); err == nil {
		t.Fatal("worker failure unexpectedly succeeded")
	}
	if got := atomic.LoadInt32(&agent.siblingCanceled); got < 1 {
		t.Fatalf("cancel-aware sibling exits = %d, want cancellation after first worker error", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "feature-one.txt")); !os.IsNotExist(err) {
		t.Fatalf("target changed despite worker failure: %v", err)
	}
}

func gitWorktreeSnapshot(t *testing.T, dir string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "status", "--porcelain=v1", "--untracked-files=all", "--ignored=matching", "-z")
	status, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var result strings.Builder
	result.Write(status)
	for _, path := range []string{"feature-one.txt", "feature-two.txt", "ignored.out"} {
		full := filepath.Join(dir, path)
		info, err := os.Lstat(full)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(full)
		if err == nil {
			fmt.Fprintf(&result, "%s:%#o:%s", path, info.Mode().Perm(), data)
		}
	}
	return result.String()
}

type ioDiscard struct{}

func (ioDiscard) Write(p []byte) (int, error) { return len(p), nil }

type parallelWorkflowAgent struct {
	active              int32
	maxActive           int32
	plannerCalls        int32
	singleCalls         int32
	writeUndeclared     bool
	writeIgnored        bool
	modeChange          bool
	dependencyPlan      bool
	fourTaskPlan        bool
	laterFail           bool
	cancelSibling       bool
	cancellationBarrier bool
	siblingStarted      chan struct{}
	siblingCanceledCh   chan struct{}
	siblingCanceled     int32
}

func (a *parallelWorkflowAgent) Run(stage, prompt, task, workdir, logPath string) error {
	_, err := a.RunWithOutputContext(context.Background(), stage, prompt, task, workdir, logPath)
	return err
}

func (a *parallelWorkflowAgent) RunWithContext(ctx context.Context, stage, prompt, task, workdir, logPath string) error {
	_, err := a.RunWithOutputContext(ctx, stage, prompt, task, workdir, logPath)
	return err
}

func (a *parallelWorkflowAgent) RunWithOutputContext(ctx context.Context, stage, prompt, task, workdir, logPath string) (string, error) {
	if stage == "plan" && strings.Contains(task, "Create an implementation plan") {
		atomic.AddInt32(&a.plannerCalls, 1)
		plan := `{"subtasks":[{"id":"one","task":"write feature one","files":["feature-one.txt"],"depends_on":[]},{"id":"two","task":"write feature two","files":["feature-two.txt"],"depends_on":[]}]}`
		if a.fourTaskPlan {
			plan = `{"subtasks":[{"id":"one","task":"write feature-one.txt","files":["feature-one.txt"],"depends_on":[]},{"id":"two","task":"write feature-two.txt","files":["feature-two.txt"],"depends_on":[]},{"id":"three","task":"write feature-three.txt","files":["feature-three.txt"],"depends_on":[]},{"id":"four","task":"write feature-four.txt","files":["feature-four.txt"],"depends_on":[]}]}`
		}
		if a.laterFail {
			plan = `{"subtasks":[{"id":"one","task":"write feature one","files":["feature-one.txt"],"depends_on":[]},{"id":"two","task":"write feature two","files":["feature-two.txt"],"depends_on":["one"]}]}`
		}
		if a.dependencyPlan {
			plan = `{"subtasks":[{"id":"one","task":"write feature one","files":["feature-one.txt"],"depends_on":[]},{"id":"two","task":"read feature one and derive feature two","files":["feature-two.txt"],"depends_on":["one"]}]}`
		}
		if err := os.WriteFile(logPath, []byte(plan), 0o600); err != nil {
			return "", err
		}
		return plan, nil
	}
	if stage == "implement" {
		gitMetadata, err := os.Stat(filepath.Join(workdir, ".git"))
		if err == nil && gitMetadata.IsDir() {
			atomic.AddInt32(&a.singleCalls, 1)
			if err := os.WriteFile(logPath, []byte("implemented\n"), 0o600); err != nil {
				return "", err
			}
			return "", nil
		}
		active := atomic.AddInt32(&a.active, 1)
		defer atomic.AddInt32(&a.active, -1)
		for {
			previous := atomic.LoadInt32(&a.maxActive)
			if active <= previous || atomic.CompareAndSwapInt32(&a.maxActive, previous, active) {
				break
			}
		}
		if a.cancelSibling && strings.Contains(task, "feature one") {
			if a.cancellationBarrier {
				<-a.siblingStarted
			}
			return "", fmt.Errorf("deliberate worker failure")
		}
		if a.cancelSibling && strings.Contains(task, "feature two") {
			if a.cancellationBarrier {
				close(a.siblingStarted)
			}
			<-ctx.Done()
			atomic.AddInt32(&a.siblingCanceled, 1)
			if a.cancellationBarrier {
				close(a.siblingCanceledCh)
			}
			return "", ctx.Err()
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			if a.cancelSibling && strings.Contains(task, "feature two") {
				atomic.AddInt32(&a.siblingCanceled, 1)
			}
			return "", ctx.Err()
		}
		name, contents := "feature-one.txt", "one"
		if strings.HasPrefix(task, "write feature-") {
			name = strings.TrimPrefix(task, "write ")
			contents = strings.TrimSuffix(strings.TrimPrefix(name, "feature-"), ".txt")
		}
		if strings.Contains(task, "two") {
			name, contents = "feature-two.txt", "two"
			if strings.Contains(task, "read feature one") {
				dependency, err := os.ReadFile(filepath.Join(workdir, "feature-one.txt"))
				if err != nil {
					return "", fmt.Errorf("integrated dependency unavailable: %w", err)
				}
				contents = "derived from " + string(dependency)
			}
		}
		if a.laterFail && strings.Contains(task, "feature two") {
			return "", fmt.Errorf("later wave failed")
		}
		if err := os.WriteFile(filepath.Join(workdir, name), []byte(contents), 0o600); err != nil {
			return "", err
		}
		if a.modeChange && name == "feature-one.txt" {
			if err := os.Chmod(filepath.Join(workdir, name), 0o755); err != nil {
				return "", err
			}
		}
		if a.writeIgnored {
			if err := os.WriteFile(filepath.Join(workdir, "ignored.out"), []byte("ignored"), 0o600); err != nil {
				return "", err
			}
		}
		if a.writeUndeclared {
			if err := os.WriteFile(filepath.Join(workdir, "agent-escape.txt"), []byte("escape"), 0o600); err != nil {
				return "", err
			}
		}
	}
	if err := os.WriteFile(logPath, []byte("PASS\n"), 0o600); err != nil {
		return "", err
	}
	return "PASS\n", nil
}

func initTestGitRepo(t *testing.T) string {
	t.Helper()
	dir := resolvedTestPath(t, t.TempDir())
	for _, args := range [][]string{{"init", "-q", dir}, {"-C", dir, "config", "user.email", "factory-test@example.invalid"}, {"-C", dir, "config", "user.name", "Factory Test"}} {
		cmd := exec.Command("git", args...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v: %s", args, err, output)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored.out\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-C", dir, "add", "README.md", ".gitignore"}, {"-C", dir, "commit", "-q", "-m", "initial"}} {
		cmd := exec.Command("git", args...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v: %s", args, err, output)
		}
	}
	return dir
}
