package sandbox_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/leehosanganson/factory/internal/sandbox"
)

// The test binary doubles as a fake docker CLI: when FACTORY_FAKE_DOCKER_DIR
// is set, it records its arguments there and plays one container whose
// behavior FACTORY_FAKE_DOCKER_MODE selects. Containers are files under
// containers/, named by ID and holding one label per line.
func TestMain(m *testing.M) {
	if dir := os.Getenv("FACTORY_FAKE_DOCKER_DIR"); dir != "" {
		os.Exit(fakeDocker(dir, os.Getenv("FACTORY_FAKE_DOCKER_MODE"), os.Args[1:]))
	}
	os.Exit(m.Run())
}

const testImage = "registry.example:5000/factory/sandbox-helper@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeImageOrigin fills in the format as Docker does. The file has the label and the digests, each on its own line.
func fakeImageOrigin(path, format string) int {
	label, digests, _ := strings.Cut(strings.TrimSuffix(readFile(path), "\n"), "\n")
	functions := template.FuncMap{"join": strings.Join, "json": func(value any) (string, error) { data, err := json.Marshal(value); return string(data), err }}
	image := map[string]any{"Config": map[string]any{"Labels": map[string]string{"factory.agents": label}}, "RepoDigests": strings.Fields(digests)}
	if err := template.Must(template.New("").Funcs(functions).Parse(format)).Execute(os.Stdout, image); err != nil {
		return 1
	}
	return 0
}

func fakeDocker(dir, mode string, args []string) int {
	appendLine(filepath.Join(dir, "calls"), strings.Join(args, " "))
	containers := filepath.Join(dir, "containers")
	switch args[0] {
	case "run":
		return fakeRun(dir, mode, args[1:])
	case "network":
		return fakeNetwork(dir, mode, args[1:])
	case "info":
		data, err := os.ReadFile(filepath.Join(dir, "info.json"))
		if err != nil {
			data = []byte(hostInfo)
		}
		os.Stdout.Write(data)
		return 0
	case "version":
		if mode == "daemon-down" {
			fmt.Fprintln(os.Stderr, "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?")
			return 1
		}
		fmt.Println("29.0.0")
		return 0
	case "image":
		// image inspect --format=... IMAGE
		if mode == "notes" && strings.Contains(args[2], "factory.working-notes") {
			fmt.Println("1")
			return 0
		}
		if mode == "steps" && strings.Contains(args[2], "factory.ticket-steps") {
			fmt.Println("1")
			return 0
		}
		if strings.Contains(args[2], "factory.agents") {
			return fakeImageOrigin(filepath.Join(dir, "image-origin"), strings.TrimPrefix(args[2], "--format="))
		}
		if _, err := os.Stat(filepath.Join(dir, "image-present")); err != nil {
			fmt.Fprintln(os.Stderr, "Error response from daemon: No such image")
			return 1
		}
		digest := strings.TrimSpace(readFile(filepath.Join(dir, "image-present")))
		fmt.Println("sha256:" + strings.Repeat("f", 64) + " registry.example:5000/factory/sandbox-helper@" + digest)
		return 0
	case "pull":
		if mode == "pull-fails" {
			fmt.Fprintln(os.Stderr, "Error response from daemon: pull access denied")
			return 1
		}
		_, digest, _ := strings.Cut(args[len(args)-1], "@")
		appendLine(filepath.Join(dir, "image-present"), digest)
		return 0
	case "kill":
		id := fakeContainerID(args[len(args)-1])
		if _, err := os.Stat(filepath.Join(containers, id)); err != nil {
			fmt.Fprintln(os.Stderr, "Error response from daemon: No such container")
			return 1
		}
		if slices.Contains(args, "--signal=TERM") {
			appendLine(filepath.Join(containers, id+".stopped"), "stopped")
			return 0
		}
		appendLine(filepath.Join(containers, id+".killed"), "killed")
		return 0
	case "ps":
		var want []string
		for _, arg := range args[1:] {
			if label, ok := strings.CutPrefix(arg, "--filter=label="); ok {
				want = append(want, label)
			}
		}
		entries, _ := os.ReadDir(containers)
		for _, entry := range entries {
			if filepath.Ext(entry.Name()) != "" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(containers, entry.Name()))
			if err != nil {
				continue
			}
			labels := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(want) > 0 && !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(labels, w) }) {
				fmt.Println(entry.Name())
			}
		}
		return 0
	case "rm":
		for _, id := range args[2:] {
			_ = os.Remove(filepath.Join(containers, id))
			_ = os.Remove(filepath.Join(containers, id+".killed"))
			_ = os.Remove(filepath.Join(containers, id+".stopped"))
		}
		if mode == "rm-reports-gone" {
			fmt.Fprintln(os.Stderr, "Error response from daemon: No such container")
			return 1
		}
		return 0
	}
	fmt.Fprintln(os.Stderr, "fake docker: unknown command", args[0])
	return 2
}

