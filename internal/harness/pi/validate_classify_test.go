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
		{"chatgpt usage limit", `You have hit your ChatGPT usage limit (plus plan). Try again in ~120 min.`, false, harness.ReasonQuotaExhausted},
		{"subscription sharing limit", `subscription_sharing_usage_limit_exceeded: Usage limit reached. Check your ChatGPT usage: https://chatgpt.com/settings/usage`, false, harness.ReasonQuotaExhausted},
		{"insufficient quota", `429 insufficient_quota: You exceeded your current quota`, false, harness.ReasonQuotaExhausted},
		{"opencode go limit", `GoUsageLimitError: Monthly usage limit reached`, false, harness.ReasonQuotaExhausted},
		{"google ai ultra allowance", `Monthly Google AI Ultra allowance reached`, false, harness.ReasonQuotaExhausted},
		{"monthly allowance phrasing", `You have reached your monthly coding allowance`, false, harness.ReasonQuotaExhausted},
		{"anthropic credit balance", `Credit balance is too low`, false, harness.ReasonQuotaExhausted},
		{"short 429 rate limit", `429 Too Many Requests: rate_limit_error, try again in 5s`, false, harness.ReasonUnknown},
		{"overloaded 529", `529 overloaded_error: Overloaded`, false, harness.ReasonUnknown},
		{"model at capacity", `Selected model is at capacity`, false, harness.ReasonUnknown},
		{"per-minute quota", `429 Quota exceeded for requests per minute. Retry in 15s`, false, harness.ReasonUnknown},
		{"model outside the plan", `429 Quota exceeded for metric: generate_content_free_tier_requests, limit: 0`, false, harness.ReasonUnknown},
		{"model outside the plan", `429 usage_not_included`, false, harness.ReasonUnknown},
		{"model outside the Ultra plan", `This model is not available on the Google AI Ultra plan`, false, harness.ReasonUnknown},
		{"per-minute token_quota_exceeded", `429 token_quota_exceeded: retry in 10s`, false, harness.ReasonUnknown},
		{"repo text with bare quota", `The repository README discusses quota policies`, false, harness.ReasonUnknown},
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
