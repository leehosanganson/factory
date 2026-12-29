package restserver

import (
	"strings"
	"testing"
)

func TestCapabilityDeclarations(t *testing.T) {
	valid := CapabilityDeclaration{ID: "git", Label: "Git", Kind: "tool", Check: "executable", Name: "git"}
	profile := RemoteHarnessConfig{Adapter: "pi", Capabilities: []CapabilityDeclaration{valid}}
	if !validDeclarations(profile) {
		t.Fatal("valid item rejected")
	}
	for _, bad := range []string{"../git", "/bin/git", "git status", "git;echo", ""} {
		profile.Capabilities[0].Name = bad
		if validDeclarations(profile) {
			t.Error("accepted an unsafe name")
		}
	}
	profile.Capabilities = []CapabilityDeclaration{valid, valid}
	if validDeclarations(profile) {
		t.Error("accepted a duplicate")
	}
	profile.Capabilities = nil
	for i := 0; i <= MaxCapabilities; i++ {
		item := valid
		item.ID = strings.Repeat("a", i+1)
		profile.Capabilities = append(profile.Capabilities, item)
		if validDeclarations(profile) != (i < MaxCapabilities) {
			t.Errorf("unexpected limit at %d items", i+1)
		}
	}
}
