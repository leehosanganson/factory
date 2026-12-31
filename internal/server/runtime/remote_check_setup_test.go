package runtime

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/hostsandbox"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/sandbox"
)

func setupResult(t *testing.T, host *hostsandbox.Sandbox, dir string, argv ...string) restjobs.VerificationCheck {
	t.Helper()
	evidence, err := runRemoteCheckPlanIn(t.Context(), host, dir, configuredCheckPlan([][]string{argv}), "")
	check := evidence.Checks[0]
	if (err == nil) != (check.Outcome == restjobs.VerificationPassed) || !restjobs.ValidVerificationChecks(evidence.Checks) {
		t.Fatalf("check %+v: %v", check, err)
	}
	return check
}

func TestCheckSetupDocker(t *testing.T) {
	plan := configuredCheckPlan([][]string{{"cmp"}, {"make", "test"}, {"sh", "-c", "cmp a b"}, {"go", "test"}})
	evidence, _ := sandboxCheckEvidence(plan, []sandbox.CheckResult{
		{Outcome: sandbox.CheckPassed},
		{Outcome: sandbox.CheckNotCompleted, Reason: sandbox.CheckMissingTool},
		{Outcome: sandbox.CheckFailed, CheckOutput: sandbox.CheckOutput{Output: "sh: cmp: not found"}},
		{Outcome: sandbox.CheckPassed},
	})
	checks := evidence.Checks
	if checks[0].Confirmed == nil || len(*checks[0].Confirmed) != 1 || (*checks[0].Confirmed)[0] != (restjobs.CheckSetup{Program: "cmp", Environment: "sandbox"}) {
		t.Fatalf("pass: %+v", checks[0])
	}
	if checks[1].Setup == nil || *checks[1].Setup != (restjobs.CheckSetup{Program: "make", Environment: "sandbox"}) {
		t.Fatalf("missing: %+v", checks[1])
	}
	if checks[2].Setup != nil || checks[3].Confirmed == nil || (*checks[3].Confirmed)[0] != (restjobs.CheckSetup{Program: "go", Environment: "sandbox"}) {
		t.Fatalf("unverified host evidence: %+v", checks)
	}
}

func TestCheckSetupOlderController(t *testing.T) {
	for _, refusal := range []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge} {
		checks := []restjobs.VerificationCheck{
			{Name: "check-01", Outcome: restjobs.VerificationPassed, Confirmed: &[]restjobs.CheckSetup{{Program: "make", Environment: "host"}}},
			{Name: "check-02", Outcome: restjobs.VerificationFailed, Setup: &restjobs.CheckSetup{Program: "cmp", Environment: "host"}, Output: "FAIL", DurationMS: 12},
		}
		var finishes []remoteWorkerFinish
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			var finish remoteWorkerFinish
			if err := json.NewDecoder(request.Body).Decode(&finish); err != nil {
				t.Error(err)
			}
			finishes = append(finishes, finish)
			if len(finishes) == 1 {
				writer.WriteHeader(refusal)
				return
			}
			_, _ = writer.Write([]byte(`{"status":"finished"}`))
		}))
		client := &remoteWorkerClient{baseURL: server.URL, client: server.Client(), secret: "test-secret"}
		outcome := remoteWorkerFinish{Status: restjobs.StatusFailed, Evidence: remoteWorkerEvidence{Checks: checks}}
		err := client.finish(t.Context(), remoteWorkerAttempt{JobID: sandboxTestJob}, &outcome)
		server.Close()
		if err != nil || len(finishes) != 2 {
			t.Fatalf("%d: %v, %d finishes", refusal, err, len(finishes))
		}
		retry := finishes[1].Evidence.Checks
		if retry[0].Confirmed != nil || retry[1].Setup != nil || retry[1].Output != "FAIL" || retry[1].DurationMS != 12 || checks[0].Confirmed == nil || checks[1].Setup == nil {
			t.Fatalf("%d: %+v", refusal, retry)
		}
	}
}

func TestCheckSetupMakeWrapper(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	const output = "sh: line 1: cmp: command not found\nmake: *** [test-changed] Error 127"
	script := "echo '" + output + "'; exit 2"
	check := setupResult(t, nil, dir, "/bin/sh", "-c", script)
	if check.Output != output || check.Setup == nil || *check.Setup != (restjobs.CheckSetup{Program: "cmp", Environment: "host"}) {
		t.Errorf("wrapper only: %+v, setup %+v", check, check.Setup)
	}
	check = setupResult(t, nil, dir, "/bin/sh", "-c", "echo 'FAIL: TestOther'; "+script)
	if check.Setup == nil || !check.Setup.Mixed {
		t.Errorf("independent failure: %+v", check)
	}
	mustWrite(t, filepath.Join(bin, "cmp"), "#!/bin/sh\nexit 0\n", 0700)
	if check = setupResult(t, nil, dir, "/bin/sh", "-c", script); check.Setup != nil {
		t.Errorf("cmp is present: %+v", check)
	}
	if check = setupResult(t, nil, dir, "/bin/sh", "-c", "echo cmp"); check.Confirmed != nil {
		t.Errorf("unrelated pass: %+v", check)
	}
}

