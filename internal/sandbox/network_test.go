package sandbox_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

func fakeNetworks(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(dir, "networks"))
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func fakeEndpoints(t *testing.T, dir, network string) []string {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(dir, "networks", network, "endpoints"))
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// addFakeNetwork adds a network the worker did not create in this test, with
// labels and connected containers.
func addFakeNetwork(t *testing.T, dir, name string, labels []string, endpoints ...string) {
	t.Helper()
	mustWrite(t, filepath.Join(dir, "networks", name, "labels"), strings.Join(labels, "\n")+"\n", 0o600)
	mustWrite(t, filepath.Join(dir, "networks", name, "props"), "internal=true ipv6=false inhibit_ipv4=true", 0o600)
	if err := os.MkdirAll(filepath.Join(dir, "networks", name, "endpoints"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range endpoints {
		mustWrite(t, filepath.Join(dir, "networks", name, "endpoints", endpoint), "", 0o600)
	}
}

func fakeCallLines(t *testing.T, dir, prefix string) []string {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(dir, "calls"))
	var lines []string
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, prefix) {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestCreateNetworkIsInternalLabelledAndJoinedOnlyByTheGateway(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	cfg.WorkerID, cfg.Gateway = "worker-a", "factory-model-gateway"
	d := newDocker(t, cfg)
	network, err := d.CreateNetwork(context.Background(), testJob.ID, 3)
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	run, ok := strings.CutPrefix(network.Name, "factory-sbx-")
	if !ok || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(run) {
		t.Fatalf("network name = %q, want factory-sbx-<16 hex>", network.Name)
	}
	want := "network create --driver=bridge --internal --ipv6=false --opt=com.docker.network.bridge.inhibit_ipv4=true" +
		" --label=factory.sandbox=true --label=factory.sandbox.worker=worker-a --label=factory.sandbox.job=" + testJob.ID +
		" --label=factory.sandbox.generation=3 --label=factory.sandbox.run=" + run + " " + network.Name
	if got := fakeCallLines(t, dir, "network create"); !slices.Equal(got, []string{want}) {
		t.Fatalf("network create calls:\n got %q\nwant %q", got, want)
	}
	if got := fakeCallLines(t, dir, "network connect"); !slices.Equal(got, []string{"network connect " + network.Name + " factory-model-gateway"}) {
		t.Fatalf("network connect calls = %q, want the network then the gateway container", got)
	}
	if got := fakeEndpoints(t, dir, network.Name); !slices.Equal(got, []string{"factory-model-gateway"}) {
		t.Fatalf("network endpoints = %v, want only the gateway", got)
	}

	job := testJob
	job.Gateway = testGateway
	job.Gateway.Network = network.Name
	if _, err := sandbox.Run(context.Background(), d, job, t.TempDir(), t.TempDir()); err != nil {
		t.Fatalf("Run on the attempt network: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "run-args"))
	if !slices.Contains(strings.Split(string(data), "\n"), "--network="+network.Name) {
		t.Fatalf("the run did not join the attempt network: %q", data)
	}

	for range 2 {
		if err := network.Remove(); err != nil {
			t.Fatalf("Remove: %v", err)
		}
	}
	if left := fakeNetworks(t, dir); len(left) != 0 {
		t.Fatalf("networks left behind: %v", left)
	}
	if got := fakeCallLines(t, dir, "network disconnect"); !slices.Equal(got, []string{"network disconnect --force " + network.Name + " factory-model-gateway"}) {
		t.Fatalf("network disconnect calls = %q, want the gateway once", got)
	}
}

func TestCreateNetworkRemovesTheNetworkWhenAStepFails(t *testing.T) {
	for _, mode := range []string{"connect-fails", "network-ipv6"} {
		t.Run(mode, func(t *testing.T) {
			cfg, dir := fakeDockerSetup(t, mode)
			cfg.Gateway = "factory-model-gateway"
			if network, err := newDocker(t, cfg).CreateNetwork(context.Background(), testJob.ID, 3); err == nil || network != nil {
				t.Fatalf("CreateNetwork = %v, %v; want an error", network, err)
			}
			if left := fakeNetworks(t, dir); len(left) != 0 {
				t.Fatalf("networks left behind: %v", left)
			}
		})
	}
}

func TestCreateNetworkReportsAddressPoolExhaustion(t *testing.T) {
	cfg, _ := fakeDockerSetup(t, "pool-exhausted")
	cfg.Gateway = "factory-model-gateway"
	_, err := newDocker(t, cfg).CreateNetwork(context.Background(), testJob.ID, 3)
	if !errors.Is(err, sandbox.ErrAddressPool) || !strings.Contains(err.Error(), "default-address-pools") {
		t.Fatalf("CreateNetwork error = %v, want %v with the daemon setting to raise", err, sandbox.ErrAddressPool)
	}
}

func TestCreateNetworkRefusesBadInputBeforeDocker(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	if _, err := newDocker(t, cfg).CreateNetwork(context.Background(), testJob.ID, 3); err == nil {
		t.Error("CreateNetwork without a gateway container succeeded")
	}
	cfg.Gateway = "factory-model-gateway"
	d := newDocker(t, cfg)
	for _, id := range []string{"", "a=b", "-job", strings.Repeat("a", 65)} {
		if _, err := d.CreateNetwork(context.Background(), id, 1); err == nil {
			t.Errorf("CreateNetwork accepted job ID %q", id)
		}
	}
	if _, err := d.CreateNetwork(context.Background(), "job", -1); err == nil {
		t.Error("CreateNetwork accepted a negative generation")
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("docker ran for refused input: %v", err)
	}
}

func TestNetworkRemoveFailsWhileTheNetworkRemains(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	cfg.Gateway = "factory-model-gateway"
	network, err := newDocker(t, cfg).CreateNetwork(context.Background(), testJob.ID, 3)
	if err != nil {
		t.Fatalf("CreateNetwork: %v", err)
	}
	t.Setenv("FACTORY_FAKE_DOCKER_MODE", "network-rm-fails")
	if err := network.Remove(); err == nil {
		t.Fatal("Remove reported success although the network remains")
	}
	t.Setenv("FACTORY_FAKE_DOCKER_MODE", "ok")
	if err := network.Remove(); err != nil || len(fakeNetworks(t, dir)) != 0 {
		t.Fatalf("Remove on retry = %v, networks %v", err, fakeNetworks(t, dir))
	}
}

func TestSweepRemovesOnlyThisWorkersLeftovers(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	cfg.WorkerID, cfg.Gateway = "worker-a", "factory-model-gateway"
	mine := []string{"factory.sandbox=true", "factory.sandbox.worker=worker-a", "factory.sandbox.job=job-1", "factory.sandbox.generation=1", "factory.sandbox.run=0000000000000001"}
	other := []string{"factory.sandbox=true", "factory.sandbox.worker=worker-b", "factory.sandbox.job=job-1", "factory.sandbox.generation=1", "factory.sandbox.run=0000000000000002"}
	unlabelled := []string{"factory.sandbox=true", "factory.sandbox.job=job-1", "factory.sandbox.generation=1", "factory.sandbox.run=0000000000000003"}
	containers := map[string][]string{strings.Repeat("1", 64): mine, strings.Repeat("2", 64): other, strings.Repeat("3", 64): unlabelled, strings.Repeat("4", 64): {"factory.sandbox.worker=worker-a"}}
	for id, labels := range containers {
		mustWrite(t, filepath.Join(dir, "containers", id), strings.Join(labels, "\n")+"\n", 0o600)
	}
	addFakeNetwork(t, dir, "factory-sbx-0000000000000001", mine, "factory-model-gateway", "factory-sandbox-0000000000000001")
	addFakeNetwork(t, dir, "factory-sbx-0000000000000005", mine)
	addFakeNetwork(t, dir, "factory-sbx-0000000000000002", other, "factory-model-gateway")
	addFakeNetwork(t, dir, "factory-sbx-0000000000000003", unlabelled)
	addFakeNetwork(t, dir, "app-net", []string{"factory.sandbox.worker=worker-a"})

	d := newDocker(t, cfg)
	for range 2 {
		if err := d.Sweep(context.Background()); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
	}
	remaining := fakeContainers(t, dir)
	slices.Sort(remaining)
	if want := []string{strings.Repeat("2", 64), strings.Repeat("3", 64), strings.Repeat("4", 64)}; !slices.Equal(remaining, want) {
		t.Errorf("containers after sweep = %v, want %v", remaining, want)
	}
	if got, want := fakeNetworks(t, dir), []string{"app-net", "factory-sbx-0000000000000002", "factory-sbx-0000000000000003"}; !slices.Equal(got, want) {
		t.Errorf("networks after sweep = %v, want %v", got, want)
	}
	if got := fakeEndpoints(t, dir, "factory-sbx-0000000000000002"); !slices.Equal(got, []string{"factory-model-gateway"}) {
		t.Errorf("sweep disconnected the gateway from another worker's network: %v", got)
	}
}

func TestSweepNeedsTheWorkerID(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	if err := newDocker(t, cfg).Sweep(context.Background()); err == nil {
		t.Fatal("Sweep without a worker ID succeeded")
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("docker ran for a sweep without a worker ID: %v", err)
	}
}

func TestSweepStopsWhenTheCallerCancels(t *testing.T) {
	cfg, dir := fakeDockerSetup(t, "ok")
	cfg.WorkerID = "worker-a"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := newDocker(t, cfg).Sweep(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Sweep with a canceled context = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("docker ran for a canceled sweep: %v", err)
	}
}
