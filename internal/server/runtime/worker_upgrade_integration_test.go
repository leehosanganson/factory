package runtime

import (
	"encoding/json"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/leehosanganson/factory/workers"
)

// A person upgrades a Worker, goes back, and then goes back to a much older one. The tickets go on each time with the
// files they have, and each run keeps the versions that did it.
func TestPostgresWorkerUpgradeAndBack(t *testing.T) {
	f := newWorkerPrograms(t)
	today, err := workers.Load(map[string]string{"linux": "linux", "darwin": "mac"}[goruntime.GOOS])
	if err != nil {
		t.Fatal(err)
	}
	const before, after = "2.1.358", "2.2.7"
	newer := f.withProfileVersion("77.0.0")

	f.agent(before)
	stop := f.startWorker(f.factory)
	f.waitForAgentVersion()
	f.chooseModel()
	first, one := f.work("", "first task")
	stop()

	f.agent(after)
	stop = f.startWorker(newer)
	f.waitForAgentVersion()
	_, two := f.work(first, "second task")
	second, three := f.work("", "third task")
	stop()

	f.agent(before)
	stop = f.startWorker(f.factory)
	f.waitForAgentVersion()
	_, four := f.work(first, "fourth task")
	_, five := f.work(second, "fifth task")
	stop()

	f.startWorker(f.older(olderWorker))
	_, six := f.work(first, "sixth task")

	f.wantFiles(first, "first task", "second task", "fourth task", "sixth task")
	f.wantFiles(second, "third task", "fifth task")
	for i, want := range []struct {
		ticket, job string
		run         programRun
	}{
		{first, one, programRun{"succeeded", today.Version, before}},
		{first, two, programRun{"succeeded", "77.0.0", after}},
		{second, three, programRun{"succeeded", "77.0.0", after}},
		{first, four, programRun{"succeeded", today.Version, before}},
		{second, five, programRun{"succeeded", today.Version, before}},
		// This one is from before Workers said their versions.
		{first, six, programRun{"succeeded", "", ""}},
	} {
		if run, text := f.run(want.ticket, want.job); run != want.run {
			t.Errorf("run %d: %+v, want %+v: %s", i+1, run, want.run, text)
		}
	}
}

// withProfileVersion builds today's program with another version in the descriptions of the Workers, as a release does.
func (f *workerPrograms) withProfileVersion(version string) string {
	f.t.Helper()
	replace := map[string]string{}
	for kind, file := range map[string]string{"linux": "../../../workers/linux/worker.json", "mac": "../../../workers/mac/worker.json"} {
		path, err := filepath.Abs(file)
		if err != nil {
			f.t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		var description map[string]any
		if err != nil || json.Unmarshal(data, &description) != nil {
			f.t.Fatalf("%s: %v", path, err)
		}
		description["version"] = version
		replace[path] = f.writeJSON(kind+"-description.json", description)
	}
	program := filepath.Join(f.root, "newer", "factory")
	f.command(nil, "go", "build", "-overlay", f.writeJSON("overlay.json", map[string]any{"Replace": replace}), "-o", program, "github.com/leehosanganson/factory/cmd/factory")
	return program
}

// waitForAgentVersion waits until a Worker that just started knows the version of its agent. A run before that has none.
func (f *workerPrograms) waitForAgentVersion() {
	f.t.Helper()
	asked := filepath.Join(f.root, "asked")
	f.waitFor("the question for the agent's version", func() (bool, []byte) { return os.Remove(asked) == nil, nil })
	// The Worker still has to read the answer, and a claim from before that has to end.
	time.Sleep(3 * time.Second)
}
