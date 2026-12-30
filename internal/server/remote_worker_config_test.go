package restserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemoteWorkerConfigBoundsExecutableRepositoryCapabilitySet(t *testing.T) {
	repositories := make(map[string]string)
	profiles := make(map[string]RemoteHarnessConfig)
	for i := 0; i < 17; i++ {
		alias := fmt.Sprintf("repo-%02d", i)
		repositories[alias] = "/srv/" + alias
		profiles["profile-"+alias] = RemoteHarnessConfig{Executable: "pi", Args: []string{"{system_prompt}", "{task}"}, Repositories: []string{alias}}
	}
	config := RemoteWorkerConfig{ControllerBaseURL: "https://controller.example", SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a", Repositories: repositories, HarnessProfiles: profiles, Limits: RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}}
	if err := config.Validate(); err == nil {
		t.Fatal("worker config with 17 executable repository aliases validated; maximum is 16")
	}
}

func TestLoadRemoteWorkerConfigIsStandaloneAndStrict(t *testing.T) {
	valid := `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/secrets/worker","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{"executable":"pi","args":["{system_prompt}","{task}"],"repositories":["widget"]}},"limits":{"job_timeout":"2m","harness_output_bytes":4096}}`
	path := filepath.Join(t.TempDir(), "worker.json")
	if err := os.WriteFile(path, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := LoadRemoteWorkerConfig(path)
	if err != nil {
		t.Fatalf("load standalone worker config: %v", err)
	}
	if config.WorkerID != "worker-a" || config.HarnessProfiles["fast"].Executable != "pi" || config.AllowInsecureHTTP {
		t.Fatalf("unexpected config or insecure HTTP was not disabled by default: %+v", config)
	}
	for name, document := range map[string]string{
		"unknown field":                  strings.Replace(valid, `"worker_id":"worker-a"`, `"worker_id":"worker-a","persistence":{"dsn":"postgres://secret"}`, 1),
		"duplicate key":                  strings.Replace(valid, `"worker_id":"worker-a"`, `"worker_id":"worker-a","worker_id":"worker-b"`, 1),
		"remote HTTP without opt-in":     strings.Replace(valid, "https://controller.example", "http://controller.example", 1),
		"non-boolean opt-in":             strings.Replace(valid, `"worker_id":"worker-a"`, `"worker_id":"worker-a","allow_insecure_http":"true"`, 1),
		"duplicate opt-in":               strings.Replace(valid, `"worker_id":"worker-a"`, `"worker_id":"worker-a","allow_insecure_http":true,"allow_insecure_http":false`, 1),
		"non-loopback HTTP opt-in false": strings.Replace(strings.Replace(valid, "https://controller.example", "http://controller.example", 1), `"worker_id":"worker-a"`, `"worker_id":"worker-a","allow_insecure_http":false`, 1),
		"unknown repository capability":  strings.Replace(valid, `"repositories":["widget"]`, `"repositories":["other"]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadRemoteWorkerConfig(path); err == nil {
				t.Fatalf("accepted invalid remote Worker config %s", name)
			}
		})
	}
}

func TestRemoteWorkerClientCertificateConfig(t *testing.T) {
	const config = `{"controller_base_url":"%s","shared_secret_file":"/run/worker-secret"%s,"worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{"adapter":"pi","executable":"/usr/bin/pi","repositories":["widget"]}},"limits":{"job_timeout":"1m","harness_output_bytes":4096}}`
	const pair = `,"client_cert_file":"/run/worker.crt","client_key_file":"/run/worker.key"`
	for _, test := range []struct {
		name, url, files string
		valid            bool
	}{
		{"none", "https://controller.example", "", true},
		{"pair", "https://controller.example", pair, true},
		{"certificate only", "https://controller.example", `,"client_cert_file":"/run/worker.crt"`, false},
		{"key only", "https://controller.example", `,"client_key_file":"/run/worker.key"`, false},
		{"relative key", "https://controller.example", `,"client_cert_file":"/run/worker.crt","client_key_file":"worker.key"`, false},
		{"plain HTTP never shows it", "http://127.0.0.1:8080", pair, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "worker.json")
			if err := os.WriteFile(path, fmt.Appendf(nil, config, test.url, test.files), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadRemoteWorkerConfig(path); (err == nil) != test.valid {
				t.Fatalf("valid = %v, want %v: %v", err == nil, test.valid, err)
			}
		})
	}
}

func TestRemoteWorkerConcurrencyConfig(t *testing.T) {
	const config = `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/worker-secret","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{%s,"repositories":["widget"]}},"limits":{"job_timeout":"1m","harness_output_bytes":4096}%s}`
	const pi = `"adapter":"pi","executable":"/usr/bin/pi"`
	const legacy = `"executable":"pi","args":["{system_prompt}","{task}"]`
	for _, test := range []struct {
		name, profile, concurrency string
		valid                      bool
	}{
		{"legacy default", legacy, "", true},
		{"legacy explicit one", legacy, `,"max_concurrent_jobs":1`, true},
		{"Pi default", pi, "", true},
		{"Pi trusted GitHub publisher", pi, `,"commit_name":"Human Operator","commit_email":"human@example.test","provider":{"backend":"github","token_file":"/run/github-token","base_branch":"main","repositories":{"widget":"acme/widget"}}`, true},
		{"Pi rejects missing commit identity", pi, `,"provider":{"backend":"github","token_file":"/run/github-token","base_branch":"main","repositories":{"widget":"acme/widget"}}`, false},
		{"Pi rejects provider unknown alias", pi, `,"commit_name":"Human Operator","commit_email":"human@example.test","provider":{"backend":"github","token_file":"/run/github-token","base_branch":"main","repositories":{"other":"acme/widget"}}`, false},
		{"Pi configured checks", pi, `,"verification_checks":[["go","test","./..."]]`, true},
		{"A2A configured checks", `"adapter":"a2a-pi","executable":"/usr/bin/pi"`, `,"verification_checks":[["node","--test"]]`, true},
		{"Pi empty check rejected", pi, `,"verification_checks":[[]]`, false},
		{"A2A empty executable rejected", `"adapter":"a2a-pi","executable":"/usr/bin/pi"`, `,"verification_checks":[[""]]`, false},
		{"A2A Pi explicit", `"adapter":"a2a-pi","executable":"/usr/bin/pi"`, "", true},
		{"A2A Pi two slots", `"adapter":"a2a-pi","executable":"/usr/bin/pi"`, `,"max_concurrent_jobs":2`, true},
		{"A2A Pi rejects relative executable", `"adapter":"a2a-pi","executable":"pi"`, "", false},
		{"A2A Pi rejects arguments", `"adapter":"a2a-pi","executable":"/usr/bin/pi","args":["unsafe"]`, "", false},
		{"Codex explicit", `"adapter":"codex","executable":"/usr/bin/codex"`, "", true},
		{"Codex two slots", `"adapter":"codex","executable":"/usr/bin/codex"`, `,"max_concurrent_jobs":2`, true},
		{"Codex rejects relative executable", `"adapter":"codex","executable":"codex"`, "", false},
		{"Codex rejects arguments", `"adapter":"codex","executable":"/usr/bin/codex","args":["unsafe"]`, "", false},
		{"OpenCode explicit", `"adapter":"opencode","executable":"/usr/bin/opencode"`, "", true},
		{"OpenCode two slots", `"adapter":"opencode","executable":"/usr/bin/opencode"`, `,"max_concurrent_jobs":2`, true},
		{"OpenCode rejects relative executable", `"adapter":"opencode","executable":"opencode"`, "", false},
		{"OpenCode rejects arguments", `"adapter":"opencode","executable":"/usr/bin/opencode","args":["unsafe"]`, "", false},
		{"Gemini explicit", `"adapter":"gemini","executable":"/usr/bin/gemini"`, "", true},
		{"Gemini two slots", `"adapter":"gemini","executable":"/usr/bin/gemini"`, `,"max_concurrent_jobs":2`, true},
		{"Gemini rejects relative executable", `"adapter":"gemini","executable":"gemini"`, "", false},
		{"Gemini rejects arguments", `"adapter":"gemini","executable":"/usr/bin/gemini","args":["unsafe"]`, "", false},
		{"Gemini trusted GitHub publisher", `"adapter":"gemini","executable":"/usr/bin/gemini"`, `,"commit_name":"Human Operator","commit_email":"human@example.test","provider":{"backend":"github","token_file":"/run/github-token","base_branch":"main","repositories":{"widget":"acme/widget"}}`, true},
		{"OpenCode trusted GitHub publisher", `"adapter":"opencode","executable":"/usr/bin/opencode"`, `,"commit_name":"Human Operator","commit_email":"human@example.test","provider":{"backend":"github","token_file":"/run/github-token","base_branch":"main","repositories":{"widget":"acme/widget"}}`, true},
		{"Codex trusted GitHub publisher", `"adapter":"codex","executable":"/usr/bin/codex"`, `,"commit_name":"Human Operator","commit_email":"human@example.test","provider":{"backend":"github","token_file":"/run/github-token","base_branch":"main","repositories":{"widget":"acme/widget"}}`, true},
		{"Pi explicit two", pi, `,"max_concurrent_jobs":2`, true},
		{"legacy cannot opt into two", legacy, `,"max_concurrent_jobs":2`, false},
		{"zero", pi, `,"max_concurrent_jobs":0`, false},
		{"uppercase zero", pi, `,"MAX_CONCURRENT_JOBS":0`, false},
		{"mixed case zero", pi, `,"Max_Concurrent_Jobs":0`, false},
		{"negative", pi, `,"max_concurrent_jobs":-1`, false},
		{"three", pi, `,"max_concurrent_jobs":3`, true},
		{"maximum", pi, `,"max_concurrent_jobs":8`, true},
		{"over maximum", pi, `,"max_concurrent_jobs":9`, false},
		{"string", pi, `,"max_concurrent_jobs":"3"`, false},
		{"fraction", pi, `,"max_concurrent_jobs":1.5`, false},
		{"null concurrency", pi, `,"max_concurrent_jobs":null`, false},
		{"workspace retention", pi, `,"workspace_retention":"36h"`, true},
		{"no workspace retention", pi, `,"workspace_retention":"0"`, true},
		{"negative workspace retention", pi, `,"workspace_retention":"-1h"`, false},
		{"workspace retention without a unit", pi, `,"workspace_retention":"24"`, false},
		{"workspace retention as a number", pi, `,"workspace_retention":24`, false},
		{"null adapter", `"adapter":null,` + legacy, "", false},
		{"null Pi args", pi + `,"args":null`, "", false},
		{"null verification checks", pi, `,"verification_checks":null`, false},
		{"null HTTP opt-in", pi, `,"allow_insecure_http":null`, false},
		{"duplicate", pi, `,"max_concurrent_jobs":1,"max_concurrent_jobs":2`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "worker.json")
			if err := os.WriteFile(path, fmt.Appendf(nil, config, test.profile, test.concurrency), 0o600); err != nil {
				t.Fatal(err)
			}
			loaded, err := LoadRemoteWorkerConfig(path)
			if (err == nil) != test.valid {
				t.Fatalf("LoadRemoteWorkerConfig() error=%v, want valid=%v", err, test.valid)
			}
			if test.concurrency == "" && test.valid && loaded.MaxConcurrentJobs != 1 {
				t.Fatalf("default concurrency = %d, want 1", loaded.MaxConcurrentJobs)
			}
			switch test.name {
			case "zero", "uppercase zero", "mixed case zero", "negative", "over maximum", "string", "fraction", "null concurrency":
				if !strings.Contains(err.Error(), "max_concurrent_jobs must be an integer from 1 to 8") {
					t.Fatalf("unexpected concurrency error: %v", err)
				}
			}
		})
	}
}

func TestRemoteWorkerFormerIDsConfig(t *testing.T) {
	many := make([]string, MaxFormerWorkerIDs+1)
	for i := range many {
		many[i] = fmt.Sprintf("worker-%d", i)
	}
	list := func(ids ...string) string {
		data, _ := json.Marshal(ids)
		return string(data)
	}
	for _, test := range []struct{ name, ids, want string }{
		{"one", list("local-worker"), ""},
		{"none", "[]", ""},
		{"the most", list(many[1:]...), ""},
		{"too many", list(many...), "former_worker_ids lists more than 16 IDs"},
		{"invalid", list("local worker"), "former_worker_ids contains an invalid ID"},
		{"empty", list(""), "former_worker_ids contains an invalid ID"},
		{"duplicate", list("a", "b", "a"), "former_worker_ids contains a duplicate ID"},
		{"current", list("worker-a"), "former_worker_ids must not contain worker_id"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "worker.json")
			if err := os.WriteFile(path, fmt.Appendf(nil, `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/worker-secret","worker_id":"worker-a","former_worker_ids":%s,"repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{"adapter":"pi","executable":"/usr/bin/pi","repositories":["widget"]}},"limits":{"job_timeout":"1m","harness_output_bytes":4096}}`, test.ids), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadRemoteWorkerConfig(path)
			if (err == nil) != (test.want == "") || err != nil && !strings.Contains(err.Error(), test.want) {
				t.Fatalf("LoadRemoteWorkerConfig() error=%v, want %q", err, test.want)
			}
		})
	}
}

func TestRemoteWorkerHTTPRequiresExplicitOptInOutsideLoopback(t *testing.T) {
	for _, test := range []struct {
		name          string
		url           string
		allowInsecure bool
		wantValid     bool
	}{
		{name: "localhost default", url: "http://localhost:8080", wantValid: true},
		{name: "IPv4 loopback default", url: "http://127.0.0.1:8080", wantValid: true},
		{name: "IPv6 loopback default", url: "http://[::1]:8080", wantValid: true},
		{name: "Compose hostname requires opt-in", url: "http://api:8080"},
		{name: "remote hostname requires opt-in", url: "http://controller.example"},
		{name: "Compose hostname explicit opt-in", url: "http://api:8080", allowInsecure: true, wantValid: true},
		{name: "remote hostname explicit opt-in", url: "http://controller.example", allowInsecure: true, wantValid: true},
		{name: "non-loopback IP explicit opt-in", url: "http://192.0.2.10:8080", allowInsecure: true, wantValid: true},
		{name: "HTTPS remains valid with opt-in", url: "https://controller.example", allowInsecure: true, wantValid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := RemoteWorkerConfig{ControllerBaseURL: test.url, AllowInsecureHTTP: test.allowInsecure, SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a", Repositories: map[string]string{"widget": "/srv/widget"}, HarnessProfiles: map[string]RemoteHarnessConfig{"fast": {Executable: "pi", Args: []string{"{system_prompt}", "{task}"}, Repositories: []string{"widget"}}}, Limits: RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}}
			err := config.Validate()
			if (err == nil) != test.wantValid {
				t.Fatalf("Validate(%q, allow_insecure_http=%t) error=%v, want valid=%t", test.url, test.allowInsecure, err, test.wantValid)
			}
		})
	}
}

func TestRemoteWorkerAutoChecksConfig(t *testing.T) {
	const valid = `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/secrets/worker","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{"executable":"pi","args":["{system_prompt}","{task}"],"repositories":["widget"]}},"limits":{"job_timeout":"2m","harness_output_bytes":4096}%s}`
	path := filepath.Join(t.TempDir(), "worker.json")
	for _, test := range []struct {
		name    string
		field   string
		enabled bool
		valid   bool
	}{
		{"default is enabled", "", true, true},
		{"explicit true", `,"auto_checks":true`, true, true},
		{"explicit false opts out", `,"auto_checks":false`, false, true},
		{"null is rejected", `,"auto_checks":null`, false, false},
		{"string is rejected", `,"auto_checks":"false"`, false, false},
		{"unknown sibling field is rejected", `,"auto_check":false`, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(fmt.Sprintf(valid, test.field)), 0o600); err != nil {
				t.Fatal(err)
			}
			config, err := LoadRemoteWorkerConfig(path)
			if (err == nil) != test.valid {
				t.Fatalf("load error = %v, want valid=%t", err, test.valid)
			}
			if err == nil && config.AutoChecksEnabled() != test.enabled {
				t.Fatalf("AutoChecksEnabled() = %t, want %t", config.AutoChecksEnabled(), test.enabled)
			}
		})
	}
}

