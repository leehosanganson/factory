package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/leehosanganson/factory/internal/localstack"
)

const composeInitUsage = "usage: factory compose init [--share NAME|off [--check-share]] [--runtime-dir DIR] [--env-file FILE] [--harness claude|pi|codex|opencode|gemini|LIST|all] [--claude-credentials FILE] [--pi-dir DIR] [--sandbox-image NAME@sha256:DIGEST --docker-gid GID [--gateway-upstream URL]]"

func runCompose(args []string, out io.Writer) error {
	if len(args) > 0 && args[0] == "backup" {
		return runStackBackup("compose", args[1:], out)
	}
	if len(args) > 0 && args[0] == "restore" {
		return runStackRestore("compose", args[1:], out)
	}
	if len(args) == 1 && args[0] == "prepare" {
		return runComposePrepare(out)
	}
	if len(args) == 1 && args[0] == "worker" {
		return runComposeWorker()
	}
	if len(args) == 0 || args[0] != "init" {
		return fmt.Errorf("%s", composeInitUsage)
	}
	flags := flag.NewFlagSet("compose init", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	share := flags.String("share", "", "share at this DNS name, or off for this computer only")
	check := flags.Bool("check-share", false, "check sharing settings without writing files")
	runtimeDir := flags.String("runtime-dir", ".local/factory-runtime", "private runtime directory")
	envFile := flags.String("env-file", ".env", "Compose environment file")
	piDir := flags.String("pi-dir", "", "Pi agent directory to copy auth.json and models.json from")
	harness := flags.String("harness", "claude", "Worker coding agents: claude, pi, codex, opencode, gemini, a comma list of them, or all")
	claudeCredentials := flags.String("claude-credentials", "", "host path of a Claude Code credentials file to mount into the Worker")
	sandboxImage := flags.String("sandbox-image", "", "run agents in the per-job Docker sandbox with this pinned agent image; without it agents run in the Worker and the env file records FACTORY_SANDBOX=0")
	dockerGID := flags.Int("docker-gid", -1, "group ID that owns the Docker socket, for the sandboxed Worker")
	gatewayUpstream := flags.String("gateway-upstream", "", "model API origin the sandbox's gateway calls instead of each provider's official API")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return fmt.Errorf("%s", composeInitUsage)
	}
	absolute, err := filepath.Abs(*runtimeDir)
	if err != nil {
		return err
	}
	options := localstack.Options{
		Share:             *share,
		RuntimeDir:        absolute,
		EnvFile:           *envFile,
		PiDir:             *piDir,
		Harness:           *harness,
		ClaudeCredentials: *claudeCredentials,
		SandboxImage:      *sandboxImage,
		DockerGID:         *dockerGID,
		GatewayUpstream:   *gatewayUpstream,
		UID:               os.Getuid(),
		GID:               os.Getgid(),
	}
	if *check {
		if *share == "" {
			return fmt.Errorf("--check-share needs --share with a name or off")
		}
		return localstack.CheckShare(options)
	}
	report, err := localstack.Init(options)
	if err != nil {
		return err
	}
	for _, path := range report.Created {
		fmt.Fprintf(out, "created %s\n", path)
	}
	for _, path := range report.Updated {
		fmt.Fprintf(out, "updated %s\n", path)
	}
	fmt.Fprintf(out, "kept %d existing file(s)\n", len(report.Kept))
	for _, warning := range report.Warnings {
		fmt.Fprintf(out, "warning: %s\n", warning)
	}
	switch *harness {
	case "pi":
		if _, err := os.Stat(filepath.Join(absolute, "pi", "auth.json")); err != nil {
			fmt.Fprintln(out, "note: no Pi credentials yet; rerun with --pi-dir to let the Worker run tasks")
		}
	case "claude":
		// The sandbox never uses the mounted login; make up explains the options.
		if env, _ := os.ReadFile(*envFile); *sandboxImage == "" && *claudeCredentials == "" && !strings.Contains(string(env), "CLAUDE_CREDENTIALS_FILE=") {
			fmt.Fprintln(out, "note: no Claude Code login yet; rerun with --claude-credentials (make up does this when ~/.claude/.credentials.json exists)")
		}
	}
	if report.ShareNotice != "" {
		fmt.Fprintln(out, report.ShareNotice)
	}
	return nil
}
