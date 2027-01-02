package workerfolder

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// A check that never fails proves nothing, so each kind of false description must be named.
func TestAFalseDescriptionIsNamed(t *testing.T) {
	from := readSources(t)
	for name, test := range map[string]struct {
		change func(*description)
		want   string
	}{
		"agent version": {func(d *description) { d.Agents["Claude Code"] = "1.0.0" }, `the version of Claude Code is "1.0.0" in worker.json and "`},
		"image label":   {func(d *description) { d.Agents["Codex"] = "1.0.0" }, `the label factory.agents of factory-sandbox-agent is "claude=`},
		"missing agent": {func(d *description) { delete(d.Agents, "Pi") }, `the version of Pi is "" in worker.json`},
		"processor":     {func(d *description) { d.Processors = []string{"amd64"} }, `the list of processors is "amd64" in worker.json and "amd64 arm64"`},
		"base":          {func(d *description) { d.Images[0].Base = "debian:13" }, `the base of factory-sandbox-agent is "debian:13" in worker.json`},
		"user":          {func(d *description) { d.Images[0].User = "0:0" }, `the user of factory-sandbox-agent is "0:0" in worker.json`},
		"tool":          {func(d *description) { d.Images[0].Tools["go"] = "1.26" }, `the list of tools of factory-sandbox-agent is "bash fd git go`},
		"node":          {func(d *description) { d.Images[0].Tools["node"] = "22" }, `the version of node in factory-sandbox-agent is "22" in worker.json`},
		"alpine":        {func(d *description) { d.System.Version = "3.24" }, `the version of Alpine Linux is "3.24" in worker.json and "`},
		"target":        {func(d *description) { d.Images[0].Target = "agent-worker" }, `.github/workflows/images.yml does not publish factory-sandbox-agent from the target agent-worker`},
	} {
		t.Run(name, func(t *testing.T) {
			worker := load(t)[0]
			test.change(&worker)
			if got := strings.Join(compareFiles(worker, from), "\n"); !strings.Contains(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestAFalseAcceptedVersionIsNamed(t *testing.T) {
	pinned := load(t)[0].Agents
	for name, test := range map[string]struct {
		folder int
		change func(*description)
		want   string
	}{
		"version":       {0, func(d *description) { d.Version = "1" }, `version is "1", and must be three numbers`},
		"roles":         {0, func(d *description) { d.Roles = []string{"build", "check"} }, `roles are [build check], and the Worker can take [build]`},
		"skills":        {1, func(d *description) { d.Skills = nil }, `skills is missing`},
		"image":         {1, func(d *description) { d.Accepts = map[string]string{"Pi": "1.0.0"} }, `accepts is for your own packages`},
		"missing agent": {2, func(d *description) { delete(d.Accepts, "Pi") }, `accepts Pi "", which is no version`},
		"too new":       {3, func(d *description) { d.Accepts["Pi"] = "99.0.0" }, `accepts Pi from 99.0.0, and the images have only `},
	} {
		t.Run(name, func(t *testing.T) {
			worker := load(t)[test.folder]
			test.change(&worker)
			if got := strings.Join(acceptProblems(worker, pinned), "\n"); !strings.Contains(got, test.want) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

// Without the Alpine version in its name, a base image changes when Alpine does, in the middle of other work.
func TestABaseWithoutAnAlpineVersionIsNamed(t *testing.T) {
	from := readSources(t)
	from.dockerfile = regexp.MustCompile(`-alpine[\d.]+ AS agent-tools`).ReplaceAllString(from.dockerfile, "-alpine AS agent-tools")
	if got := strings.Join(compareFiles(load(t)[0], from), "\n"); !strings.Contains(got, `"node:24-alpine" of factory-worker in Dockerfile does not end with an Alpine version`) {
		t.Errorf("got %q", got)
	}
}

func TestAFalseImageIsNamed(t *testing.T) {
	worker := description{System: system{Name: "Alpine Linux", Version: "3.23"}, Processors: []string{"amd64"}, Agents: map[string]string{"Pi": "1.2.3"}}
	described := image{User: "65532:65532", Tools: map[string]string{"git": "2.52", "ripgrep": "15.1"}}
	good := facts{"Alpine Linux", "3.23.2", "amd64", "65532:65532", map[string]string{"pi": "1.2.3", "git": "2.52.0", "rg": "15.1.0"}}
	if problems := compareImage(worker, described, good); problems != nil {
		t.Fatalf("a true description is refused: %v", problems)
	}
	bad := facts{"Debian GNU/Linux", "13", "arm64", "0:0", maps.Clone(good.versions)}
	bad.versions["pi"] = "1.2.30"
	bad.versions["git"] = "2.5.2"
	delete(bad.versions, "rg")
	want := []string{
		"the system is Alpine Linux 3.23 in worker.json and Debian GNU/Linux 13 in the image",
		"the image is for arm64, which is not in the list [amd64]",
		`the user is "65532:65532" in worker.json and "0:0" in the image`,
		"Pi is 1.2.3 in worker.json and 1.2.30 in the image",
		"git is 2.52 in worker.json and 2.5.2 in the image",
		"ripgrep is 15.1 in worker.json and missing in the image",
	}
	if got := compareImage(worker, described, bad); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestStageFollowsItsBase(t *testing.T) {
	base, packages, user := stage("FROM node:24-alpine AS tools\nRUN npm ci \\\n && apk add --no-cache curl\nUSER 1:1\n\nFROM tools AS agent\nRUN apk add --no-cache bash git && adduser x\nUSER 2:2\nFROM scratch AS last\nRUN apk add no\n", "agent")
	if base != "node:24-alpine" || !reflect.DeepEqual(packages, []string{"curl", "bash", "git"}) || user != "2:2" {
		t.Errorf("stage = %q %q %q", base, packages, user)
	}
}

func TestPageProblems(t *testing.T) {
	worker := description{Agents: map[string]string{"Pi": "1.2.3"}}
	got := strings.Join(pageProblems(worker, "| Pi | 1.2.2 |\n## Set it up\n1. a\n2. b\n3. c\n4. d\n5. e\n6. f\n"), "; ")
	for _, want := range []string{`does not say "| Pi | 1.2.3 |"`, `does not say "## What an agent can reach"`, "has 6 steps"} {
		if !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestPageNeedsTheCompleteVersionInTheLineOfTheImage(t *testing.T) {
	worker := description{System: system{Name: "Alpine Linux", Version: "3.25"}, Images: []image{
		{Name: "one", Tools: map[string]string{"git": "2.56"}},
		{Name: "two", Tools: map[string]string{"git": "2.56"}},
	}}
	good := "Both are Alpine Linux 3.25, here.\n- `one` has bash 5.3 and git 2.56.\n- `two` has git 2.56, and more.\n"
	tail := "## What an agent can reach\n## Set it up\n1. a\n"
	if got := pageProblems(worker, good+tail); got != nil {
		t.Errorf("a true page is refused: %v", got)
	}
	for name, test := range map[string]struct{ from, to, want string }{
		"longer number":  {"git 2.56.\n", "git 2.560.\n", `does not say "git 2.56" in the line about one`},
		"more numbers":   {"git 2.56,", "git 2.56.1,", `does not say "git 2.56" in the line about two`},
		"only one image": {"git 2.56, and more", "more", `does not say "git 2.56" in the line about two`},
		"system":         {"Linux 3.25,", "Linux 3.250,", `does not say "Alpine Linux 3.25"`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := pageProblems(worker, strings.Replace(good, test.from, test.to, 1)+tail); !reflect.DeepEqual(got, []string{test.want}) {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestComposeDecidesTheSandboxAndTheImageOfTheAgents(t *testing.T) {
	compose := read(t, "deploy", "compose", "compose.yaml")
	if sandbox, image := composeAgents(compose); sandbox != "yes" || image != "factory-sandbox-agent" {
		t.Errorf("composeAgents = %q %q", sandbox, image)
	}
	// Both image names are still in the file without this setting.
	without := regexp.MustCompile(`(?m)^ +FACTORY_SANDBOX_IMAGE: .*\n`).ReplaceAllString(compose, "")
	sandbox, image := composeAgents(without)
	want := []string{
		`sandbox.each_job is "yes" in worker.json and "no"`,
		`runs_agents is true for ["factory-sandbox-agent"] in worker.json, and agents run only in ""`,
	}
	if got := compareSetup(load(t)[0], sandbox, image); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestExactlyOneImageRunsTheAgents(t *testing.T) {
	for name, runs := range map[string][2]bool{"swapped": {false, true}, "both": {true, true}, "none": {false, false}} {
		worker := load(t)[0]
		worker.Images[0].RunsAgents, worker.Images[1].RunsAgents = runs[0], runs[1]
		if got := compareSetup(worker, "yes", "factory-sandbox-agent"); len(got) != 1 {
			t.Errorf("%s: got %q, want one problem", name, got)
		}
	}
}

func TestVersionComesOnlyFromAProgramThatEndsWell(t *testing.T) {
	folder := t.TempDir()
	for name, script := range map[string]string{
		"good":   "echo 'warning: 9.9.9 is out' >&2; echo 'good version 1.2.3'",
		"broken": "echo 'needs 1.2.3'; exit 3",
		"silent": "echo hello",
	} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", folder+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := exec.Command("sh", "-c", versionScript, "sh", "good", "broken", "silent", "not-there").Output()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		name, value, _ := strings.Cut(line, "=")
		got[name] = parseVersion(value)
	}
	want := map[string]string{
		"good":   "1.2.3",
		"broken": "broken (--version ended with status 3)",
		"silent": `without a version (--version printed "hello")`,
	}
	if !maps.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
