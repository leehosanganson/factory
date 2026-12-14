package restserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sandboxImage = "registry.example/factory/agent@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func sandboxWorkerConfig(sandbox string) string {
	return `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/secrets/worker","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"claude":{"adapter":"claude","executable":"/usr/bin/claude","repositories":["widget"]},"pi":{"adapter":"pi","executable":"/usr/bin/pi","repositories":["widget"]}},"limits":{"job_timeout":"20m","harness_output_bytes":4096},"sandbox":` + sandbox + `}`
}

const validSandbox = `{"enabled":true,"image":"` + sandboxImage + `","runtime":"auto","limits":{"memory_bytes":1073741824,"scratch_bytes":268435456,"cpus":2,"pids":512,"run_timeout":"15m"},"gateway":{"admin_url":"https://gateway.internal:9090","admin_secret_file":"/run/secrets/gateway-admin","url":"http://factory-model-gateway:8080","container":"factory-model-gateway","max_requests":500,"max_bytes":67108864}}`

func loadWorkerConfigText(t *testing.T, text string) (RemoteWorkerConfig, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "worker.json")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadRemoteWorkerConfig(path)
}

func TestRemoteWorkerSandboxConfigLoadsIntoDockerConfig(t *testing.T) {
	config, err := loadWorkerConfigText(t, sandboxWorkerConfig(validSandbox))
	if err != nil {
		t.Fatalf("load sandbox config: %v", err)
	}
	docker, err := config.DockerConfig()
	if err != nil {
		t.Fatalf("DockerConfig: %v", err)
	}
	if docker.Image != sandboxImage || docker.MemoryBytes != 1<<30 || docker.ScratchBytes != 256<<20 || docker.CPUs != 2 || docker.PIDs != 512 || docker.RunTimeout != 15*time.Minute || docker.WorkerID != "worker-a" || docker.Gateway != "factory-model-gateway" || docker.Runtime != "" {
		t.Fatalf("DockerConfig = %+v", docker)
	}
	gateway := config.Sandbox.Gateway
	if gateway.AdminURL != "https://gateway.internal:9090" || gateway.MaxRequests != 500 || gateway.MaxBytes != 64<<20 {
		t.Fatalf("gateway = %+v", gateway)
	}

	minimal, err := loadWorkerConfigText(t, sandboxWorkerConfig(`{"enabled":true,"image":"`+sandboxImage+`","gateway":{"admin_url":"http://127.0.0.1:9090","admin_secret_file":"/run/secrets/gateway-admin","url":"http://gw:8080","container":"gw"}}`))
	if err != nil {
		t.Fatalf("load minimal sandbox config: %v", err)
	}
	if docker, err := minimal.DockerConfig(); err != nil || docker.RunTimeout != 20*time.Minute {
		t.Fatalf("minimal DockerConfig = %+v, %v; want the job timeout as the run timeout", docker, err)
	}
}

