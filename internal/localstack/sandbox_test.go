package localstack

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/server"
)

const testSandboxImage = "factory-sandbox-agent@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func sandboxOptions(t *testing.T) Options {
	t.Helper()
	options := testOptions(t)
	options.SandboxImage = testSandboxImage
	options.DockerGID = 131
	return options
}

// loadSandboxStack loads the generated Worker and gateway configs the way
// the real services do. The containers read the admin secret at
// /run/factory-secrets, which is the runtime's shared directory on the host.
func loadSandboxStack(t *testing.T, options Options) (restserver.RemoteWorkerConfig, map[string]string) {
	t.Helper()
	worker, err := restserver.LoadRemoteWorkerConfig(filepath.Join(options.RuntimeDir, "worker", "remote-worker.json"))
	if err != nil {
		t.Fatalf("Worker rejects generated remote-worker.json: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(options.RuntimeDir, "gateway", "gateway.json"))
	if err != nil {
		t.Fatal(err)
	}
	hostPaths := strings.ReplaceAll(string(data), "/run/factory-secrets/", filepath.Join(options.RuntimeDir, "shared")+"/")
	hostConfig := filepath.Join(t.TempDir(), "gateway.json")
	if err := os.WriteFile(hostConfig, []byte(hostPaths), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := restserver.LoadGatewayConfig(hostConfig); err != nil {
		t.Fatalf("gateway rejects generated gateway.json: %v", err)
	}
	env, err := readEnvFile(options.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	return worker, env
}

func TestInitTurnsOnTheSandboxWithItsOwnGateway(t *testing.T) {
	options := sandboxOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	worker, env := loadSandboxStack(t, options)

	s := worker.Sandbox
	if s == nil || !s.Enabled || s.Image != testSandboxImage {
		t.Fatalf("sandbox = %+v, want enabled with the pinned image", s)
	}
	if !strings.HasPrefix(worker.WorkerID, "local-worker-") {
		t.Fatalf("worker_id = %q; a sandboxed stack needs its own ID so it never sweeps another stack's sandboxes", worker.WorkerID)
	}
	if !worker.RequireHarnessCredentials() {
		t.Fatal("the Controller's saved keys must reach the gateway")
	}

	container := env["FACTORY_GATEWAY_CONTAINER"]
	if !strings.HasPrefix(container, "factory-gateway-") || s.Gateway.Container != container || s.Gateway.URL != "http://"+container+":8080" {
		t.Fatalf("gateway container = %q, worker sees %+v", container, s.Gateway)
	}
	subnet, err := netip.ParsePrefix(env["FACTORY_SANDBOX_SUBNET"])
	if err != nil {
		t.Fatalf("FACTORY_SANDBOX_SUBNET = %q: %v", env["FACTORY_SANDBOX_SUBNET"], err)
	}
	ip, err := netip.ParseAddr(env["FACTORY_GATEWAY_IP"])
	if err != nil || !subnet.Contains(ip) || ip == subnet.Addr() {
		t.Fatalf("FACTORY_GATEWAY_IP = %q is not a host address in %s", env["FACTORY_GATEWAY_IP"], subnet)
	}
	if s.Gateway.AdminURL != "http://"+ip.String()+":9090" {
		t.Fatalf("admin_url = %q, want the gateway's fixed address", s.Gateway.AdminURL)
	}
	var gateway struct {
		AdminListen string `json:"admin_listen"`
		Upstreams   map[string]struct {
			BaseURL string `json:"base_url"`
			KeyFile string `json:"key_file"`
		} `json:"upstreams"`
	}
	readJSON(t, filepath.Join(options.RuntimeDir, "gateway", "gateway.json"), &gateway)
	if gateway.AdminListen != ip.String()+":9090" {
		t.Fatalf("admin_listen = %q, want %s:9090", gateway.AdminListen, ip)
	}
	if _, ok := gateway.Upstreams["google"]; len(gateway.Upstreams) != 3 || !ok {
		t.Fatalf("upstreams = %v, want anthropic, openai and google", gateway.Upstreams)
	}
	for name, upstream := range gateway.Upstreams {
		if upstream.KeyFile != "" || upstream.BaseURL != "" {
			t.Fatalf("upstream %s = %+v; every grant must carry the Controller's key to the official API", name, upstream)
		}
	}
	if env["FACTORY_SANDBOX"] != "1" || env["FACTORY_DOCKER_GID"] != "131" {
		t.Fatalf("env = %v, want the sandbox on with the socket's group", env)
	}
	info, err := os.Stat(filepath.Join(options.RuntimeDir, "shared", "gateway-admin-secret"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("admin secret: %v %v", info, err)
	}
}

func TestInitRunsGeminiCLIInTheSandbox(t *testing.T) {
	options := sandboxOptions(t)
	options.Harness = "claude,gemini"
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	worker, _ := loadSandboxStack(t, options)
	if profile, ok := worker.HarnessProfiles["gemini"]; !ok || profile.Adapter != "gemini" {
		t.Fatalf("harness profiles = %+v, want a sandboxed Gemini profile", worker.HarnessProfiles)
	}
}

// Docker's classic image store has no digest for an image built locally, so
// make up pins the image by its ID.
func TestInitTakesASandboxImagePinnedByID(t *testing.T) {
	options := sandboxOptions(t)
	options.SandboxImage = "sha256:" + strings.Repeat("c", 64)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	worker, env := loadSandboxStack(t, options)
	if worker.Sandbox.Image != options.SandboxImage || env["FACTORY_SANDBOX_IMAGE"] != options.SandboxImage {
		t.Fatalf("sandbox image = %q, env %q; want %q", worker.Sandbox.Image, env["FACTORY_SANDBOX_IMAGE"], options.SandboxImage)
	}
}

func TestInitKeepsTheSandboxStackStableAndTakesANewImage(t *testing.T) {
	options := sandboxOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, options)
	report, err := Init(options)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Created) != 0 || snapshot(t, options) != before {
		t.Fatalf("repeating init changed the sandbox stack: created %v, updated %v", report.Created, report.Updated)
	}
	first, firstEnv := loadSandboxStack(t, options)

	options.SandboxImage = strings.Replace(testSandboxImage, "0123", "4567", 1)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	second, secondEnv := loadSandboxStack(t, options)
	if second.Sandbox.Image != options.SandboxImage || secondEnv["FACTORY_SANDBOX_IMAGE"] != options.SandboxImage {
		t.Fatalf("image = %q, want the rebuilt image", second.Sandbox.Image)
	}
	if second.WorkerID != first.WorkerID || secondEnv["FACTORY_GATEWAY_CONTAINER"] != firstEnv["FACTORY_GATEWAY_CONTAINER"] || secondEnv["FACTORY_SANDBOX_SUBNET"] != firstEnv["FACTORY_SANDBOX_SUBNET"] {
		t.Fatal("a new image changed the stack's worker ID, gateway name, or subnet")
	}
}

// The files of earlier tickets stay with a Worker that the sandbox gives a new ID, also when an older Factory did it.
func TestInitKeepsTheIDFromBeforeTheSandbox(t *testing.T) {
	options := sandboxOptions(t)
	image := options.SandboxImage
	options.SandboxImage = ""
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	options.SandboxImage = image
	path := filepath.Join(options.RuntimeDir, "worker", "remote-worker.json")
	edit := func(former any) {
		t.Helper()
		config, err := readConfigObject(path)
		if err != nil {
			t.Fatal(err)
		}
		delete(config, "former_worker_ids")
		if former != nil {
			config["former_worker_ids"] = mustJSON(former)
		}
		if err := writeConfigObject(path, config, &Report{}); err != nil {
			t.Fatal(err)
		}
	}
	id := ""
	for _, test := range []struct {
		name   string
		before func()
		want   []string
	}{
		{"the switch", func() {}, []string{"local-worker"}},
		{"again", func() {}, []string{"local-worker"}},
		{"a stack an older Factory switched", func() { edit(nil) }, []string{"local-worker"}},
		{"an ID a person added", func() { edit([]string{"laptop"}) }, []string{"laptop", "local-worker"}},
	} {
		test.before()
		if _, err := Init(options); err != nil {
			t.Fatal(err)
		}
		worker, _ := loadSandboxStack(t, options)
		if !generatedWorkerID.MatchString(worker.WorkerID) || id != "" && worker.WorkerID != id || !slices.Equal(worker.FormerWorkerIDs, test.want) {
			t.Fatalf("%s: ID %s, former IDs %v, want %v", test.name, worker.WorkerID, worker.FormerWorkerIDs, test.want)
		}
		id = worker.WorkerID
		if report, err := Init(options); err != nil || slices.Contains(report.Updated, path) {
			t.Fatalf("%s: a second run updated %v, %v", test.name, report.Updated, err)
		}
	}
}

func TestInitGivesEachStackItsOwnSandboxNames(t *testing.T) {
	workers, gateways, subnets := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for range 3 {
		options := sandboxOptions(t)
		if _, err := Init(options); err != nil {
			t.Fatal(err)
		}
		worker, env := loadSandboxStack(t, options)
		workers[worker.WorkerID] = true
		gateways[env["FACTORY_GATEWAY_CONTAINER"]] = true
		subnets[env["FACTORY_SANDBOX_SUBNET"]] = true
	}
	if len(workers) != 3 || len(gateways) != 3 {
		t.Fatal("stacks on one Docker host would share a worker ID or gateway name")
	}
	// Two of three may pick the same subnet by chance: once in about 1,400 runs.
	if len(subnets) == 1 {
		t.Fatal("stacks on one Docker host would share a subnet")
	}
}

func TestRandomSandboxSubnetIsNeverTheTakenOne(t *testing.T) {
	const taken = "10.213.7.16/28"
	// Without the check, this many picks miss the taken network once in 10^10 runs.
	for range 100_000 {
		subnet, err := randomSandboxSubnet(taken)
		if err != nil {
			t.Fatal(err)
		}
		if subnet == taken {
			t.Fatalf("picked %s, which is taken", subnet)
		}
	}
}

func TestInitFollowsAnEditedSandboxSubnet(t *testing.T) {
	options := sandboxOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	if err := SetEnvValue(options.EnvFile, "FACTORY_SANDBOX_SUBNET", "10.213.7.16/28"); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	worker, env := loadSandboxStack(t, options)
	if env["FACTORY_GATEWAY_IP"] != "10.213.7.18" || worker.Sandbox.Gateway.AdminURL != "http://10.213.7.18:9090" {
		t.Fatalf("gateway IP = %q, admin_url = %q; want both to follow the edited subnet", env["FACTORY_GATEWAY_IP"], worker.Sandbox.Gateway.AdminURL)
	}
	var gateway struct {
		AdminListen string `json:"admin_listen"`
	}
	readJSON(t, filepath.Join(options.RuntimeDir, "gateway", "gateway.json"), &gateway)
	if gateway.AdminListen != "10.213.7.18:9090" {
		t.Fatalf("admin_listen = %q", gateway.AdminListen)
	}
	for subnet, want := range map[string][2]string{
		"10.213.7.8/29":    {"10.213.7.10", "10.213.7.11"},
		"172.30.128.0/20":  {"172.30.128.2", "172.30.128.3"},
		"192.168.240.0/24": {"192.168.240.2", "192.168.240.3"},
	} {
		if err := SetEnvValue(options.EnvFile, "FACTORY_SANDBOX_SUBNET", subnet); err != nil {
			t.Fatal(err)
		}
		if _, err := Init(options); err != nil {
			t.Fatal(err)
		}
		_, env := loadSandboxStack(t, options)
		if got := [2]string{env["FACTORY_GATEWAY_IP"], env["FACTORY_WORKER_IP"]}; got != want {
			t.Errorf("%s: gateway and Worker = %v, want %v", subnet, got, want)
		}
	}
	if err := SetEnvValue(options.EnvFile, "FACTORY_SANDBOX_SUBNET", "10.213.7.0/31"); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(options); err == nil {
		t.Fatal("accepted a subnet too small for the gateway")
	}
}

func TestInitSetsTheGatewayUpstreamWhenAsked(t *testing.T) {
	options := sandboxOptions(t)
	options.GatewayUpstream = "https://models.example.com/proxy"
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	loadSandboxStack(t, options)
	data, _ := os.ReadFile(filepath.Join(options.RuntimeDir, "gateway", "gateway.json"))
	if strings.Count(string(data), `"base_url": "https://models.example.com/proxy"`) != 3 {
		t.Fatalf("gateway.json = %s, want the upstream for every provider", data)
	}
	options.SandboxImage = ""
	if _, err := Init(options); err == nil {
		t.Fatal("accepted a gateway upstream without the sandbox")
	}
}

func TestInitTurnsTheSandboxOffAgain(t *testing.T) {
	options := sandboxOptions(t)
	options.Harness = "pi"
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	// Pi runs in the sandbox with the pi adapter; a2a-pi is refused there.
	if adapter, _ := workerAdapter(t, options); adapter != "pi" {
		t.Fatalf("sandboxed Pi adapter = %s, want pi", adapter)
	}
	sandboxed, _ := loadSandboxStack(t, options)

	options.SandboxImage = ""
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	worker, err := restserver.LoadRemoteWorkerConfig(filepath.Join(options.RuntimeDir, "worker", "remote-worker.json"))
	if err != nil {
		t.Fatal(err)
	}
	if worker.Sandbox != nil {
		t.Fatalf("sandbox = %+v after turning it off", worker.Sandbox)
	}
	if adapter, _ := workerAdapter(t, options); adapter != "a2a-pi" {
		t.Fatalf("native Pi adapter = %s, want a2a-pi", adapter)
	}
	env, _ := readEnvFile(options.EnvFile)
	if env["FACTORY_SANDBOX"] != "0" || env["FACTORY_SANDBOX_IMAGE"] != "" {
		t.Fatalf("FACTORY_SANDBOX = %q, image %q; want the sandbox recorded as off, so make up keeps it off", env["FACTORY_SANDBOX"], env["FACTORY_SANDBOX_IMAGE"])
	}

	// Turning it on again reuses the same names.
	options.SandboxImage = testSandboxImage
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	again, againEnv := loadSandboxStack(t, options)
	if again.WorkerID != sandboxed.WorkerID || again.Sandbox.Gateway.Container != sandboxed.Sandbox.Gateway.Container {
		t.Fatal("turning the sandbox on again chose new names")
	}
	if againEnv["FACTORY_SANDBOX"] != "1" {
		t.Fatalf("FACTORY_SANDBOX = %q after turning the sandbox on again, want 1", againEnv["FACTORY_SANDBOX"])
	}
}

// make up keeps an env file without FACTORY_SANDBOX native as a stack from
// before the sandbox default, so init records a native stack as 0.
func TestInitRecordsANativeStackAsSandboxOff(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	env, err := readEnvFile(options.EnvFile)
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := env["FACTORY_SANDBOX"]; !ok || value != "0" {
		t.Fatalf("FACTORY_SANDBOX = %q (set %v), want 0", value, ok)
	}
	report, err := Init(options)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Updated) != 0 {
		t.Fatalf("repeating a native init updated %v", report.Updated)
	}
}

func TestInitLeavesASandboxBlockItDidNotWrite(t *testing.T) {
	options := testOptions(t)
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(options.RuntimeDir, "worker", "remote-worker.json")
	data, _ := os.ReadFile(path)
	own := strings.Replace(string(data), `"worker_id"`, `"sandbox": {"enabled": true, "image": "`+testSandboxImage+`", "gateway": {"admin_url": "https://gateway.example.com", "admin_secret_file": "/etc/gateway-secret", "url": "http://remote-gateway:8080", "container": "remote-gateway"}},
  "worker_id"`, 1)
	if err := os.WriteFile(path, []byte(own), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Init(options); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); string(after) != own {
		t.Fatal("init without the sandbox removed an operator's own sandbox block")
	}
	options.SandboxImage, options.DockerGID = testSandboxImage, 131
	if _, err := Init(options); err == nil {
		t.Fatal("init replaced an operator's own sandbox block")
	}
	if after, _ := os.ReadFile(path); string(after) != own {
		t.Fatal("the refused sandbox still changed remote-worker.json")
	}
}

func TestInitRefusesWhatTheSandboxCannotRun(t *testing.T) {
	for name, change := range map[string]func(*Options){
		"unpinned image":    func(o *Options) { o.SandboxImage = "factory-sandbox-agent:local" },
		"no socket group":   func(o *Options) { o.DockerGID = -1 },
		"relative upstream": func(o *Options) { o.GatewayUpstream = "models.example.com" },
	} {
		t.Run(name, func(t *testing.T) {
			options := sandboxOptions(t)
			change(&options)
			if _, err := Init(options); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