// fakeNetwork plays docker network. Networks are directories under networks/
// holding their labels, their checked properties, and one file per connected
// container. A network that was not created through it answers inspect by
// its name: "missing", "external", "hostaddr", or "ipv6" in the name make it
// unsafe.
func fakeNetwork(dir, mode string, args []string) int {
	networks := filepath.Join(dir, "networks")
	name := args[len(args)-1]
	switch args[0] {
	case "create":
		if mode == "pool-exhausted" {
			fmt.Fprintln(os.Stderr, "Error response from daemon: could not find an available, non-overlapping IPv4 address pool among the defaults to assign to the network")
			return 1
		}
		var labels []string
		props := map[string]string{"internal": "false", "ipv6": "false", "inhibit_ipv4": "<no value>"}
		for _, arg := range args[1 : len(args)-1] {
			switch {
			case strings.HasPrefix(arg, "--label="):
				labels = append(labels, strings.TrimPrefix(arg, "--label="))
			case arg == "--internal":
				props["internal"] = "true"
			case arg == "--opt=com.docker.network.bridge.inhibit_ipv4=true":
				props["inhibit_ipv4"] = "true"
			}
		}
		if mode == "network-ipv6" {
			props["ipv6"] = "true"
		}
		if err := os.MkdirAll(filepath.Join(networks, name, "endpoints"), 0o700); err != nil {
			return 125
		}
		mustWriteFake(filepath.Join(networks, name, "labels"), strings.Join(labels, "\n")+"\n")
		mustWriteFake(filepath.Join(networks, name, "props"), "internal="+props["internal"]+" ipv6="+props["ipv6"]+" inhibit_ipv4="+props["inhibit_ipv4"])
		return 0
	case "connect":
		// network connect NETWORK CONTAINER
		network, container := args[1], args[2]
		if mode == "connect-fails" {
			fmt.Fprintln(os.Stderr, "Error response from daemon: No such container:", container)
			return 1
		}
		if _, err := os.Stat(filepath.Join(networks, network)); err != nil {
			fmt.Fprintln(os.Stderr, "Error response from daemon: network", network, "not found")
			return 1
		}
		mustWriteFake(filepath.Join(networks, network, "endpoints", container), "")
		return 0
	case "disconnect":
		// network disconnect --force NETWORK CONTAINER
		if err := os.Remove(filepath.Join(networks, args[len(args)-2], "endpoints", name)); err != nil {
			fmt.Fprintln(os.Stderr, "Error response from daemon: container is not connected")
			return 1
		}
		return 0
	case "rm":
		endpoints, err := os.ReadDir(filepath.Join(networks, name, "endpoints"))
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error response from daemon: network", name, "not found")
			return 1
		}
		if len(endpoints) > 0 || mode == "network-rm-fails" {
			fmt.Fprintln(os.Stderr, "Error response from daemon: error while removing network: network", name, "has active endpoints")
			return 1
		}
		_ = os.RemoveAll(filepath.Join(networks, name))
		return 0
	case "ls":
		var want []string
		bridgeOnly := false
		for _, arg := range args[1:] {
			if label, ok := strings.CutPrefix(arg, "--filter=label="); ok {
				want = append(want, label)
			}
			bridgeOnly = bridgeOnly || arg == "--filter=driver=bridge"
		}
		if bridgeOnly {
			for i := range 3 {
				fmt.Printf("%012d\n", i)
			}
		}
		entries, _ := os.ReadDir(networks)
		for _, entry := range entries {
			labels := strings.Split(strings.TrimSpace(readFile(filepath.Join(networks, entry.Name(), "labels"))), "\n")
			if !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(labels, w) }) {
				fmt.Println(entry.Name())
			}
		}
		return 0
	case "inspect":
		format := args[1]
		if _, err := os.Stat(filepath.Join(networks, name)); err == nil {
			if strings.Contains(format, ".Containers") {
				endpoints, _ := os.ReadDir(filepath.Join(networks, name, "endpoints"))
				for _, endpoint := range endpoints {
					fmt.Println(endpoint.Name())
				}
				return 0
			}
			fmt.Println(readFile(filepath.Join(networks, name, "props")))
			return 0
		}
		switch {
		case strings.Contains(name, "missing"), strings.HasPrefix(name, "factory-sbx-"):
			fmt.Fprintln(os.Stderr, "Error response from daemon: network", name, "not found")
			return 1
		case strings.Contains(name, "external"):
			fmt.Println("internal=false ipv6=false inhibit_ipv4=true")
		case strings.Contains(name, "hostaddr"):
			fmt.Println("internal=true ipv6=false inhibit_ipv4=<no value>")
		case strings.Contains(name, "ipv6"):
			fmt.Println("internal=true ipv6=true inhibit_ipv4=true")
		default:
			fmt.Println("internal=true ipv6=false inhibit_ipv4=true")
		}
		return 0
	}
	fmt.Fprintln(os.Stderr, "fake docker: unknown network command", args[0])
	return 2
}

func readFile(path string) string {
	data, _ := os.ReadFile(path)
	return string(data)
}

func mustWriteFake(path, content string) {
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		panic(err)
	}
}

