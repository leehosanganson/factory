package runtime

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"

	restapi "github.com/leehosanganson/factory/internal/api"
	restserver "github.com/leehosanganson/factory/internal/server"
)

func (h nativeHarness) capabilities() []restapi.Capability {
	var items []restapi.Capability
	for _, d := range h.declarations {
		items = append(items, restapi.Capability{ID: d.ID, Kind: d.Kind, Label: d.Label, State: h.checkCapability(d)})
	}
	return items
}

func (h nativeHarness) checkCapability(d restserver.CapabilityDeclaration) string {
	if d.Check == "declared" {
		return "reported"
	}
	if h.host != nil || h.sandbox != nil || h.adapter == "a2a-pi" {
		return "unknown"
	}
	if d.Check == "executable" {
		// A relative PATH entry would resolve against a different working directory in a job.
		dirs := filepath.SplitList(os.Getenv("PATH"))
		if len(dirs) == 0 {
			return "unknown"
		}
		for _, dir := range dirs {
			if !filepath.IsAbs(dir) {
				return "unknown"
			}
			file := filepath.Join(dir, d.Name)
			if _, err := exec.LookPath(file); err == nil {
				return "available"
			} else if !errors.Is(err, os.ErrNotExist) {
				return "unknown"
			}
		}
		return "missing"
	}
	home := os.Getenv("HOME")
	var roots []string
	switch h.adapter {
	case "claude":
		roots = []string{nonEmpty(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude"))}
	case "pi":
		roots = []string{nonEmpty(os.Getenv("PI_CODING_AGENT_DIR"), filepath.Join(home, ".pi", "agent")), filepath.Join(home, ".agents")}
	default:
		return "unknown"
	}
	for _, root := range roots {
		if !filepath.IsAbs(root) {
			return "unknown"
		}
		info, err := os.Stat(filepath.Join(root, "skills", d.Name, "SKILL.md"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return "unknown"
		}
		return "available"
	}
	return "missing"
}