func TestRemoteWorkerWebResearchConfig(t *testing.T) {
	const valid = `{"controller_base_url":"https://controller.example","shared_secret_file":"/run/secrets/worker","worker_id":"worker-a","repositories":{"widget":"/srv/widget"},"harness_profiles":{"fast":{"executable":"pi","args":["{system_prompt}","{task}"],"repositories":["widget"]}},"limits":{"job_timeout":"2m","harness_output_bytes":4096}%s}`
	path := filepath.Join(t.TempDir(), "worker.json")
	for _, test := range []struct {
		name     string
		field    string
		on       bool
		maxPages int
		valid    bool
	}{
		{"absent is off", "", false, 0, true},
		{"disabled is off", `,"web_research":{"enabled":false}`, false, 8, true},
		{"enabled takes defaults", `,"web_research":{"enabled":true,"kind":"searxng","search_url":"http://searxng:8080/search"}`, true, 8, true},
		{"enabled with limits", `,"web_research":{"enabled":true,"kind":"searxng","search_url":"https://search.example","max_searches":2,"max_pages":10}`, true, 10, true},
		{"unknown field is rejected", `,"web_research":{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","api_key":"x"}`, false, 0, false},
		{"missing enabled is rejected", `,"web_research":{"kind":"searxng","search_url":"http://searxng/search"}`, false, 0, false},
		{"unknown kind is rejected", `,"web_research":{"enabled":true,"kind":"google","search_url":"http://searxng/search"}`, false, 0, false},
		{"missing search URL is rejected", `,"web_research":{"enabled":true,"kind":"searxng"}`, false, 0, false},
		{"search URL with query is rejected", `,"web_research":{"enabled":true,"kind":"searxng","search_url":"http://searxng/search?q=x"}`, false, 0, false},
		{"too many pages is rejected", `,"web_research":{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","max_pages":11}`, false, 0, false},
		{"zero searches is rejected", `,"web_research":{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","max_searches":0}`, false, 0, false},
		{"null limit is rejected", `,"web_research":{"enabled":true,"kind":"searxng","search_url":"http://searxng/search","max_pages":null}`, false, 0, false},
		{"duplicate key is rejected", `,"web_research":{"enabled":true,"enabled":false}`, false, 0, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(fmt.Sprintf(valid, test.field)), 0o600); err != nil {
				t.Fatal(err)
			}
			config, err := LoadRemoteWorkerConfig(path)
			if (err == nil) != test.valid {
				t.Fatalf("load error = %v, want valid=%t", err, test.valid)
			}
			if err != nil {
				return
			}
			if config.WebResearch.On() != test.on {
				t.Fatalf("web research on = %t, want %t", config.WebResearch.On(), test.on)
			}
			if config.WebResearch != nil && config.WebResearch.MaxPages != test.maxPages {
				t.Fatalf("max_pages = %d, want %d", config.WebResearch.MaxPages, test.maxPages)
			}
		})
	}
}

