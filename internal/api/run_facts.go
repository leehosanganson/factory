package restapi

import (
	"cmp"
	"net/http"
	"regexp"
	"strings"

	restjobs "github.com/leehosanganson/factory/internal/jobs"
)

const (
	workerProfileHeader = "Factory-Worker-Profile"
	agentVersionsHeader = "Factory-Agent-Versions"
	maxProfileName      = 40
	// maxAgentVersions has room for every agent of a Worker, each with the longest names and version.
	maxAgentVersions = maxHarnessAgents * 100
)

var (
	profileNamePattern = regexp.MustCompile(`^[A-Za-z0-9]+(?:[ -][A-Za-z0-9]+)*$`)
	factVersionPattern = regexp.MustCompile(`^\d{1,6}\.\d{1,6}\.\d{1,6}$`)
)

// addRunFacts keeps with each choice what the Worker says of itself and of the agent that would run. A part without its
// strict form is left out, and nothing says so: these facts only inform, and a claim must not fail on them.
func addRunFacts(selections []restjobs.HarnessSelection, header http.Header) {
	var worker restjobs.RunFacts
	if name, version, _ := strings.Cut(onlyHeader(header, workerProfileHeader), "/"); len(name) <= maxProfileName && profileNamePattern.MatchString(name) {
		worker.WorkerProfile = name
		if factVersionPattern.MatchString(version) {
			worker.WorkerProfileVersion = version
		}
	}
	programs := readAgentVersions(onlyHeader(header, agentVersionsHeader))
	for i := range selections {
		facts := programs[cmp.Or(selections[i].Setup, selections[i].Agent)]
		facts.WorkerProfile, facts.WorkerProfileVersion = worker.WorkerProfile, worker.WorkerProfileVersion
		selections[i].RunFacts = facts
	}
}

// onlyHeader is the value of a header that is there exactly once.
func onlyHeader(header http.Header, name string) string {
	if values := header.Values(name); len(values) == 1 {
		return values[0]
	}
	return ""
}

// readAgentVersions reads "setup=adapter/1.2.3, setup=adapter" by setup, the name that the Worker gave an agent in its
// configuration. A setup that is named twice is left out, because either could be wrong.
func readAgentVersions(value string) map[string]restjobs.RunFacts {
	if len(value) > maxAgentVersions {
		return nil
	}
	programs, seen := map[string]restjobs.RunFacts{}, map[string]bool{}
	for part := range strings.SplitSeq(value, ",") {
		setup, program, _ := strings.Cut(strings.TrimSpace(part), "=")
		if !agentNamePattern.MatchString(setup) {
			continue
		}
		if seen[setup] {
			delete(programs, setup)
			continue
		}
		seen[setup] = true
		adapter, version, _ := strings.Cut(program, "/")
		facts := restjobs.RunFacts{Program: agentProgram(adapter)}
		if facts.Program == "" {
			continue
		}
		if factVersionPattern.MatchString(version) {
			facts.ProgramVersion = version
		}
		programs[setup] = facts
	}
	return programs
}
