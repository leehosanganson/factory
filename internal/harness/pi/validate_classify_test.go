package pi

import (
	"testing"

	"github.com/leehosanganson/factory/internal/harness"
)

func TestClassifyFailureUsesRealPiDiagnostics(t *testing.T) {
	cases := []struct {
		name, output string
		timedOut     bool
		want         string
	}{
		{"unknown provider", `Error: Unknown provider "nope". Use --list-models to see available providers/models.`, false, harness.ReasonUnknownProvider},
		{"credentials", `API key auth failed for provider litellm: Failed to resolve API key for provider "litellm" from shell command: exit status 1`, false, harness.ReasonCredentialsUnavailable},
		{"unknown model then auth", `Warning: Model "nope/model" not found for provider "litellm". Using custom model id.` + "\n" + `HTTP 401 Unauthorized`, false, harness.ReasonAuthenticationRejected},
		{"unknown model", `Warning: Model "nope/model" not found for provider "litellm". Using custom model id.`, false, harness.ReasonModelUnavailable},
		{"provider unreachable", `Error: request failed: getaddrinfo ENOTFOUND provider.internal`, false, harness.ReasonProviderUnreachable},
		{"timeout", `Error: context deadline exceeded`, true, harness.ReasonTimeout},
		{"unrecognized", `something else entirely`, false, harness.ReasonUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyFailure(tc.output, tc.timedOut); got != tc.want {
				t.Fatalf("classifyFailure = %q, want %q", got, tc.want)
			}
		})
	}
}
