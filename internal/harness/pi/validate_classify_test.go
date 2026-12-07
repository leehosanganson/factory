package pi

import "testing"

func TestClassifyFailureUsesRealPiDiagnostics(t *testing.T) {
	cases := []struct {
		name, output string
		timedOut     bool
		want         string
	}{
		{"unknown provider", `Error: Unknown provider "nope". Use --list-models to see available providers/models.`, false, ReasonUnknownProvider},
		{"credentials", `API key auth failed for provider litellm: Failed to resolve API key for provider "litellm" from shell command: exit status 1`, false, ReasonCredentialsUnavailable},
		{"unknown model then auth", `Warning: Model "nope/model" not found for provider "litellm". Using custom model id.` + "\n" + `HTTP 401 Unauthorized`, false, ReasonAuthenticationRejected},
		{"unknown model", `Warning: Model "nope/model" not found for provider "litellm". Using custom model id.`, false, ReasonModelUnavailable},
		{"provider unreachable", `Error: request failed: getaddrinfo ENOTFOUND provider.internal`, false, ReasonProviderUnreachable},
		{"timeout", `Error: context deadline exceeded`, true, ReasonTimeout},
		{"unrecognized", `something else entirely`, false, ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyFailure(tc.output, tc.timedOut); got != tc.want {
				t.Fatalf("classifyFailure = %q, want %q", got, tc.want)
			}
		})
	}
}
