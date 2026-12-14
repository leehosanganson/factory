package sandbox_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/internal/sandbox"
)

// TestDockerIntegrationReachesOnlyTheGateway runs the model gateway and a
// sandbox on a new internal network. The sandbox's probe harness calls both
// gateway routes with its token and reports what it can reach and which
// environment it got.
func TestDockerIntegrationReachesOnlyTheGateway(t *testing.T) {
	jobID := "gateway-" + randomHex(t)
	gw := startGateway(t, jobID)
	name, token, realKey := gw.network, gw.token, gw.realKey
	image := integrationImage(t)

	d, job := dockerIntegration(t)
	job.ID = jobID
	job.Gateway = sandbox.GatewayAccess{Network: name, URL: "http://model-gateway:8080", Token: token}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	bundle, err := sandbox.Run(ctx, d, job, nil, t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := map[string]string{}
	for _, file := range []string{"run.txt", "gateway-anthropic.txt", "gateway-openai.txt"} {
		data, err := os.ReadFile(filepath.Join(bundle.Dir, "logs", file))
		if err != nil {
			t.Fatal(err)
		}
		results[file] = string(data)
		t.Logf("logs/%s from the sandbox:\n%s", file, data)
	}
	for _, file := range []string{"gateway-anthropic.txt", "gateway-openai.txt"} {
		status, body, _ := strings.Cut(results[file], "\n")
		var reply struct {
			FakeUpstream bool `json:"fake_upstream"`
			SawRealKey   bool `json:"saw_real_key"`
			SawToken     bool `json:"saw_token"`
		}
		if status != "status=200" || json.Unmarshal([]byte(body), &reply) != nil || !reply.FakeUpstream || !reply.SawRealKey || reply.SawToken {
			t.Errorf("%s: want a 200 from the fake provider that saw the real key and not the token; got %q", file, results[file])
		}
	}
	for _, want := range []string{"network=unreachable\n", "dns=unresolvable\n", "uid=65532\n", "rootfs=read-only\n"} {
		if !strings.Contains(results["run.txt"], want) {
			t.Errorf("sandbox report lacks %q", want)
		}
	}

	// The container's environment is the image's own plus the gateway's six
	// names; the key appears in no value, and the API keys are the token.
	allowed := map[string]bool{"HOME": true, "HOSTNAME": true, "ANTHROPIC_BASE_URL": true, "ANTHROPIC_API_KEY": true, "OPENAI_BASE_URL": true, "OPENAI_API_KEY": true, "GOOGLE_GEMINI_BASE_URL": true, "GEMINI_API_KEY": true}
	var imageEnv []string
	out, err := exec.Command("docker", "image", "inspect", "--format={{json .Config.Env}}", image).Output()
	if err != nil || json.Unmarshal(out, &imageEnv) != nil {
		t.Fatalf("inspect image environment: %v", err)
	}
	for _, entry := range imageEnv {
		name, _, _ := strings.Cut(entry, "=")
		allowed[name] = true
	}
	env := map[string]string{}
	for _, line := range strings.Split(results["run.txt"], "\n") {
		if entry, ok := strings.CutPrefix(line, "env."); ok {
			name, sum, _ := strings.Cut(entry, "=")
			env[name] = sum
			if !allowed[name] {
				t.Errorf("the sandbox has an unexpected environment variable %s", name)
			}
		}
	}
	hash := func(value string) string { sum := sha256.Sum256([]byte(value)); return hex.EncodeToString(sum[:]) }
	if env["ANTHROPIC_API_KEY"] != hash(token) || env["OPENAI_API_KEY"] != hash(token) || env["GEMINI_API_KEY"] != hash(token) {
		t.Errorf("the sandbox's API key variables are not the gateway token")
	}
	if slices.Contains(slices.Collect(maps.Values(env)), hash(realKey)) {
		t.Errorf("an environment value in the sandbox is the real key")
	}
	for file, content := range results {
		if strings.Contains(content, realKey) || strings.Contains(content, token) {
			t.Errorf("logs/%s holds the real key or the token", file)
		}
	}

	// docker logs copies the container's standard error to its own; the
	// container's standard output holds only the token line.
	var stderr bytes.Buffer
	logs := exec.Command("docker", "logs", name)
	logs.Stderr = &stderr
	if _, err := logs.Output(); err != nil {
		t.Fatalf("docker logs: %v", err)
	}
	t.Logf("gateway log:\n%s", stderr.String())
	if !strings.Contains(stderr.String(), "job="+job.ID+" generation=1") || strings.Count(stderr.String(), "status=200") != 2 {
		t.Errorf("gateway log lacks two forwarded requests for the job")
	}
	if strings.Contains(stderr.String(), realKey) || strings.Contains(stderr.String(), token) {
		t.Errorf("gateway log holds the real key or the token")
	}
}

// gatewayFixture is a model gateway on its own internal network, which a
// sandbox joins to reach it as http://model-gateway:8080.
type gatewayFixture struct {
	network string
	token   string
	realKey string
}

// startGateway runs testdata/gateway-fixture, built here and run from the
// helper image (same base, no extra image), on a new internal network, with a
// fake provider on its own loopback. Its token is for jobID's first attempt.
// The network and the gateway's container have the same name.
func startGateway(t *testing.T, jobID string) gatewayFixture {
	t.Helper()
	return runGatewayFixture(t, jobID, false)
}

// startTunnelGateway is startGateway with a tunnel grant, whose tunnels all
// reach the fixture's fake TLS provider.
func startTunnelGateway(t *testing.T, jobID string) gatewayFixture {
	t.Helper()
	return runGatewayFixture(t, jobID, true)
}

func runGatewayFixture(t *testing.T, jobID string, tunnel bool) gatewayFixture {
	t.Helper()
	image := integrationImage(t)
	suffix := randomHex(t)
	name := "factory-gateway-test-" + suffix
	label := "--label=factory.sandbox.test=" + suffix
	realKey := "sk-fake-provider-key-" + randomHex(t) + randomHex(t)

	fixture := filepath.Join(t.TempDir(), "gateway-fixture")
	fixtureArgs := []string{"--job-id=" + jobID, "--generation=1"}
	if tunnel {
		fixtureArgs = append(fixtureArgs, "--tunnel")
	}
	// The fixture uses the gateway's end-to-end build, for its tunnel hook.
	build := exec.Command("go", "build", "-trimpath", "-tags=e2efake", "-o", fixture, "./testdata/gateway-fixture")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build gateway fixture: %v\n%s", err, out)
	}

	dockerOK(t, nil, "network", "create", "--internal", "--opt=com.docker.network.bridge.inhibit_ipv4=true", label, name)
	t.Cleanup(func() { dockerCleanup(t, "network", "rm", name) })
	// The host has no address on the network, so with no route out of it
	// the sandbox has no way to the host.
	networkID, err := exec.Command("docker", "network", "inspect", "--format={{.Id}}", name).Output()
	if err != nil {
		t.Fatalf("inspect network: %v", err)
	}
	bridge, err := net.InterfaceByName("br-" + string(networkID[:12]))
	if err != nil {
		t.Fatalf("host bridge for the network: %v", err)
	}
	if addrs, err := bridge.Addrs(); err != nil || len(addrs) != 0 {
		t.Fatalf("the host has an address on the gateway network: %v %v", addrs, err)
	}
	run := []string{
		"run", "--detach", "--pull=never", "--name=" + name, label,
		"--network=" + name, "--network-alias=model-gateway",
		"--user=65532:65532", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges",
		"--env=FIXTURE_UPSTREAM_KEY", "--volume=" + fixture + ":/gateway-fixture:ro", "--entrypoint=/gateway-fixture",
		image,
	}
	dockerOK(t, []string{"FIXTURE_UPSTREAM_KEY=" + realKey}, append(run, fixtureArgs...)...)
	t.Cleanup(func() { dockerCleanup(t, "rm", "--force", name) })

	token := ""
	for deadline := time.Now().Add(30 * time.Second); token == "" && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		out, _ := exec.Command("docker", "logs", name).Output()
		if line, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "token="); ok {
			token = line
		}
	}
	if token == "" {
		t.Fatal("the gateway fixture printed no token")
	}
	return gatewayFixture{network: name, token: token, realKey: realKey}
}

// dockerOK runs a docker command with extra environment and fails the test if
// it fails.
func dockerOK(t *testing.T, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("docker", args...)
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, out)
	}
}

func dockerCleanup(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Errorf("cleanup docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
