package workerfolder

import (
	"maps"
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
