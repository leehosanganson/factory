// Package workers holds the descriptions of the Workers that Factory offers: what each has, and what it needs.
package workers

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

//go:embed */worker.json
var files embed.FS

// Folders are the folders of the descriptions, in the order of the table in README.md.
var Folders = []string{"standard", "kubernetes", "linux", "mac"}

// Description is one <folder>/worker.json.
type Description struct {
	Name string `json:"name"`
	// Version goes up when what the Worker has or needs changes.
	Version    string   `json:"version"`
	For        string   `json:"for"`
	System     System   `json:"system"`
	Processors []string `json:"processors"`
	Sandbox    Sandbox  `json:"sandbox"`
	// Roles are the steps of a ticket that it can take: build, and check by an agent that did not build.
	Roles []string `json:"roles"`
	// Skills are the agent skills that come with it.
	Skills []string `json:"skills"`
	// Packages is "own" when agents and tools come from the computer and not from Factory.
	Packages string `json:"packages,omitempty"`
	// Agents maps the name of each agent to its version. It is empty with your own packages.
	Agents map[string]string `json:"agents,omitempty"`
	// Accepts maps the name of each agent to the oldest version that Factory was tried with, for your own packages. A
	// check warns about an older one.
	Accepts map[string]string `json:"accepts,omitempty"`
	// Tools are the programs that the Worker needs with your own packages. The Nix setup puts them there itself.
	Tools []string `json:"tools,omitempty"`
	// User is the account of the service that Factory makes with your own packages.
	User   string  `json:"user,omitempty"`
	Images []Image `json:"images,omitempty"`
}

type System struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Where   string `json:"where"`
}

type Sandbox struct {
	EachJob string `json:"each_job"` // yes, no or optional
	Words   string `json:"words"`
}

type Image struct {
	Name       string            `json:"name"`
	Target     string            `json:"target"`
	Base       string            `json:"base"`
	User       string            `json:"user"`
	RunsAgents bool              `json:"runs_agents"`
	Tools      map[string]string `json:"tools"`
}

// Agent is a coding agent that Workers can run. Command is also the name of its adapter.
type Agent struct{ Name, Command, Package string }

var Agents = []Agent{
	{"Claude Code", "claude", "@anthropic-ai/claude-code"},
	{"Codex", "codex", "@openai/codex"},
	{"Gemini CLI", "gemini", "@google/gemini-cli"},
	{"OpenCode", "opencode", "opencode-ai"},
	{"Pi", "pi", "@earendil-works/pi-coding-agent"},
}

// AgentName is the public name of an agent, or "" for a command that is none.
func AgentName(command string) string {
	for _, agent := range Agents {
		if agent.Command == command {
			return agent.Name
		}
	}
	return ""
}

// ToolCommand is the command of a tool, which for a few is not its name.
func ToolCommand(tool string) string {
	switch tool {
	case "docker-cli":
		return "docker"
	case "ripgrep":
		return "rg"
	}
	return tool
}

// Load reads the description of one folder.
func Load(folder string) (Description, error) {
	data, err := files.ReadFile(folder + "/worker.json")
	if err != nil {
		return Description{}, err
	}
	var worker Description
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&worker); err != nil {
		return Description{}, fmt.Errorf("workers/%s/worker.json: %w", folder, err)
	}
	return worker, nil
}

// Lowest is the oldest version of an agent that Factory was tried with. An image has exactly one.
func (d Description) Lowest(agent string) string {
	if version := d.Agents[agent]; version != "" {
		return version
	}
	return d.Accepts[agent]
}

// A whole line, because a wrapper can print other numbers, such as an address.
const versionNumber = `v?(\d{1,6}\.\d{1,6}\.\d{1,6})(?:[-+][0-9A-Za-z.+-]{1,40})?`

var (
	claudeVersion = regexp.MustCompile(`^` + versionNumber + ` \(Claude Code\)$`)
	codexVersion  = regexp.MustCompile(`^codex-cli ` + versionNumber + `$`)
	openVersion   = regexp.MustCompile(`^(?:opencode )?` + versionNumber + `$`) // 2 has the name, 1 had not.
	plainVersion  = regexp.MustCompile(`^` + versionNumber + `$`)
)

// AgentVersion reads the version from what an agent printed for --version. It is "" when no line has the form that this
// agent uses, or when such lines differ.
func AgentVersion(agent, output string) string {
	form := plainVersion
	switch agent {
	case "Claude Code":
		form = claudeVersion
	case "Codex":
		form = codexVersion
	case "OpenCode":
		form = openVersion
	}
	found := ""
	for line := range strings.Lines(output) {
		if match := form.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
			if found != "" && found != match[1] {
				return ""
			}
			found = match[1]
		}
	}
	return found
}

// Older reports whether version a is lower than b. Numbers that are left out count as 0.
func Older(a, b string) bool {
	numbers := func(version string) []int {
		var list []int
		for _, part := range strings.Split(version, ".") {
			number, _ := strconv.Atoi(part)
			list = append(list, number)
		}
		for len(list) < 4 {
			list = append(list, 0)
		}
		return list
	}
	return slices.Compare(numbers(a), numbers(b)) < 0
}
