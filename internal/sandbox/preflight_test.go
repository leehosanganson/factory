package sandbox_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/leehosanganson/factory/internal/sandbox"
)

// hostInfo is `docker info --format={{json .}}` from a Docker 29 host, cut to
// the fields the preflight reads: seccomp, no AppArmor or SELinux, no gVisor.
const hostInfo = `{"OSType":"linux","ServerVersion":"29.9.3","SecurityOptions":["name=seccomp,profile=builtin","name=cgroupns"],"Runtimes":{"io.containerd.runc.v2":{"path":"runc"},"runc":{"path":"runc"}},"DefaultRuntime":"runc","DefaultAddressPools":null}`

// preflightSetup is a fake Docker host with the pinned image present.
func preflightSetup(t *testing.T, mode, info string) (sandbox.DockerConfig, string) {
	t.Helper()
	cfg, dir := fakeDockerSetup(t, mode)
	mustWrite(t, filepath.Join(dir, "info.json"), info, 0o600)
	_, digest, _ := strings.Cut(testImage, "@")
	mustWrite(t, filepath.Join(dir, "image-present"), digest+"\n", 0o600)
	return cfg, dir
}

func preflightCheck(err error) string {
	var failed *sandbox.PreflightError
	if !errors.As(err, &failed) {
		return ""
	}
	return failed.Check
}

func TestPreflightReadsTheDockerHost(t *testing.T) {
	withRunsc := strings.Replace(hostInfo, `"runc":{"path":"runc"}`, `"runc":{"path":"runc"},"runsc":{"path":"/usr/local/bin/runsc"}`, 1)
	withAppArmor := strings.Replace(hostInfo, `"name=cgroupns"`, `"name=apparmor","name=cgroupns"`, 1)
	rootless := strings.Replace(hostInfo, `"name=cgroupns"`, `"name=rootless","name=cgroupns"`, 1)
	for _, test := range []struct {
		name, info, runtime string
		requireGVisor       bool
		wantRuntime         string
		wantGVisor          bool
		wantRootless        bool
		wantWarning         string
		wantCheck           string
	}{
		{name: "no gVisor and no LSM", info: hostInfo, wantRuntime: "", wantWarning: "neither AppArmor nor SELinux"},
		{name: "explicit runc", info: hostInfo, runtime: "runc", wantRuntime: "runc", wantWarning: "neither AppArmor nor SELinux"},
		{name: "AppArmor without gVisor", info: withAppArmor, wantRuntime: ""},
		{name: "gVisor found", info: withRunsc, wantRuntime: "runsc", wantGVisor: true},
		{name: "gVisor required and found", info: withRunsc, runtime: "runsc", requireGVisor: true, wantRuntime: "runsc", wantGVisor: true},
		{name: "runc chosen though gVisor exists", info: withRunsc, runtime: "runc", wantRuntime: "runc", wantWarning: "neither AppArmor nor SELinux"},
		{name: "gVisor as the default runtime", info: strings.Replace(withRunsc, `"DefaultRuntime":"runc"`, `"DefaultRuntime":"runsc"`, 1), runtime: "auto", wantRuntime: "runsc", wantGVisor: true},
		{name: "rootless", info: rootless, wantRuntime: "", wantRootless: true, wantWarning: "neither AppArmor nor SELinux"},
		{name: "gVisor required but absent", info: hostInfo, requireGVisor: true, wantCheck: "runtime"},
		{name: "runsc asked for but absent", info: hostInfo, runtime: "runsc", wantCheck: "runtime"},
		{name: "unknown runtime mode", info: hostInfo, runtime: "kata", wantCheck: "runtime"},
		{name: "seccomp unconfined", info: strings.Replace(hostInfo, "profile=builtin", "profile=unconfined", 1), wantCheck: "seccomp"},
		{name: "no seccomp", info: strings.Replace(hostInfo, `"name=seccomp,profile=builtin",`, ``, 1), wantCheck: "seccomp"},
		{name: "Windows daemon", info: strings.Replace(hostInfo, `"OSType":"linux"`, `"OSType":"windows"`, 1), wantCheck: "docker"},
		{name: "not JSON", info: "Cannot connect to the Docker daemon", wantCheck: "docker"},
	} {
		t.Run(test.name, func(t *testing.T) {
			report, err := sandbox.CheckDockerInfo([]byte(test.info), sandbox.PreflightOptions{Runtime: test.runtime, RequireGVisor: test.requireGVisor})
			if test.wantCheck != "" {
				if got := preflightCheck(err); got != test.wantCheck {
					t.Fatalf("Preflight error = %v (check %q), want the %q check to fail", err, got, test.wantCheck)
				}
				return
			}
			if err != nil {
				t.Fatalf("Preflight: %v", err)
			}
			if report.Runtime != test.wantRuntime || report.GVisor != test.wantGVisor || report.Rootless != test.wantRootless {
				t.Fatalf("report = %+v, want runtime %q gVisor %v rootless %v", report, test.wantRuntime, test.wantGVisor, test.wantRootless)
			}
			warnings := strings.Join(report.Warnings, "\n")
			if test.wantWarning == "" && warnings != "" || !strings.Contains(warnings, test.wantWarning) {
				t.Fatalf("warnings = %q, want %q", warnings, test.wantWarning)
			}
		})
	}
}