func fakeRun(dir, mode string, args []string) int {
	appendLine(filepath.Join(dir, "run-args"), strings.Join(args, "\n"))
	appendLine(filepath.Join(dir, "cli-proxy"), os.Getenv("HTTPS_PROXY"))
	var name, jobID string
	var labels []string
	var generation int64
	for _, arg := range args {
		switch {
		case strings.HasPrefix(arg, "--name="):
			name = strings.TrimPrefix(arg, "--name=")
		case strings.HasPrefix(arg, "--label="):
			labels = append(labels, strings.TrimPrefix(arg, "--label="))
		case strings.HasPrefix(arg, "--job-id="):
			jobID = strings.TrimPrefix(arg, "--job-id=")
		case strings.HasPrefix(arg, "--generation="):
			generation, _ = strconv.ParseInt(strings.TrimPrefix(arg, "--generation="), 10, 64)
		case strings.HasPrefix(arg, "--env="):
			// The docker CLI copies a name-only --env from its own environment.
			name := strings.TrimPrefix(arg, "--env=")
			appendLine(filepath.Join(dir, "container-env"), name+"="+os.Getenv(name))
		case strings.HasPrefix(arg, "--env-file="):
			// The docker CLI reads an env file's NAME=value lines itself.
			path := strings.TrimPrefix(arg, "--env-file=")
			info, err := os.Stat(path)
			if err != nil {
				return 125
			}
			appendLine(filepath.Join(dir, "env-files"), path+" "+info.Mode().Perm().String())
			data, err := os.ReadFile(path)
			if err != nil {
				return 125
			}
			for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
				appendLine(filepath.Join(dir, "container-env"), line)
			}
		}
	}
	container := filepath.Join(dir, "containers", fakeContainerID(name))
	if err := os.WriteFile(container, []byte(strings.Join(labels, "\n")+"\n"), 0o600); err != nil {
		return 125
	}
	if mode != "leftover" && mode != "oversize" {
		// --rm: the daemon removes the container once it exits.
		defer os.Remove(container)
		defer os.Remove(container + ".killed")
		defer os.Remove(container + ".stopped")
	}
	if mode == "stall-stdin" {
		return waitKilled(container)
	}
	work, err := os.MkdirTemp(dir, "work-")
	if err != nil {
		return 125
	}
	input, err := sandbox.ReadBundle(os.Stdin, sandbox.Header{Kind: sandbox.FrameSnapshot, JobID: jobID, Generation: generation}, sandbox.SnapshotLimits(), work)
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper: bad snapshot:", err)
		return 1
	}
	result := filepath.Join(work, "result")
	listing := ""
	for _, f := range input.Files {
		listing += f.Path + "\n"
	}
	if err := os.MkdirAll(filepath.Join(result, "logs"), 0o700); err != nil {
		return 1
	}
	if err := os.WriteFile(filepath.Join(result, "logs", "run.txt"), []byte(listing), 0o600); err != nil {
		return 1
	}
	var frame bytes.Buffer
	if err := sandbox.WriteBundle(&frame, sandbox.Header{Kind: sandbox.FrameResult, JobID: jobID, Generation: generation}, result, sandbox.ResultLimits()); err != nil {
		return 1
	}
	switch mode {
	case "ok", "rm-reports-gone":
		os.Stdout.Write(frame.Bytes())
		return 0
	case "fail", "leftover":
		os.Stdout.Write(frame.Bytes())
		fmt.Fprintln(os.Stderr, "helper: harness failed\x1b[31m")
		return 3
	case "truncate":
		os.Stdout.Write(frame.Bytes()[:frame.Len()/2])
		return 0
	case "trickle":
		os.Stdout.Write(frame.Bytes()[:10])
		return waitKilled(container)
	case "stop-returns", "stop-damaged", "old-helper":
		// SIGTERM reaches the helper: a current one hands back its result, an
		// older one dies of it.
		if status := waitMarked(container, ".stopped"); status != 0 {
			return status
		}
		switch mode {
		case "stop-returns":
			os.Stdout.Write(frame.Bytes())
		case "stop-damaged":
			os.Stdout.Write(frame.Bytes()[:frame.Len()/2])
		default:
			return 143
		}
		return 0
	case "oversize":
		os.Stdout.Write(make([]byte, 128<<20))
		return 0
	default:
		return waitKilled(container)
	}
}

// waitKilled blocks until docker kill marks the container, as a container
// that never exits on its own would.
func waitKilled(container string) int { return waitMarked(container, ".killed") }

// waitMarked blocks until docker kill leaves mark, which it returns 0 for, or
// ends the container, which has exit status 137.
func waitMarked(container, mark string) int {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(container + ".killed"); err == nil {
			return 137
		}
		if _, err := os.Stat(container + mark); err == nil {
			return 0
		}
		time.Sleep(5 * time.Millisecond)
	}
	return 1
}

func fakeContainerID(name string) string {
	sum := sha256.Sum256([]byte(name))
	return hex.EncodeToString(sum[:])
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

// fakeDockerSetup points a config at the fake docker in mode and returns the
// fake's state directory.
func fakeDockerSetup(t *testing.T, mode string) (sandbox.DockerConfig, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "containers"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_FAKE_DOCKER_DIR", dir)
	t.Setenv("FACTORY_FAKE_DOCKER_MODE", mode)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return sandbox.DockerConfig{Binary: binary, Image: testImage}, dir
}

func newDocker(t *testing.T, cfg sandbox.DockerConfig) *sandbox.Docker {
	t.Helper()
	d, err := sandbox.NewDocker(cfg)
	if err != nil {
		t.Fatalf("NewDocker: %v", err)
	}
	return d
}

func fakeContainers(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, "containers"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == "" {
			names = append(names, entry.Name())
		}
	}
	return names
}

func fakeCalls(t *testing.T, dir, command string) int {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(dir, "calls"))
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, command+" ") {
			count++
		}
	}
	return count
}

