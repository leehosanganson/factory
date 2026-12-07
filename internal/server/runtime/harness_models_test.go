package runtime

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseHarnessModelsSkipsHeaderBlankAndInvalidIDs(t *testing.T) {
	output := "provider  model                         context  max-out  thinking  images\n\n" +
		"litellm   chatgpt/gpt-6-astra           200K     16.4K    yes       no\n" +
		"litellm   bad;rm                        60K      5.1K     no        no\n" +
		"  \n" +
		"litellm   unsloth/qwen-3.8              60K      5.1K     no        no\n"
	models := parseHarnessModels(output)
	if len(models) != 2 || models[0].Model != "chatgpt/gpt-6-astra" || models[1].Model != "unsloth/qwen-3.8" {
		t.Fatalf("models: %+v", models)
	}
}

func TestParseHarnessModelsCapsEntries(t *testing.T) {
	var output strings.Builder
	output.WriteString("provider model context max-out thinking images\n")
	for i := range 250 {
		fmt.Fprintf(&output, "litellm model-%d 1K 1K no no\n", i)
	}
	if models := parseHarnessModels(output.String()); len(models) != maxHarnessModels {
		t.Fatalf("expected cap at %d, got %d", maxHarnessModels, len(models))
	}
}

func TestParseHarnessModelsIgnoresProseOutsideTheTable(t *testing.T) {
	if models := parseHarnessModels("No models available. Configure a provider first.\n"); len(models) != 0 {
		t.Fatalf("prose parsed as models: %+v", models)
	}
}