func TestCheckSetupMissing(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	missing := restjobs.CheckSetup{Program: "cmp", Environment: "host"}
	for _, argv := range [][]string{{"cmp"}, {"/bin/sh", "-c", "cmp a b"}, {"/bin/sh", "-c", `echo 'exec: "cmp": executable file not found in $PATH'; exit 1`}} {
		check := setupResult(t, nil, dir, argv...)
		if check.Setup == nil || *check.Setup != missing || check.Outcome != restjobs.VerificationFailed {
			t.Errorf("missing cmp: %+v", check)
		}
	}
	check := setupResult(t, nil, dir, "/bin/sh", "-c", "echo '--- FAIL: TestOther'; cmp a b")
	if check.Setup == nil || !check.Setup.Mixed || !strings.Contains(check.Output, "TestOther") {
		t.Fatalf("mixed: %+v", check)
	}
	for _, script := range []string{"exit 127", "cmpp", "echo 'maybe cmp missing'; exit 1", "exit 0"} {
		if check := setupResult(t, nil, dir, "/bin/sh", "-c", script); check.Setup != nil || check.Confirmed != nil {
			t.Errorf("uncertain: %+v", check)
		}
	}
	marker := filepath.Join(dir, "ran")
	mustWrite(t, filepath.Join(bin, "cmp"), "#!/bin/sh\necho ran > "+marker+"\n", 0700)
	check = setupResult(t, nil, dir, "/bin/sh", "-c", "echo 'sh: cmp: not found'; exit 127")
	if _, err := os.Stat(marker); !os.IsNotExist(err) || check.Setup != nil {
		t.Fatalf("lookalike: %+v, marker %v", check, err)
	}
	check = setupResult(t, nil, dir, "cmp")
	if check.Confirmed == nil || len(*check.Confirmed) != 1 || (*check.Confirmed)[0] != missing {
		t.Fatalf("pass: %+v", check)
	}
}

func TestCheckSetupShellRecovery(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	mustWrite(t, filepath.Join(dir, "Makefile"), "test:\n\t@cmp Makefile Makefile\n", 0600)
	makePath, err := exec.LookPath("make")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	want := restjobs.CheckSetup{Program: "cmp", Environment: "host"}
	shell := []string{"/bin/sh", "-c", "cmp Makefile Makefile"}
	for _, argv := range [][]string{shell, {makePath, "test"}} {
		check := setupResult(t, nil, dir, argv...)
		if check.Setup == nil || *check.Setup != want {
			t.Errorf("missing cmp via %s: %+v", argv[0], check)
		}
	}
	for _, script := range []string{"true || cmp a b", "cmp a b || true", "cmp a b\nexit 0"} {
		if check := setupResult(t, nil, dir, "/bin/sh", "-c", script); check.Confirmed != nil {
			t.Errorf("ambiguous pass: %+v", check)
		}
	}
	mustWrite(t, filepath.Join(bin, "cmp"), "#!/bin/sh\n[ \"$1\" = \"$2\" ]\n", 0700)
	if check := setupResult(t, nil, dir, "/bin/sh", "-c", "echo 'make: cmp: No such file or directory'; exit 2"); check.Setup != nil {
		t.Errorf("cmp is present: %+v", check)
	}
	check := setupResult(t, nil, dir, shell...)
	if check.Confirmed == nil || len(*check.Confirmed) != 1 || (*check.Confirmed)[0] != want {
		t.Errorf("repaired cmp: %+v", check)
	}
}

func TestCheckSetupGo(t *testing.T) {
	dir := t.TempDir()
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(goPath))
	installed := strings.TrimPrefix(runtime.Version(), "go")
	check := setupResult(t, nil, dir, "go", "version")
	if check.Confirmed == nil || (*check.Confirmed)[0].Installed != installed {
		t.Fatalf("go version: %+v", check)
	}
	check = setupResult(t, nil, dir, "/bin/sh", "-c", "go version")
	if check.Confirmed == nil || (*check.Confirmed)[0].Installed != installed {
		t.Fatalf("shell go version: %+v", check)
	}
	script := "echo 'go: go.mod requires go >= 1.99.0 (running go " + installed + "; GOTOOLCHAIN=local)'; exit 1"
	if check = setupResult(t, nil, dir, "/bin/sh", "-c", script); check.Setup != nil {
		t.Fatalf("no go.mod: %+v", check)
	}
	mustWrite(t, filepath.Join(dir, "go.mod"), "module example.org/test\n\ngo 1.99.0\n", 0600)
	check = setupResult(t, nil, dir, "/bin/sh", "-c", script)
	want := restjobs.CheckSetup{Environment: "host", Program: "go", Installed: installed, Minimum: "1.99.0"}
	if check.Setup == nil || *check.Setup != want {
		t.Fatalf("old go: %+v", check)
	}
	if check = setupResult(t, nil, dir, "/bin/sh", "-c", strings.Replace(script, installed, "1.20.1", 1)); check.Setup != nil {
		t.Fatalf("wrong version: %+v", check)
	}
}

func TestCheckSetupHostSandbox(t *testing.T) {
	home := t.TempDir()
	host := requireHostSandbox(t, hostsandbox.Config{Home: home})
	mustWrite(t, filepath.Join(home, "cmp"), "#!/bin/sh\nexit 0\n", 0700)
	t.Setenv("PATH", home)
	check := setupResult(t, host, t.TempDir(), "/bin/sh", "-c", "cmp a b")
	if check.Setup == nil || check.Setup.Environment != "sandbox" || check.Setup.Program != "cmp" {
		t.Fatalf("sandbox-only absence: %+v", check)
	}
}