func TestRemoteWorkerConfigAcceptsSeveralNativeAgents(t *testing.T) {
	native := func(adapter, executable string, repository string) RemoteHarnessConfig {
		return RemoteHarnessConfig{Adapter: adapter, Executable: executable, Repositories: []string{repository}}
	}
	base := func(profiles map[string]RemoteHarnessConfig) RemoteWorkerConfig {
		return RemoteWorkerConfig{ControllerBaseURL: "https://controller.example", SharedSecretFile: "/run/worker-secret", WorkerID: "worker-a", Repositories: map[string]string{"widget": "/srv/widget"}, HarnessProfiles: profiles, Limits: RemoteWorkerLimits{JobTimeout: "1m", HarnessOutputBytes: 1024}}
	}
	valid := map[string]RemoteHarnessConfig{
		"claude":   native("claude", "/usr/local/bin/claude", "widget"),
		"codex":    native("codex", "/usr/local/bin/codex", "widget"),
		"opencode": native("opencode", "/usr/local/bin/opencode", "widget"),
		"pi":       native("a2a-pi", "/usr/local/bin/pi", "widget"),
	}
	if err := base(valid).Validate(); err != nil {
		t.Fatalf("four native agents rejected: %v", err)
	}
	for _, adapter := range []string{"claude", "codex", "opencode", "gemini", "pi", "a2a-pi"} {
		program := "/usr/local/bin/" + adapter
		if err := base(map[string]RemoteHarnessConfig{"main": native(adapter, program, "widget"), "reviewer": native(adapter, program, "widget"), "writer": native(adapter, program, "widget")}).Validate(); err != nil {
			t.Fatalf("three %s agents rejected: %v", adapter, err)
		}
	}
	many := map[string]RemoteHarnessConfig{}
	for i := range MaxWorkerAgents {
		many[fmt.Sprintf("agent-%d", i)] = native("claude", "/usr/local/bin/claude", "widget")
	}
	if err := base(many).Validate(); err != nil {
		t.Fatalf("%d agents rejected: %v", len(many), err)
	}
	many["one-more"] = native("claude", "/usr/local/bin/claude", "widget")
	if err := base(many).Validate(); err == nil || !strings.Contains(err.Error(), "at most 16") {
		t.Fatalf("%d agents: %v", len(many), err)
	}
	if err := base(map[string]RemoteHarnessConfig{"compose": native("a2a-pi", "/usr/local/bin/pi", "widget")}).Validate(); err != nil {
		t.Fatalf("single native profile rejected: %v", err)
	}
	for name, profiles := range map[string]map[string]RemoteHarnessConfig{
		"names that differ in case":  {"reviewer": native("claude", "/usr/local/bin/claude", "widget"), "Reviewer": native("codex", "/usr/local/bin/codex", "widget")},
		"relative native executable": {"claude": native("claude", "claude", "widget")},
		"generic mixed with native":  {"claude": native("claude", "/usr/local/bin/claude", "widget"), "shell": {Executable: "sh", Args: []string{"{task}"}, Repositories: []string{"widget"}}},
	} {
		if err := base(profiles).Validate(); err == nil {
			t.Fatalf("%s validated", name)
		}
	}
}