// An image is pinned by a registry digest or by its local image ID, which
// Docker's classic image store needs for an image that was never pushed.
func TestNewDockerRequiresImagePinnedByDigestOrID(t *testing.T) {
	digest := "@sha256:" + strings.Repeat("a", 64)
	for _, image := range []string{
		"",
		"factory-sandbox-helper",
		"factory-sandbox-helper:local",
		"factory-sandbox-helper@sha256:abc",
		"factory-sandbox-helper@sha256:" + strings.Repeat("A", 64),
		"factory-sandbox-helper@sha512:" + strings.Repeat("a", 128),
		"-factory" + digest,
		"--privileged" + digest,
		"factory sandbox" + digest,
		"sha256:" + strings.Repeat("a", 63),
		"sha256:" + strings.Repeat("A", 64),
		strings.Repeat("a", 64),
		"sha256:" + strings.Repeat("a", 64) + "x",
	} {
		if _, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image}); err == nil {
			t.Errorf("NewDocker accepted image %q", image)
		}
	}
	for _, image := range []string{
		"factory-sandbox-helper" + digest,
		"factory-sandbox-helper:local" + digest,
		testImage,
		"sha256:" + strings.Repeat("a", 64),
	} {
		if _, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image}); err != nil {
			t.Errorf("NewDocker refused image %q: %v", image, err)
		}
	}
}

func TestNewDockerRefusesNegativeOrImpossibleLimits(t *testing.T) {
	for _, cfg := range []sandbox.DockerConfig{
		{Image: testImage, MemoryBytes: -1},
		{Image: testImage, ScratchBytes: -1},
		{Image: testImage, CPUs: -0.5},
		{Image: testImage, PIDs: -1},
		{Image: testImage, RunTimeout: -time.Second},
		{Image: testImage, IdleTimeout: -time.Second},
		// The scratch tmpfs counts against memory, so it must leave room.
		{Image: testImage, MemoryBytes: 1 << 30, ScratchBytes: 1 << 30},
		{Image: testImage, MemoryBytes: 1 << 30},
	} {
		if _, err := sandbox.NewDocker(cfg); err == nil {
			t.Errorf("NewDocker accepted %+v", cfg)
		}
	}
}

func TestDockerRunsLockedDownContainerAndReturnsResult(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	cfg.Runtime, cfg.WorkerID = "runsc", "worker-a"
	project := t.TempDir()
	mustWrite(t, filepath.Join(project, "src", "main.go"), "package main\n", 0o644)
	job := testJob
	job.CheckDeadline = time.Unix(1, 0)
	bundle, err := sandbox.Run(context.Background(), newDocker(t, cfg), job, treeFiles(t, project), t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(bundle.Dir, "logs", "run.txt")); err != nil || string(got) != "src/main.go\n" {
		t.Fatalf("result log = %q, %v", got, err)
	}

	data, err := os.ReadFile(filepath.Join(dir, "run-args"))
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Split(strings.TrimSpace(string(data)), "\n")
	run := ""
	for _, arg := range args {
		if name, ok := strings.CutPrefix(arg, "--name=factory-sandbox-"); ok {
			run = name
		}
	}
	if len(run) != 16 {
		t.Fatalf("container name has no 16-character run ID: %q", args)
	}
	want := []string{
		"--interactive", "--rm", "--pull=never",
		"--runtime=runsc",
		"--name=factory-sandbox-" + run,
		"--label=factory.sandbox=true",
		"--label=factory.sandbox.worker=worker-a",
		"--label=factory.sandbox.job=" + testJob.ID,
		"--label=factory.sandbox.generation=3",
		"--label=factory.sandbox.run=" + run,
		"--user=65532:65532",
		"--read-only",
		"--tmpfs=/work:rw,nosuid,nodev,size=2147483648,mode=0700,uid=65532,gid=65532",
		"--cap-drop=ALL",
		"--security-opt=no-new-privileges",
		"--network=none",
		"--env=FACTORY_CHECK_DEADLINE=1970-01-01T00:00:01Z",
		"--sysctl=net.ipv6.conf.all.disable_ipv6=1",
		"--ipc=private",
		"--pids-limit=256",
		"--memory=4294967296",
		"--memory-swap=4294967296",
		"--cpus=1",
		"--log-driver=none",
		testImage,
		"--job-id=" + testJob.ID,
		"--generation=3",
	}
	if !slices.Equal(args, want) {
		t.Fatalf("docker run arguments:\n got %q\nwant %q", args, want)
	}
	if remaining := fakeContainers(t, dir); len(remaining) != 0 {
		t.Fatalf("containers left behind: %v", remaining)
	}
}

func TestDockerAppliesConfiguredLimits(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	cfg.MemoryBytes, cfg.ScratchBytes, cfg.CPUs, cfg.PIDs = 512<<20, 64<<20, 0.5, 32
	if _, err := sandbox.Run(context.Background(), newDocker(t, cfg), testJob, nil, t.TempDir()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "run-args"))
	args := strings.Split(strings.TrimSpace(string(data)), "\n")
	for _, want := range []string{"--memory=536870912", "--memory-swap=536870912", "--cpus=0.5", "--pids-limit=32"} {
		if !slices.Contains(args, want) {
			t.Errorf("docker run arguments lack %q: %q", want, args)
		}
	}
	// No runtime or worker set: the daemon's default runtime, no worker label.
	if slices.ContainsFunc(args, func(arg string) bool {
		return strings.HasPrefix(arg, "--runtime") || strings.HasPrefix(arg, "--label=factory.sandbox.worker")
	}) {
		t.Errorf("docker run arguments name a runtime or worker that was not configured: %q", args)
	}
	if !slices.ContainsFunc(args, func(arg string) bool { return strings.Contains(arg, ",size=67108864,") }) {
		t.Errorf("docker run arguments lack the scratch size: %q", args)
	}
}

