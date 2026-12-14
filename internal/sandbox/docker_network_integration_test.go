package sandbox_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/gateway"
	"github.com/leehosanganson/factory/internal/sandbox"
)

// gatewayService is `factory gateway` running as a container from the helper
// image, with the factory binary and netprobe mounted in, and a fake provider
// (netprobe serve) on its loopback.
type gatewayService struct {
	image, name, label, fixtures, secret string
	admin                                *gateway.AdminClient
}

func buildLinux(t *testing.T, pkg, out string) {
	t.Helper()
	build := exec.Command("go", "build", "-trimpath", "-o", out, pkg)
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", pkg, err, output)
	}
}

func startGatewayService(t *testing.T, image string) *gatewayService {
	t.Helper()
	suffix := randomHex(t)
	s := &gatewayService{image: image, name: "factory-gateway-itest-" + suffix, label: "--label=factory.sandbox.test=" + suffix, fixtures: t.TempDir(), secret: randomHex(t) + randomHex(t) + randomHex(t)}
	buildLinux(t, "../../cmd/factory", filepath.Join(s.fixtures, "factory"))
	buildLinux(t, "./testdata/netprobe", filepath.Join(s.fixtures, "netprobe"))
	mustWrite(t, filepath.Join(s.fixtures, "admin-secret"), s.secret, 0o600)
	mustWrite(t, filepath.Join(s.fixtures, "gateway.json"), `{"listen":":8080","admin_listen":":9090","admin_secret_file":"/fixtures/admin-secret",`+
		`"upstreams":{"anthropic":{"base_url":"http://127.0.0.1:18080"},"openai":{"base_url":"http://127.0.0.1:18080"}},"default_max_requests":20}`, 0o600)

	user := fmt.Sprintf("--user=%d:%d", os.Getuid(), os.Getgid())
	locked := []string{"--pull=never", s.label, user, "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--volume=" + s.fixtures + ":/fixtures:ro"}
	dockerOK(t, nil, append(append([]string{"run", "--detach", "--name=" + s.name, "--publish=127.0.0.1::9090"}, locked...),
		"--entrypoint=/fixtures/factory", image, "gateway", "--config", "/fixtures/gateway.json")...)
	t.Cleanup(func() { dockerCleanup(t, "rm", "--force", s.name) })
	dockerOK(t, nil, append(append([]string{"run", "--detach", "--name=" + s.name + "-provider", "--network=container:" + s.name}, locked...),
		"--entrypoint=/fixtures/netprobe", image, "serve", "127.0.0.1:18080")...)
	t.Cleanup(func() { dockerCleanup(t, "rm", "--force", s.name+"-provider") })

	out, err := exec.Command("docker", "port", s.name, "9090/tcp").Output()
	if err != nil {
		t.Fatalf("docker port: %v", err)
	}
	s.admin, err = gateway.NewAdminClient("http://"+strings.Fields(string(out))[0], s.secret)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		health, err := s.admin.Health(context.Background())
		if err == nil && health.Status == "ok" {
			break
		}
		if time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", s.name).CombinedOutput()
			t.Fatalf("the gateway did not become healthy: %v\n%s", err, logs)
		}
	}
	return s
}