func TestPreflightCountsAddressPools(t *testing.T) {
	for pools, want := range map[string]int{
		"null":                                31,
		`[{"Base":"10.10.0.0/24","Size":24}]`: 1,
		`[{"Base":"10.10.0.0/16","Size":24}]`: 256,
		`[{"Base":"10.0.0.0/8","Size":24},{"Base":"192.168.0.0/16","Size":20}]`: 65536 + 16,
		`[{"Base":"nonsense","Size":24}]`:                                       0,
		`[{"Base":"10.10.0.0/16","Size":8}]`:                                    0,
	} {
		report, err := sandbox.CheckDockerInfo([]byte(strings.Replace(hostInfo, `"DefaultAddressPools":null`, `"DefaultAddressPools":`+pools, 1)), sandbox.PreflightOptions{})
		if err != nil || report.AddressPools != want {
			t.Errorf("pools %s: AddressPools = %d, %v; want %d", pools, report.AddressPools, err, want)
		}
	}
}

func TestPreflightWarnsWhenAddressPoolsRunLow(t *testing.T) {
	for pools, warn := range map[string]bool{"null": false, `[{"Base":"10.10.0.0/24","Size":24}]`: true} {
		cfg, _ := preflightSetup(t, "ok", strings.Replace(hostInfo, `"DefaultAddressPools":null`, `"DefaultAddressPools":`+pools, 1))
		report, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{Runtime: "runc"})
		if err != nil {
			t.Fatalf("Preflight: %v", err)
		}
		warned := strings.Contains(strings.Join(report.Warnings, "\n"), "default-address-pools")
		if warned != warn || report.BridgeNetworks != 3 {
			t.Fatalf("pools %s: report = %+v; want a pool warning %v and 3 bridge networks", pools, report, warn)
		}
	}
}

func TestPreflightThatOnlyLooksChangesNothing(t *testing.T) {
	cfg, dir := preflightSetup(t, "ok", hostInfo)
	cfg.WorkerID, cfg.Gateway = "worker-a", "factory-model-gateway"
	look := sandbox.PreflightOptions{LookOnly: true}
	if _, err := sandbox.Preflight(t.Context(), cfg, look); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "image-present")); err != nil {
		t.Fatal(err)
	}
	if _, err := sandbox.Preflight(t.Context(), cfg, look); preflightCheck(err) != "image" {
		t.Fatalf("Preflight with the image missing = %v, want the image check to fail", err)
	}
	if fakeCalls(t, dir, "pull") != 0 || fakeCalls(t, dir, "network create") != 0 {
		t.Fatal("Preflight pulled an image or made a network")
	}
}

func TestPreflightPullsAMissingImageAndChecksItsDigest(t *testing.T) {
	cfg, dir := preflightSetup(t, "ok", hostInfo)
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{}); err != nil {
		t.Fatalf("Preflight with the image present: %v", err)
	}
	if fakeCalls(t, dir, "pull") != 0 {
		t.Fatal("Preflight pulled an image that was present")
	}
	if err := os.Remove(filepath.Join(dir, "image-present")); err != nil {
		t.Fatal(err)
	}
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{}); err != nil {
		t.Fatalf("Preflight with the image missing: %v", err)
	}
	if got := fakeCallLines(t, dir, "pull"); len(got) != 1 || got[0] != "pull --quiet "+testImage {
		t.Fatalf("pull calls = %q, want one pull of the pinned image", got)
	}

	mustWrite(t, filepath.Join(dir, "image-present"), "sha256:"+strings.Repeat("e", 64)+"\n", 0o600)
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{}); preflightCheck(err) != "image" {
		t.Fatalf("Preflight with another image under the name = %v, want the image check to fail", err)
	}
	cfg, dir = fakeDockerSetup(t, "pull-fails")
	mustWrite(t, filepath.Join(dir, "info.json"), hostInfo, 0o600)
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{}); preflightCheck(err) != "image" {
		t.Fatalf("Preflight with an image that cannot be pulled = %v, want the image check to fail", err)
	}
}

func TestPreflightNeverPullsAnImagePinnedByID(t *testing.T) {
	cfg, dir := preflightSetup(t, "ok", hostInfo)
	cfg.Image = "sha256:" + strings.Repeat("f", 64)
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{}); err != nil {
		t.Fatalf("Preflight with the image present: %v", err)
	}
	cfg.Image = "sha256:" + strings.Repeat("e", 64)
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{}); preflightCheck(err) != "image" {
		t.Fatalf("Preflight with another image under the ID = %v, want the image check to fail", err)
	}
	if err := os.Remove(filepath.Join(dir, "image-present")); err != nil {
		t.Fatal(err)
	}
	_, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{})
	if preflightCheck(err) != "image" || !strings.Contains(err.Error(), "make up") {
		t.Fatalf("Preflight with the image missing = %v, want the image check to fail and say how to rebuild it", err)
	}
	if fakeCalls(t, dir, "pull") != 0 {
		t.Fatal("Preflight tried to pull an image ID, which Docker would read as a repository named sha256")
	}
}