func TestDockerRefusesJobIDUnsafeForLabels(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	d := newDocker(t, cfg)
	for _, id := range []string{"", "a=b", "a b", "-job", "a,b", strings.Repeat("a", 65)} {
		if handle, err := d.Start(context.Background(), sandbox.Job{ID: id}, bytes.NewReader(nil)); err == nil {
			handle.Cleanup()
			t.Errorf("Start accepted job ID %q", id)
		}
	}
	if _, err := d.Start(context.Background(), sandbox.Job{ID: "job", Generation: -1}, bytes.NewReader(nil)); err == nil {
		t.Error("Start accepted a negative generation")
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("docker ran for a refused job: %v", err)
	}
}

func TestDockerFailsRunOnNonZeroExitEvenWithValidResult(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "fail")
	staging := t.TempDir()
	_, err := sandbox.Run(context.Background(), newDocker(t, cfg), testJob, nil, staging)
	if err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Fatalf("Run error = %v, want the exit status", err)
	}
	if strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("error carries control characters from the sandbox: %q", err)
	}
	assertEmptyDir(t, staging)
	if remaining := fakeContainers(t, dir); len(remaining) != 0 {
		t.Fatalf("containers left behind: %v", remaining)
	}
}

func TestDockerFailsRunOnTruncatedResult(t *testing.T) {
	cfg, _ := fakeDockerSetup(t, "truncate")
	staging := t.TempDir()
	if _, err := sandbox.Run(context.Background(), newDocker(t, cfg), testJob, nil, staging); !errors.Is(err, sandbox.ErrMalformed) {
		t.Fatalf("Run error = %v, want %v", err, sandbox.ErrMalformed)
	}
	assertEmptyDir(t, staging)
}

func TestDockerFailsRunOnOversizedResult(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "oversize")
	staging := t.TempDir()
	if _, err := sandbox.Run(context.Background(), newDocker(t, cfg), testJob, nil, staging); !errors.Is(err, sandbox.ErrLimit) {
		t.Fatalf("Run error = %v, want %v", err, sandbox.ErrLimit)
	}
	assertEmptyDir(t, staging)
	if remaining := fakeContainers(t, dir); len(remaining) != 0 {
		t.Fatalf("containers left behind: %v", remaining)
	}
}

func TestDockerCancelKillsContainerAndCleanupIsIdempotent(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "hang")
	handle, err := newDocker(t, cfg).Start(context.Background(), testJob, snapshotFrame(t))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	handle.Cancel()
	handle.Cancel()
	if stream, err := handle.Wait(context.Background()); !errors.Is(err, sandbox.ErrCanceled) || stream != nil {
		t.Fatalf("Wait after Cancel = %v, %v; want %v", stream, err, sandbox.ErrCanceled)
	}
	if fakeCalls(t, dir, "kill") == 0 {
		t.Fatal("Cancel did not run docker kill")
	}
	for range 2 {
		if err := handle.Cleanup(); err != nil {
			t.Fatalf("Cleanup: %v", err)
		}
	}
	if remaining := fakeContainers(t, dir); len(remaining) != 0 {
		t.Fatalf("containers left behind: %v", remaining)
	}
}

func TestDockerWaitStopsContainerWhenContextEnds(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "hang")
	handle, err := newDocker(t, cfg).Start(context.Background(), testJob, snapshotFrame(t))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := handle.Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait error = %v, want %v", err, context.DeadlineExceeded)
	}
	if err := handle.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if fakeCalls(t, dir, "kill") == 0 || len(fakeContainers(t, dir)) != 0 {
		t.Fatalf("container was not killed and removed: %d kills, %v", fakeCalls(t, dir, "kill"), fakeContainers(t, dir))
	}
}

func TestDockerStopsRunAfterRunTimeout(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "hang")
	cfg.RunTimeout = 200 * time.Millisecond
	staging := t.TempDir()
	if _, err := sandbox.Run(context.Background(), newDocker(t, cfg), testJob, nil, staging); !errors.Is(err, sandbox.ErrTimeout) {
		t.Fatalf("Run error = %v, want %v", err, sandbox.ErrTimeout)
	}
	assertEmptyDir(t, staging)
	if remaining := fakeContainers(t, dir); len(remaining) != 0 {
		t.Fatalf("containers left behind: %v", remaining)
	}
}

func TestDockerStopsRunWhenResultStreamStalls(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "trickle")
	cfg.IdleTimeout = 200 * time.Millisecond
	if _, err := sandbox.Run(context.Background(), newDocker(t, cfg), testJob, nil, t.TempDir()); !errors.Is(err, sandbox.ErrTimeout) {
		t.Fatalf("Run error = %v, want %v", err, sandbox.ErrTimeout)
	}
	if remaining := fakeContainers(t, dir); len(remaining) != 0 {
		t.Fatalf("containers left behind: %v", remaining)
	}
}

