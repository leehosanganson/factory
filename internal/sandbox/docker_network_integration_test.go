package sandbox_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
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
// (netprobe serve) on its loopback. Its admin API listens only on its
// address on a control network, as the worker would reach it in Compose.
type gatewayService struct {
	image, name, label, fixtures, secret, adminAddr string
	admin                                           *gateway.AdminClient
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

	control := "factory-gateway-control-" + suffix
	dockerOK(t, nil, "network", "create", s.label, control)
	t.Cleanup(func() { dockerCleanup(t, "network", "rm", control) })
	out, err := exec.Command("docker", "network", "inspect", "--format={{(index .IPAM.Config 0).Subnet}}", control).Output()
	if err != nil {
		t.Fatalf("control network subnet: %v", err)
	}
	subnet, err := netip.ParsePrefix(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("control network subnet %q: %v", out, err)
	}
	adminIP := subnet.Addr()
	for range 10 {
		adminIP = adminIP.Next()
	}
	s.adminAddr = netip.AddrPortFrom(adminIP, 9090).String()
	mustWrite(t, filepath.Join(s.fixtures, "gateway.json"), `{"listen":":8080","admin_listen":"`+s.adminAddr+`","admin_secret_file":"/fixtures/admin-secret",`+
		`"upstreams":{"anthropic":{"base_url":"http://127.0.0.1:18080"},"openai":{"base_url":"http://127.0.0.1:18080"}},"default_max_requests":20}`, 0o600)

	user := fmt.Sprintf("--user=%d:%d", os.Getuid(), os.Getgid())
	locked := []string{"--pull=never", s.label, user, "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--volume=" + s.fixtures + ":/fixtures:ro"}
	dockerOK(t, nil, append(append([]string{"run", "--detach", "--name=" + s.name, "--network=" + control, "--ip=" + adminIP.String()}, locked...),
		"--entrypoint=/fixtures/factory", image, "gateway", "--config", "/fixtures/gateway.json")...)
	t.Cleanup(func() { dockerCleanup(t, "rm", "--force", s.name) })
	dockerOK(t, nil, append(append([]string{"run", "--detach", "--name=" + s.name + "-provider", "--network=container:" + s.name}, locked...),
		"--entrypoint=/fixtures/netprobe", image, "serve", "127.0.0.1:18080")...)
	t.Cleanup(func() { dockerCleanup(t, "rm", "--force", s.name+"-provider") })

	s.admin, err = gateway.NewAdminClient("http://"+s.adminAddr, s.secret)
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

	t.Run("sandboxes cannot reach the admin API", func(t *testing.T) {
		network := networks["a"].Name
		out, err := exec.Command("docker", "inspect", "--format={{(index .NetworkSettings.Networks \""+network+"\").IPAddress}}", s.name).Output()
		gatewayIP := strings.TrimSpace(string(out))
		if err != nil || gatewayIP == "" {
			t.Fatalf("gateway address on the attempt network: %q %v", out, err)
		}
		// The control: a wildcard listener in the gateway's network namespace,
		// as a wildcard admin_listen would be, is reachable from sandboxes.
		wildcard := s.name + "-wildcard"
		dockerOK(t, nil, "run", "--detach", "--pull=never", s.label, "--name="+wildcard, "--network=container:"+s.name, "--user=65532:65532", "--read-only", "--cap-drop=ALL",
			"--security-opt=no-new-privileges", "--volume="+s.fixtures+"/netprobe:/netprobe:ro", "--entrypoint=/netprobe", s.image, "serve", ":9191")
		t.Cleanup(func() { dockerCleanup(t, "rm", "--force", wildcard) })
		reachable := []string{s.name + ":8080", s.name + ":9191"}
		unreachable := []string{s.name + ":9090", gatewayIP + ":9090", s.adminAddr}
		var got string
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(200 * time.Millisecond) {
			got = s.probe(t, network, append(append([]string{"dial"}, reachable...), unreachable...)...)
			if strings.Contains(got, s.name+":9191=reachable\n") || time.Now().After(deadline) {
				break
			}
		}
		t.Logf("from an attempt network:\n%s", got)
		for _, target := range reachable {
			if !strings.Contains(got, target+"=reachable\n") {
				t.Errorf("from an attempt network: want %s reachable", target)
			}
		}
		for _, target := range unreachable {
			if !strings.Contains(got, target+"=unreachable\n") {
				t.Errorf("from an attempt network: want the admin API at %s unreachable", target)
			}
		}
	})

	t.Run("sandboxes have no IPv6 and cannot reach the host", func(t *testing.T) {
		host, err := net.Listen("tcp", "[::]:0")
		if err != nil {
			t.Fatalf("host listener: %v", err)
		}
		defer host.Close()
		accepted := make(chan net.Addr, 8)
		go func() {
			for {
				conn, err := host.Accept()
				if err != nil {
					return
				}
				accepted <- conn.RemoteAddr()
				conn.Close()
			}
		}()
		port := host.Addr().(*net.TCPAddr).Port
		for attempt, network := range networks {
			id, err := exec.Command("docker", "network", "inspect", "--format={{.Id}}", network.Name).Output()
			if err != nil {
				t.Fatalf("inspect network: %v", err)
			}
			bridge, err := net.InterfaceByName("br-" + string(id[:12]))
			if err != nil {
				t.Fatalf("host bridge for network %s: %v", attempt, err)
			}
			addrs, err := bridge.Addrs()
			if err != nil {
				t.Fatal(err)
			}
			// The kernel gives every bridge an IPv6 link-local address; the
			// host must have no other address on it.
			var targets []string
			for _, addr := range addrs {
				prefix, err := netip.ParsePrefix(addr.String())
				if err != nil || !prefix.Addr().Is6() || !prefix.Addr().IsLinkLocalUnicast() {
					t.Errorf("the host has address %s on network %s", addr, attempt)
					continue
				}
				targets = append(targets, netip.AddrPortFrom(prefix.Addr().WithZone("eth0"), uint16(port)).String())
			}
			got := s.probe(t, network.Name, "ipv6", "eth0")
			if got != "eth0 disable_ipv6=1 inet6=0\n" {
				t.Errorf("sandbox interface on network %s: %q, want IPv6 off and no IPv6 address", attempt, got)
			}
			if len(targets) > 0 {
				got := s.probe(t, network.Name, append([]string{"dial"}, targets...)...)
				t.Logf("network %s: host bridge %v; from the sandbox:\n%s", attempt, addrs, got)
				for _, target := range targets {
					if !strings.Contains(got, target+"=unreachable\n") {
						t.Errorf("from network %s: want %s unreachable", attempt, target)
					}
				}
			}
		}
		select {
		case from := <-accepted:
			t.Errorf("the host listener accepted a connection from %s", from)
		default:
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
