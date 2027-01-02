package runtime

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	restapi "github.com/leehosanganson/factory/internal/api"
	restserver "github.com/leehosanganson/factory/internal/server"
)

const (
	capabilityInterval = 2 * time.Second
	// capabilityLifetime matches how long the Controller trusts a report.
	capabilityLifetime = 15 * time.Second
)

// startCapabilityChecks looks for each setup's listed tools and skills apart from the reports, because a lookup on a
// slow file system can block. Each setup has one goroutine, so its checks never overlap. Cancellation stops
// further checks but cannot interrupt a file system lookup already in progress.
func (c *remoteWorkerClient) startCapabilityChecks(ctx context.Context) {
	c.harnessMu.Lock()
	defer c.harnessMu.Unlock()
	for _, run := range c.harnessRuns {
		if run.harness != "" || len(run.native.declarations) == 0 {
			continue
		}
		native := run.native
		go func() {
			for ctx.Err() == nil {
				started := time.Now()
				items := native.capabilities(ctx)
				if ctx.Err() != nil {
					return
				}
				c.harnessMu.Lock()
				run.checks, run.checkedAt = items, started
				c.harnessMu.Unlock()
				select {
				case <-ctx.Done():
				case <-time.After(capabilityInterval):
				}
			}
		}()
	}
}

// capabilities is what a report says now. The caller holds harnessMu. Without a recent check only the owner's own
// claims stand.
func (r *harnessAgentRun) capabilities() []restapi.Capability {
	if time.Since(r.checkedAt) < capabilityLifetime {
		return r.checks
	}
	return r.native.listCapabilities(func(d restserver.CapabilityDeclaration) string {
		if d.Check == "declared" {
			return "reported"
		}
		return "unknown"
	})
}

func (h nativeHarness) capabilities(ctx context.Context) []restapi.Capability {
	return h.listCapabilities(func(d restserver.CapabilityDeclaration) string {
		if ctx.Err() != nil {
			return "unknown"
		}
		return h.checkCapability(d)
	})
}

// listCapabilities copies only the public part of each declaration.
func (h nativeHarness) listCapabilities(state func(restserver.CapabilityDeclaration) string) []restapi.Capability {
	var items []restapi.Capability
	for _, d := range h.declarations {
		items = append(items, restapi.Capability{ID: d.ID, Kind: d.Kind, Label: d.Label, State: state(d)})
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
			lookup := h.lookPath
			if lookup == nil {
				lookup = exec.LookPath
			}
			if _, err := lookup(file); err == nil {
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
