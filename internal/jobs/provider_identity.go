package restjobs

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Provider names recorded in provider attempts, outcomes and publication policies.
const (
	ProviderGitHub = "github"
	ProviderGitLab = "gitlab"
)

const (
	maxGitLabProjectPathBytes    = 255
	maxGitLabProjectPathSegments = 20
)

var gitLabPathSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// ValidGitLabProjectPath accepts a full GitLab project path such as
// group/subgroup/project: 2 to 20 segments, no escapes, no "..", and no
// segment ending in .git or .atom, which GitLab reserves.
func ValidGitLabProjectPath(value string) bool {
	if len(value) > maxGitLabProjectPathBytes || strings.Contains(value, "..") {
		return false
	}
	segments := strings.Split(value, "/")
	if len(segments) < 2 || len(segments) > maxGitLabProjectPathSegments {
		return false
	}
	for _, segment := range segments {
		lower := strings.ToLower(segment)
		if !gitLabPathSegmentPattern.MatchString(segment) || strings.HasSuffix(lower, ".git") || strings.HasSuffix(lower, ".atom") {
			return false
		}
	}
	return true
}

// ValidProviderRepository reports whether repository is a valid target for
// provider: owner/repository for GitHub, a full project path for GitLab.
func ValidProviderRepository(provider, repository string) bool {
	switch provider {
	case ProviderGitHub:
		return validRepositoryName(repository)
	case ProviderGitLab:
		return ValidGitLabProjectPath(repository)
	}
	return false
}

// ProviderOutcomeURLMatches reports whether raw is the web address of change
// number for repository. GitHub addresses are fixed to github.com. GitLab
// servers are configured by the operator, so any HTTPS host is accepted here;
// the publisher has already compared it with the configured server.
func ProviderOutcomeURLMatches(provider, repository string, number int, raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || number <= 0 || parsed.Scheme != "https" || parsed.User != nil || parsed.RawPath != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	switch provider {
	case ProviderGitHub:
		return parsed.Host == "github.com" && parsed.Path == "/"+repository+"/pull/"+fmt.Sprint(number)
	case ProviderGitLab:
		path := "/" + repository + "/-/merge_requests/" + fmt.Sprint(number)
		return parsed.Hostname() != "" && parsed.Path == path && raw == "https://"+parsed.Host+path
	}
	return false
}