func TestDockerStartFailsAndCleansUpWhenSnapshotIsNotRead(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 4<<20)
	t.Run("context ends", func(t *testing.T) {
		cfg, dir := fakeDockerSetup(t, "stall-stdin")
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		if handle, err := newDocker(t, cfg).Start(ctx, testJob, bytes.NewReader(big)); !errors.Is(err, context.DeadlineExceeded) || handle != nil {
			t.Fatalf("Start = %v, %v; want %v", handle, err, context.DeadlineExceeded)
		}
		if remaining := fakeContainers(t, dir); len(remaining) != 0 {
			t.Fatalf("containers left behind: %v", remaining)
		}
	})
	t.Run("stream idle", func(t *testing.T) {
		cfg, dir := fakeDockerSetup(t, "stall-stdin")
		cfg.IdleTimeout = 200 * time.Millisecond
		if handle, err := newDocker(t, cfg).Start(context.Background(), testJob, bytes.NewReader(big)); !errors.Is(err, sandbox.ErrTimeout) || handle != nil {
			t.Fatalf("Start = %v, %v; want %v", handle, err, sandbox.ErrTimeout)
		}
		if remaining := fakeContainers(t, dir); len(remaining) != 0 {
			t.Fatalf("containers left behind: %v", remaining)
		}
	})
}

// A sandboxed Worker pings the daemon to tell whether it can take jobs.
func TestDockerPingFailsWhileTheDaemonIsDown(t *testing.T) {
	for mode, wantErr := range map[string]bool{"ok": false, "daemon-down": true} {
		cfg, dir := fakeDockerSetup(t, mode)
		err := newDocker(t, cfg).Ping(context.Background())
		if (err != nil) != wantErr || fakeCalls(t, dir, "version") != 1 {
			t.Fatalf("%s: Ping = %v after %d version calls", mode, err, fakeCalls(t, dir, "version"))
		}
	}
	missing := sandbox.DockerConfig{Binary: filepath.Join(t.TempDir(), "docker"), Image: testImage}
	if err := newDocker(t, missing).Ping(context.Background()); err == nil {
		t.Fatal("Ping succeeded without a docker CLI")
	}
}

func TestDockerStartFailsWhenDockerIsMissing(t *testing.T) {
	cfg := sandbox.DockerConfig{Binary: filepath.Join(t.TempDir(), "docker"), Image: testImage}
	if handle, err := newDocker(t, cfg).Start(context.Background(), testJob, snapshotFrame(t)); err == nil || handle != nil {
		t.Fatalf("Start = %v, %v; want an error", handle, err)
	}
}

func TestDockerCleanupRemovesOnlyThisRunsContainer(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "leftover")
	decoys := map[string]string{
		// Same job and attempt, another run.
		strings.Repeat("1", 64): "factory.sandbox=true\nfactory.sandbox.job=" + testJob.ID + "\nfactory.sandbox.generation=3\nfactory.sandbox.run=0000000000000000\n",
		// Same job, another attempt, no run label.
		strings.Repeat("2", 64): "factory.sandbox=true\nfactory.sandbox.job=" + testJob.ID + "\nfactory.sandbox.generation=2\n",
		// Not a sandbox container at all.
		strings.Repeat("3", 64): "com.example.app=web\n",
	}
	for id, labels := range decoys {
		mustWrite(t, filepath.Join(dir, "containers", id), labels, 0o600)
	}
	if _, err := sandbox.Run(context.Background(), newDocker(t, cfg), testJob, nil, t.TempDir()); err == nil {
		t.Fatal("Run succeeded although the container exited non-zero")
	}
	remaining := fakeContainers(t, dir)
	slices.Sort(remaining)
	want := []string{strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64)}
	if !slices.Equal(remaining, want) {
		t.Fatalf("containers after cleanup = %v, want only the decoys %v", remaining, want)
	}
	if fakeCalls(t, dir, "rm") != 1 {
		t.Fatalf("docker rm ran %d times, want once", fakeCalls(t, dir, "rm"))
	}
}

func TestDockerCleanupToleratesContainerAlreadyGone(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "rm-reports-gone")
	handle, err := newDocker(t, cfg).Start(context.Background(), testJob, snapshotFrame(t))
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := handle.Wait(context.Background()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	// The run removed itself; a leftover that vanishes while rm reports it
	// missing must still count as removed.
	id := strings.Repeat("4", 64)
	mustWrite(t, filepath.Join(dir, "containers", id), strings.Join([]string{"factory.sandbox=true", "factory.sandbox.job=" + testJob.ID, "factory.sandbox.generation=3", "factory.sandbox.run=" + runID(t, dir)}, "\n")+"\n", 0o600)
	for range 2 {
		if err := handle.Cleanup(); err != nil {
			t.Fatalf("Cleanup: %v", err)
		}
	}
	if remaining := fakeContainers(t, dir); len(remaining) != 0 {
		t.Fatalf("containers left behind: %v", remaining)
	}
}

func runID(t *testing.T, dir string) string {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(dir, "run-args"))
	for _, arg := range strings.Split(string(data), "\n") {
		if label, ok := strings.CutPrefix(arg, "--label=factory.sandbox.run="); ok {
			return label
		}
	}
	t.Fatal("no run label recorded")
	return ""
}

var testGateway = sandbox.GatewayAccess{URL: "http://factory-model-gateway:8080", Token: "fxgw_0123456789abcdef01234567_" + strings.Repeat("ab", 32)}