// probe runs netprobe in a locked-down container on network.
func (s *gatewayService) probe(t *testing.T, network string, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", append([]string{"run", "--rm", "--pull=never", s.label, "--network=" + network, "--user=65532:65532", "--read-only", "--cap-drop=ALL",
		"--security-opt=no-new-privileges", "--volume=" + s.fixtures + "/netprobe:/netprobe:ro", "--entrypoint=/netprobe", s.image}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("netprobe %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// TestDockerIntegrationAttemptNetworks runs the model gateway as a container
// and gives two attempts their own networks: each reaches the gateway and is
// billed to its own per-grant key, and neither reaches the other.
func TestDockerIntegrationAttemptNetworks(t *testing.T) {
	image := integrationImage(t)
	s := startGatewayService(t, image)
	suffix := randomHex(t)
	worker := "itest-" + suffix
	d, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, MemoryBytes: 256 << 20, ScratchBytes: 64 << 20, PIDs: 64, RunTimeout: 2 * time.Minute, WorkerID: worker, Gateway: s.name})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	networks := map[string]*sandbox.Network{}
	for _, attempt := range []string{"a", "b"} {
		network, err := d.CreateNetwork(ctx, "net-"+attempt+"-"+suffix, 1)
		if err != nil {
			t.Fatalf("CreateNetwork: %v", err)
		}
		t.Cleanup(func() {
			if err := network.Remove(); err != nil {
				t.Errorf("remove network: %v", err)
			}
		})
		networks[attempt] = network
	}

	hash := func(value string) string { sum := sha256.Sum256([]byte(value)); return hex.EncodeToString(sum[:]) }
	var secrets []string
	t.Run("each attempt reaches the gateway with its own key", func(t *testing.T) {
		for attempt, network := range networks {
			key := "sk-fake-" + attempt + "-" + randomHex(t) + randomHex(t)
			job := sandbox.Job{ID: "attempt-" + attempt + "-" + suffix, Generation: 1}
			t.Cleanup(func() { assertNoJobContainers(t, job) })
			issued, err := s.admin.Issue(ctx, gateway.GrantRequest{JobID: job.ID, Generation: 1, Providers: []gateway.Provider{gateway.Anthropic, gateway.OpenAI}, TTLSeconds: 300,
				Keys: map[gateway.Provider]string{gateway.Anthropic: key, gateway.OpenAI: key}})
			if err != nil {
				t.Fatalf("Issue: %v", err)
			}
			secrets = append(secrets, key, issued.Token)
			job.Gateway = sandbox.GatewayAccess{Network: network.Name, URL: "http://" + s.name + ":8080", Token: issued.Token}
			bundle, err := sandbox.Run(ctx, d, job, t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatalf("Run on network %s: %v", network.Name, err)
			}
			if err := s.admin.Revoke(ctx, issued.Token); err != nil {
				t.Fatalf("Revoke: %v", err)
			}
			for _, file := range []string{"gateway-anthropic.txt", "gateway-openai.txt"} {
				data, err := os.ReadFile(filepath.Join(bundle.Dir, "logs", file))
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("attempt %s logs/%s:\n%s", attempt, file, data)
				status, body, _ := strings.Cut(string(data), "\n")
				var reply struct {
					FakeUpstream bool   `json:"fake_upstream"`
					KeySHA256    string `json:"key_sha256"`
				}
				if status != "status=200" || json.Unmarshal([]byte(body), &reply) != nil || !reply.FakeUpstream || reply.KeySHA256 != hash(key) {
					t.Errorf("attempt %s %s: want a 200 from the fake provider that got this attempt's key; got %q", attempt, file, data)
				}
			}
		}
	})

	t.Run("attempts cannot reach each other", func(t *testing.T) {
		listener := "factory-netprobe-" + suffix
		dockerOK(t, nil, "run", "--detach", "--pull=never", s.label, "--name="+listener, "--network="+networks["b"].Name, "--user=65532:65532", "--read-only", "--cap-drop=ALL",
			"--security-opt=no-new-privileges", "--volume="+s.fixtures+"/netprobe:/netprobe:ro", "--entrypoint=/netprobe", image, "serve", ":7000")
		t.Cleanup(func() { dockerCleanup(t, "rm", "--force", listener) })
		out, err := exec.Command("docker", "inspect", "--format={{(index .NetworkSettings.Networks \""+networks["b"].Name+"\").IPAddress}}", listener).Output()
		ip := strings.TrimSpace(string(out))
		if err != nil || ip == "" {
			t.Fatalf("listener address: %q %v", out, err)
		}
		for attempt, network := range networks {
			id, err := exec.Command("docker", "network", "inspect", "--format={{.Id}}", network.Name).Output()
			if err != nil {
				t.Fatalf("inspect network: %v", err)
			}
			bridge, err := net.InterfaceByName("br-" + string(id[:12]))
			if err != nil {
				t.Fatalf("host bridge for network %s: %v", attempt, err)
			}
			if addrs, err := bridge.Addrs(); err != nil || len(addrs) != 0 {
				t.Errorf("the host has an address on network %s: %v %v", attempt, addrs, err)
			}
		}
		gatewayAddr, nameAddr, ipAddr := s.name+":8080", listener+":7000", ip+":7000"
		fromA := s.probe(t, networks["a"].Name, "dial", gatewayAddr, nameAddr, ipAddr)
		fromB := s.probe(t, networks["b"].Name, "dial", gatewayAddr, nameAddr, ipAddr)
		t.Logf("from network a:\n%sfrom network b:\n%s", fromA, fromB)
		for _, want := range []string{gatewayAddr + "=reachable", nameAddr + "=unreachable", ipAddr + "=unreachable"} {
			if !strings.Contains(fromA, want+"\n") {
				t.Errorf("from network a: want %s", want)
			}
		}
		for _, want := range []string{gatewayAddr + "=reachable", nameAddr + "=reachable", ipAddr + "=reachable"} {
			if !strings.Contains(fromB, want+"\n") {
				t.Errorf("from network b (control): want %s", want)
			}
		}
	})

	t.Run("sweep removes only this worker's leftovers", func(t *testing.T) {
		other, err := sandbox.NewDocker(sandbox.DockerConfig{Image: image, WorkerID: worker + "-other", Gateway: s.name})
		if err != nil {
			t.Fatal(err)
		}
		leftovers := map[*sandbox.Docker]string{d: worker, other: worker + "-other"}
		for docker, id := range leftovers {
			network, err := docker.CreateNetwork(ctx, "sweep-"+suffix, 1)
			if err != nil {
				t.Fatalf("CreateNetwork: %v", err)
			}
			t.Cleanup(func() { _ = network.Remove() })
			name := "factory-sandbox-sweep-" + id
			dockerOK(t, nil, "run", "--detach", "--pull=never", s.label, "--label=factory.sandbox=true", "--label=factory.sandbox.worker="+id, "--name="+name,
				"--network="+network.Name, "--user=65532:65532", "--read-only", "--cap-drop=ALL", "--volume="+s.fixtures+"/netprobe:/netprobe:ro", "--entrypoint=/netprobe", image, "serve", ":7000")
			t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", name).Run() })
		}
		count := func(id string) (int, int) {
			containers, _ := exec.Command("docker", "ps", "--all", "--quiet", "--filter=label=factory.sandbox.worker="+id).Output()
			networks, _ := exec.Command("docker", "network", "ls", "--quiet", "--filter=label=factory.sandbox.worker="+id).Output()
			return len(strings.Fields(string(containers))), len(strings.Fields(string(networks)))
		}
		for range 2 {
			if err := d.Sweep(ctx); err != nil {
				t.Fatalf("Sweep: %v", err)
			}
		}
		// This worker's attempt networks a and b were leftovers too.
		if containers, networks := count(worker); containers != 0 || networks != 0 {
			t.Errorf("after the sweep this worker still has %d containers and %d networks", containers, networks)
		}
		if containers, networks := count(worker + "-other"); containers != 1 || networks != 1 {
			t.Errorf("the sweep touched another worker's leftovers: %d containers and %d networks remain, want 1 and 1", containers, networks)
		}
		if err := other.Sweep(ctx); err != nil {
			t.Fatalf("Sweep of the other worker: %v", err)
		}
		if containers, networks := count(worker + "-other"); containers != 0 || networks != 0 {
			t.Errorf("the other worker's sweep left %d containers and %d networks", containers, networks)
		}
	})

	t.Run("preflight passes", func(t *testing.T) {
		report, err := sandbox.Preflight(ctx, sandbox.DockerConfig{Image: image, WorkerID: worker, Gateway: s.name}, sandbox.PreflightOptions{
			CheckGateway: func(ctx context.Context) error { _, err := s.admin.Health(ctx); return err },
		})
		if err != nil {
			t.Fatalf("Preflight: %v", err)
		}
		t.Logf("preflight: server=%s runtime=%q default=%s gvisor=%v rootless=%v bridge_networks=%d address_pools=%d", report.ServerVersion, report.Runtime, report.DefaultRuntime, report.GVisor, report.Rootless, report.BridgeNetworks, report.AddressPools)
		for _, warning := range report.Warnings {
			t.Logf("preflight warning: %s", warning)
		}
	})

	logs, err := exec.Command("docker", "logs", s.name).CombinedOutput()
	if err != nil {
		t.Fatalf("docker logs: %v", err)
	}
	t.Logf("gateway log:\n%s", logs)
	for _, secret := range append(secrets, s.secret) {
		if strings.Contains(string(logs), secret) {
			t.Error("the gateway log holds a key, token, or the admin secret")
		}
	}
	if got := strings.Count(string(logs), "issued grant"); got != 2 {
		t.Errorf("gateway log has %d issued grants, want 2", got)
	}
}