func TestPreflightWorkingNotes(t *testing.T) {
	for _, mode := range []string{"ok", "notes"} {
		cfg, _ := preflightSetup(t, mode, hostInfo)
		report, err := sandbox.Preflight(t.Context(), cfg, sandbox.PreflightOptions{})
		if err != nil || report.WorkingNotes != (mode == "notes") {
			t.Fatal(mode, report.WorkingNotes, err)
		}
	}
}

// An image without the label would refuse the job of a check, so the Worker must know before it asks for one.
func TestPreflightTicketSteps(t *testing.T) {
	for _, mode := range []string{"ok", "steps"} {
		cfg, _ := preflightSetup(t, mode, hostInfo)
		report, err := sandbox.Preflight(t.Context(), cfg, sandbox.PreflightOptions{})
		warned := strings.Count(strings.Join(report.Warnings, "\n"), "too old for an independent check")
		if err != nil || report.TicketSteps != (mode == "steps") || (warned == 1) != (mode == "ok") {
			t.Errorf("%s: steps %v, warnings %q, %v", mode, report.TicketSteps, report.Warnings, err)
		}
	}
}

// An image that someone built from Factory's has its label, and can have other agents.
func TestPreflightBelievesOnlyThePublishedImage(t *testing.T) {
	const label = "claude=2.1.358 pi=1.12.0"
	published := "ghcr.io/leehosanganson/factory-sandbox-agent@sha256:" + strings.Repeat("a", 64)
	for name, test := range map[string]struct {
		origin string
		want   map[string]string
	}{
		"published":           {label + "\n" + published, map[string]string{"claude": "2.1.358", "pi": "1.12.0"}},
		"also pushed":         {label + "\nregistry.example/mine@sha256:1 " + published, map[string]string{"claude": "2.1.358", "pi": "1.12.0"}},
		"built here":          {label + "\n", nil},
		"pushed elsewhere":    {label + "\nregistry.example/factory-sandbox-agent@sha256:1", nil},
		"similar name":        {label + "\nghcr.io/leehosanganson/factory-sandbox-agent-mine@sha256:1", nil},
		"digest in the label": {label + "|" + published + " \n", nil},
		"JSON in the label":   {label + `","digests":["` + published + `"],"x":"` + "\n", nil},
		"before the label":    {"\n" + published, map[string]string{}},
		"label with a flaw":   {"claude=2.1.358 pi=latest\n" + published, nil},
	} {
		cfg, dir := preflightSetup(t, "ok", hostInfo)
		mustWrite(t, filepath.Join(dir, "image-origin"), test.origin+"\n", 0o600)
		report, err := sandbox.Preflight(t.Context(), cfg, sandbox.PreflightOptions{})
		if err != nil || !maps.Equal(report.AgentVersions, test.want) {
			t.Errorf("%s: %v %v, want %v", name, report.AgentVersions, err, test.want)
		}
	}
}

// The name in this package must stay the one that the workflow publishes.
func TestPublishedImageIsTheOneOfTheWorkflow(t *testing.T) {
	workflow, err := os.ReadFile("../../.github/workflows/images.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"\n  REGISTRY: ghcr.io/leehosanganson\n", "\n          - name: factory-sandbox-agent\n"} {
		if !strings.Contains(string(workflow), line) {
			t.Errorf("images.yml has no line %q, so correct publishedImage in preflight.go", strings.TrimSpace(line))
		}
	}
}

func TestPreflightChecksTheGatewayAndAttemptNetworks(t *testing.T) {
	cfg, dir := preflightSetup(t, "ok", hostInfo)
	cfg.WorkerID, cfg.Gateway = "worker-a", "factory-model-gateway"
	checked := false
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{CheckGateway: func(context.Context) error { checked = true; return nil }}); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if !checked || len(fakeCallLines(t, dir, "network create")) != 1 || len(fakeCallLines(t, dir, "network rm")) != 1 || len(fakeNetworks(t, dir)) != 0 {
		t.Fatalf("Preflight did not check the gateway and create and remove one network; networks left %v", fakeNetworks(t, dir))
	}

	down := errors.New("gateway admin /v1/health: connection refused")
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{CheckGateway: func(context.Context) error { return down }}); preflightCheck(err) != "gateway" || !errors.Is(err, down) {
		t.Fatalf("Preflight with the gateway down = %v, want the gateway check to fail", err)
	}
	t.Setenv("FACTORY_FAKE_DOCKER_MODE", "connect-fails")
	if _, err := sandbox.Preflight(context.Background(), cfg, sandbox.PreflightOptions{}); preflightCheck(err) != "network" {
		t.Fatalf("Preflight when the gateway cannot join = %v, want the network check to fail", err)
	}
	if left := fakeNetworks(t, dir); len(left) != 0 {
		t.Fatalf("networks left behind: %v", left)
	}
}