func TestDockerAttachesGatewayNetworkWithOnlyGatewayEnvironment(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	// The worker's own keys must never reach the container.
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-worker-real-key")
	t.Setenv("OPENAI_API_KEY", "sk-openai-worker-real-key")
	t.Setenv("CODEX_API_KEY", "sk-codex-worker-real-key")
	t.Setenv("GEMINI_API_KEY", "AIza-gemini-worker-real-key")
	job := testJob
	job.Gateway = testGateway
	job.Gateway.Network = "factory-gateway-net"
	if _, err := sandbox.Run(context.Background(), newDocker(t, cfg), job, nil, t.TempDir()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if fakeCalls(t, dir, "network") != 1 {
		t.Errorf("Start did not check the network once")
	}
	data, _ := os.ReadFile(filepath.Join(dir, "run-args"))
	args := strings.Split(strings.TrimSpace(string(data)), "\n")
	network := slices.Index(args, "--network=factory-gateway-net")
	if network < 0 || slices.Contains(args, "--network=none") {
		t.Fatalf("docker run arguments lack the gateway network: %q", args)
	}
	wantEnv := []string{"--env=ANTHROPIC_BASE_URL", "--env=ANTHROPIC_API_KEY", "--env=OPENAI_BASE_URL", "--env=OPENAI_API_KEY", "--env=GOOGLE_GEMINI_BASE_URL", "--env=GEMINI_API_KEY"}
	if got := args[network+1 : network+1+len(wantEnv)]; !slices.Equal(got, wantEnv) {
		t.Errorf("environment flags after the network = %q, want %q", got, wantEnv)
	}
	var envFlags []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "--env") || strings.HasPrefix(arg, "-e") {
			envFlags = append(envFlags, arg)
		}
		if strings.Contains(arg, testGateway.Token) {
			t.Errorf("the token is on the docker command line: %q", arg)
		}
	}
	if !slices.Equal(envFlags, wantEnv) {
		t.Errorf("environment flags = %q, want exactly %q", envFlags, wantEnv)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "container-env"))
	want := "ANTHROPIC_BASE_URL=http://factory-model-gateway:8080/anthropic\n" +
		"ANTHROPIC_API_KEY=" + testGateway.Token + "\n" +
		"OPENAI_BASE_URL=http://factory-model-gateway:8080/openai/v1\n" +
		"OPENAI_API_KEY=" + testGateway.Token + "\n" +
		"GOOGLE_GEMINI_BASE_URL=http://factory-model-gateway:8080/google\n" +
		"GEMINI_API_KEY=" + testGateway.Token + "\n"
	if string(env) != want {
		t.Fatalf("container environment:\n got %q\nwant %q", env, want)
	}
}

func TestDockerRefusesGatewayMismatchAndNetworksThatAreNotInternal(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	d := newDocker(t, cfg)
	for _, network := range []string{"", "none", "host", "bridge", "-net", "container:abc", "a b", strings.Repeat("n", 129), "factory-external-net", "factory-hostaddr-net", "factory-ipv6-net", "factory-missing-net"} {
		job := testJob
		job.Gateway = testGateway
		job.Gateway.Network = network
		if handle, err := d.Start(context.Background(), job, bytes.NewReader(nil)); err == nil {
			handle.Cleanup()
			t.Errorf("Start accepted network %q", network)
		}
	}
	for _, access := range []sandbox.GatewayAccess{
		{},
		{URL: testGateway.URL},
		{Token: testGateway.Token},
		{URL: "ftp://gateway:8080", Token: testGateway.Token},
		{URL: "http://user:pass@gateway:8080", Token: testGateway.Token},
		{URL: "http://gateway:8080/path", Token: testGateway.Token},
		{URL: "http://gateway:8080?x=1", Token: testGateway.Token},
		{URL: "http://gateway:8080", Token: "two words"},
		{URL: "http://gateway:8080", Token: "line\nbreak"},
	} {
		job := testJob
		job.Gateway = access
		job.Gateway.Network = "factory-gateway-net"
		if handle, err := d.Start(context.Background(), job, bytes.NewReader(nil)); err == nil {
			handle.Cleanup()
			t.Errorf("Start accepted gateway access %+v", access)
		}
	}
	if fakeCalls(t, dir, "run") != 0 {
		t.Fatal("docker ran a container for a refused network or gateway")
	}
}

func TestNewDockerRefusesUnsafeRuntimeWorkerAndGatewayNames(t *testing.T) {
	for name, cfg := range map[string]sandbox.DockerConfig{
		"runtime flag":      {Runtime: "--privileged"},
		"runtime space":     {Runtime: "run sc"},
		"worker equals":     {WorkerID: "a=b"},
		"worker comma":      {WorkerID: "a,b"},
		"worker too long":   {WorkerID: strings.Repeat("w", 65)},
		"gateway flag":      {Gateway: "-gateway"},
		"gateway container": {Gateway: "container:abc"},
	} {
		cfg.Image = testImage
		if _, err := sandbox.NewDocker(cfg); err == nil {
			t.Errorf("NewDocker accepted %s: %+v", name, cfg)
		}
	}
	if _, err := sandbox.NewDocker(sandbox.DockerConfig{Image: testImage, Runtime: "runsc", WorkerID: "worker-a.1", Gateway: "factory-model-gateway"}); err != nil {
		t.Errorf("NewDocker refused a valid runtime, worker, and gateway: %v", err)
	}
}