func TestRemoteWorkerSandboxConfigOnlyCheckedWhenEnabled(t *testing.T) {
	if _, err := loadWorkerConfigText(t, sandboxWorkerConfig(`{"enabled":false,"image":"unpinned"}`)); err != nil {
		t.Fatalf("a disabled sandbox block was refused: %v", err)
	}
	config, err := loadWorkerConfigText(t, sandboxWorkerConfig(`{"enabled":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.DockerConfig(); err == nil {
		t.Fatal("DockerConfig succeeded for a disabled sandbox")
	}
}

func TestRemoteWorkerSandboxConfigRefusesUnsafeOrUnsupportedSettings(t *testing.T) {
	sandbox := func(old, new string) string {
		if !strings.Contains(validSandbox, old) {
			t.Fatalf("test edit %q does not apply", old)
		}
		return sandboxWorkerConfig(strings.Replace(validSandbox, old, new, 1))
	}
	for name, document := range map[string]string{
		"unknown sandbox field":        sandbox(`"enabled":true`, `"enabled":true,"privileged":true`),
		"unknown gateway field":        sandbox(`"container":`, `"key":"sk-inline","container":`),
		"duplicate sandbox field":      sandbox(`"enabled":true`, `"enabled":true,"enabled":false`),
		"image by tag":                 sandbox(sandboxImage, "registry.example/factory/agent:latest"),
		"relative docker binary":       sandbox(`"runtime"`, `"docker_binary":"docker","runtime"`),
		"unknown runtime":              sandbox(`"runtime":"auto"`, `"runtime":"kata"`),
		"gVisor required with runc":    sandbox(`"runtime":"auto"`, `"runtime":"runc","require_gvisor":true`),
		"negative memory":              sandbox(`"memory_bytes":1073741824`, `"memory_bytes":-1`),
		"scratch as large as memory":   sandbox(`"scratch_bytes":268435456`, `"scratch_bytes":1073741824`),
		"run timeout over job timeout": sandbox(`"run_timeout":"15m"`, `"run_timeout":"30m"`),
		"bad run timeout":              sandbox(`"run_timeout":"15m"`, `"run_timeout":"soon"`),
		"plain HTTP admin URL":         sandbox(`"https://gateway.internal:9090"`, `"http://gateway.internal:9090"`),
		"admin URL with path":          sandbox(`"https://gateway.internal:9090"`, `"https://gateway.internal:9090/admin"`),
		"relative admin secret":        sandbox(`"/run/secrets/gateway-admin"`, `"gateway-admin"`),
		"gateway URL host mismatch":    sandbox(`"http://factory-model-gateway:8080"`, `"http://other:8080"`),
		"gateway URL with path":        sandbox(`"http://factory-model-gateway:8080"`, `"http://factory-model-gateway:8080/v1"`),
		"no gateway container":         sandbox(`"container":"factory-model-gateway"`, `"container":""`),
		"unsafe gateway container":     sandbox(`"http://factory-model-gateway:8080","container":"factory-model-gateway"`, `"http://-gw:8080","container":"-gw"`),
		"negative budget":              sandbox(`"max_requests":500`, `"max_requests":-1`),
		"Gemini login without its key": sandbox(`"enabled":true`, `"enabled":true,"logins":{"gemini":{"env":["GOOGLE_API_KEY"]}}`),
		"login with no names":          sandbox(`"enabled":true`, `"enabled":true,"logins":{"claude":{"env":[]}}`),
		"login with a lower-case name": sandbox(`"enabled":true`, `"enabled":true,"logins":{"claude":{"env":["anthropic_api_key"]}}`),
		"login naming the proxy":       sandbox(`"enabled":true`, `"enabled":true,"logins":{"claude":{"env":["HTTPS_PROXY"]}}`),
		"login naming a Factory value": sandbox(`"enabled":true`, `"enabled":true,"logins":{"pi":{"env":["FACTORY_SHARED_SECRET"]}}`),
		"login naming Docker's host":   sandbox(`"enabled":true`, `"enabled":true,"logins":{"pi":{"env":["DOCKER_HOST"]}}`),
		"login naming PATH":            sandbox(`"enabled":true`, `"enabled":true,"logins":{"pi":{"env":["PATH"]}}`),
		"Codex login without its key":  sandbox(`"enabled":true`, `"enabled":true,"logins":{"codex":{"env":["OPENAI_API_KEY"]}}`),
		"login with a value field":     sandbox(`"enabled":true`, `"enabled":true,"logins":{"claude":{"env":["ANTHROPIC_API_KEY"],"value":"sk-inline"}}`),
		"A2A Pi profile":               strings.Replace(sandboxWorkerConfig(validSandbox), `"adapter":"pi","executable"`, `"adapter":"a2a-pi","executable"`, 1),
		"generic profile":              strings.Replace(sandboxWorkerConfig(validSandbox), `"harness_profiles":{"claude":{"adapter":"claude","executable":"/usr/bin/claude","repositories":["widget"]},"pi":{"adapter":"pi","executable":"/usr/bin/pi","repositories":["widget"]}}`, `"harness_profiles":{"fast":{"executable":"pi","args":["{system_prompt}","{task}"],"repositories":["widget"]}}`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadWorkerConfigText(t, document); err == nil {
				t.Fatalf("accepted sandbox config with %s", name)
			}
		})
	}
	insecure := strings.Replace(sandboxWorkerConfig(strings.Replace(validSandbox, "https://gateway.internal:9090", "http://factory-model-gateway:9090", 1)), `"worker_id"`, `"allow_insecure_http":true,"worker_id"`, 1)
	if _, err := loadWorkerConfigText(t, insecure); err != nil {
		t.Fatalf("HTTP admin URL with allow_insecure_http refused: %v", err)
	}
}

func TestRemoteWorkerSandboxConfigLoadsOperatorLoginNames(t *testing.T) {
	document := sandboxWorkerConfig(strings.Replace(validSandbox, `"enabled":true`, `"enabled":true,"logins":{"claude":{"env":["CLAUDE_CODE_OAUTH_TOKEN"]},"pi":{"env":["ANTHROPIC_API_KEY","OPENAI_API_KEY"]},"gemini":{"env":["GEMINI_API_KEY"]}}`, 1))
	config, err := loadWorkerConfigText(t, document)
	if err != nil {
		t.Fatalf("load sandbox config with logins: %v", err)
	}
	logins := config.Sandbox.Logins
	if len(logins) != 3 || len(logins["claude"].Env) != 1 || logins["claude"].Env[0] != "CLAUDE_CODE_OAUTH_TOKEN" || len(logins["pi"].Env) != 2 || len(logins["gemini"].Env) != 1 {
		t.Fatalf("logins = %+v", logins)
	}
}

func TestRemoteWorkerSandboxConfigAcceptsAGeminiProfile(t *testing.T) {
	document := strings.Replace(sandboxWorkerConfig(validSandbox), `"adapter":"claude","executable":"/usr/bin/claude"`, `"adapter":"gemini","executable":"/usr/bin/gemini"`, 1)
	if _, err := loadWorkerConfigText(t, document); err != nil {
		t.Fatalf("sandbox config with a Gemini profile refused: %v", err)
	}
}