// In login mode the container gets the gateway only as an HTTPS proxy and the
// operator's login by name: the docker CLI copies each value from the
// worker's environment, so none is on the command line.
func TestDockerPassesAnOperatorLoginByNameWithTheGatewayAsAProxy(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	const login = "sk-ant-oat01-operator-login-value"
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", login)
	t.Setenv("HTTPS_PROXY", "http://corporate-proxy:3128")
	job := testJob
	job.Gateway = testGateway
	job.Gateway.Network = "factory-gateway-net"
	job.LoginEnv = []string{"CLAUDE_CODE_OAUTH_TOKEN"}
	if _, err := sandbox.Run(context.Background(), newDocker(t, cfg), job, nil, t.TempDir()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "run-args"))
	var envFlags []string
	for _, arg := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.HasPrefix(arg, "--env") || strings.HasPrefix(arg, "-e") {
			envFlags = append(envFlags, arg)
		}
		if strings.Contains(arg, login) || strings.Contains(arg, testGateway.Token) {
			t.Errorf("a secret is on the docker command line: %q", arg)
		}
	}
	if len(envFlags) != 2 || !strings.HasPrefix(envFlags[0], "--env-file=") || envFlags[1] != "--env=CLAUDE_CODE_OAUTH_TOKEN" {
		t.Errorf("environment flags = %q, want an env file and the login's name", envFlags)
	}
	// The proxy reaches the container from a private file the docker CLI
	// reads, so the CLI's own proxy stays the worker's.
	if proxy, _ := os.ReadFile(filepath.Join(dir, "cli-proxy")); string(proxy) != "http://corporate-proxy:3128\n" {
		t.Errorf("the docker CLI's own HTTPS_PROXY = %q, want the worker's", proxy)
	}
	files, _ := os.ReadFile(filepath.Join(dir, "env-files"))
	path, mode, _ := strings.Cut(strings.TrimSpace(string(files)), " ")
	if mode != "-rw-------" {
		t.Errorf("env file %q has mode %q, want private", path, mode)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("env file %q left after the run: %v", path, err)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "container-env"))
	want := "HTTPS_PROXY=http://factory:" + testGateway.Token + "@factory-model-gateway:8080\n" +
		"CLAUDE_CODE_OAUTH_TOKEN=" + login + "\n"
	if string(env) != want {
		t.Fatalf("container environment:\n got %q\nwant %q", env, want)
	}
}

func TestDockerRefusesAnUnsafeLoginOrOneWithoutTheGateway(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	d := newDocker(t, cfg)
	for _, names := range [][]string{{"PATH"}, {"HTTPS_PROXY"}, {"FACTORY_TOKEN"}, {"bad name"}} {
		job := testJob
		job.Gateway = testGateway
		job.Gateway.Network = "factory-gateway-net"
		job.LoginEnv = names
		if handle, err := d.Start(context.Background(), job, bytes.NewReader(nil)); err == nil {
			handle.Cleanup()
			t.Errorf("Start accepted login %q", names)
		}
	}
	job := testJob
	job.LoginEnv = []string{"ANTHROPIC_API_KEY"}
	if handle, err := d.Start(context.Background(), job, bytes.NewReader(nil)); err == nil {
		handle.Cleanup()
		t.Error("Start accepted a login without gateway access")
	}
	if fakeCalls(t, dir, "run") != 0 {
		t.Fatal("docker ran a container for a refused login")
	}
}

// stopDocker runs a job in the fake docker mode and stops it once its
// container is running, with grace to hand back its result.
func stopDocker(t *testing.T, mode string, grace time.Duration) (bundle sandbox.Bundle, dir string, err error) {
	t.Helper()
	cfg, dir := fakeDockerSetup(t, mode)
	stop := make(chan struct{})
	go func() {
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if work, _ := filepath.Glob(filepath.Join(dir, "work-*", "result", "logs", "run.txt")); len(work) > 0 {
				break
			}
		}
		close(stop)
	}()
	staging := t.TempDir()
	bundle, err = sandbox.RunStoppable(context.Background(), stop, grace, newDocker(t, cfg), testJob, nil, staging)
	if err != nil {
		assertEmptyDir(t, staging)
	}
	if left := fakeContainers(t, dir); len(left) != 0 {
		t.Errorf("containers left behind: %v", left)
	}
	return bundle, dir, err
}

func TestDockerStopReturnsTheResultTheHelperHandsBack(t *testing.T) {
	bundle, dir, err := stopDocker(t, "stop-returns", 20*time.Second)
	if err != nil {
		t.Fatalf("RunStoppable: %v", err)
	}
	if len(bundle.Files) != 1 || bundle.Files[0].Path != "logs/run.txt" {
		t.Fatalf("files = %+v", bundle.Files)
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	if !strings.Contains(string(calls), "kill --signal=TERM factory-") || strings.Contains(string(calls), "--signal=KILL") {
		t.Fatalf("docker calls = %s, want only a SIGTERM", calls)
	}
}

func TestDockerStopWithoutAUsableResultLosesTheWork(t *testing.T) {
	for mode, grace := range map[string]time.Duration{
		"hang":         200 * time.Millisecond, // never answers the stop
		"old-helper":   20 * time.Second,
		"stop-damaged": 20 * time.Second,
	} {
		t.Run(mode, func(t *testing.T) {
			started := time.Now()
			_, dir, err := stopDocker(t, mode, grace)
			if !errors.Is(err, sandbox.ErrWorkLost) {
				t.Fatalf("error = %v, want %v", err, sandbox.ErrWorkLost)
			}
			if elapsed := time.Since(started); elapsed > 15*time.Second {
				t.Errorf("the stop took %s", elapsed)
			}
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if killed := strings.Contains(string(calls), "--signal=KILL"); mode == "hang" && !killed {
				t.Errorf("a run that did not answer was not killed: %s", calls)
			}
		})
	}
}
