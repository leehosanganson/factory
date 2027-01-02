package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	"github.com/leehosanganson/factory/internal/factory"
	"github.com/leehosanganson/factory/internal/gateway"
	"github.com/leehosanganson/factory/internal/issue/poller"
	"github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/server"
	serverruntime "github.com/leehosanganson/factory/internal/server/runtime"
	workerruntime "github.com/leehosanganson/factory/internal/worker/runtime"
	"github.com/leehosanganson/factory/internal/workflow"
)

var version = "dev"

var versionCommands = []helpCommand{
	{"factory server upgrade", "Back up the server and check this version before opening it."},
	{"factory server rollback [--yes]", "Go back to the previous version and data. Confirm with --yes to set later changes aside."},
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "factory:", err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out, errOut io.Writer) error {
	if err := validateImageRoleArgs(os.Getenv("FACTORY_IMAGE_ROLE"), args); err != nil {
		return err
	}
	if len(args) > 0 {
		if err := rejectRemovedAlias(args); err != nil {
			return err
		}
		if err := validateNestedCommand(args); err != nil {
			return err
		}
		if commandHelpRequested(args) {
			printCommandHelp(out, args)
			return nil
		}
		if args[0] == "__job-worker" {
			if len(args) != 3 {
				return fmt.Errorf("invalid private worker invocation")
			}
			return factory.RunJobWorker(args[1], args[2])
		}
		if args[0] == "__monitor-worker" {
			cfg, err := factory.LoadConfig("")
			if err != nil {
				return err
			}
			return factory.MonitorCommand(append([]string{"--worker"}, args[1:]...), cfg, "", in, out, errOut)
		}
		if len(args) > 1 && (args[0] == "version" || args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
			return fmt.Errorf("%s does not accept extra arguments", args[0])
		}
		switch args[0] {
		case "setup-token":
			if len(args) != 1 || os.Getenv("FACTORY_IMAGE_ROLE") != "controller" {
				return errors.New("setup-token is available only inside the controller container")
			}
			token, err := os.ReadFile("/var/lib/factory/setup/setup-token")
			if err != nil {
				return errors.New("setup token unavailable")
			}
			_, err = fmt.Fprintln(out, strings.TrimSpace(string(token)))
			return err
		case "version":
			fmt.Fprintln(out, version)
			return nil
		case "install":
			return runInstalledServer("install", args[1:], out)
		case "start", "stop", "status":
			return runLauncher(args[0], args[1:], out)
		case "probe":
			return runProbe(args[1:], out)
		case "compose":
			return runCompose(args[1:], out)
		case "rest":
			return runRESTClient(args[1:], out)
		case "doctor":
			if len(args) != 1 {
				return fmt.Errorf("usage: factory doctor")
			}
			return runDoctor(out)
		case "worker":
			if len(args) > 1 && (args[1] == "install" || args[1] == "status" || args[1] == "uninstall") {
				return runWorkerService(args[1:], out)
			}
			if len(args) > 1 && args[1] == "check" {
				return runWorkerCheck(args[2:], out)
			}
			if len(args) > 1 && args[1] == "join" {
				return runWorkerJoin(args[2:], in, out)
			}
			if len(args) > 1 && args[1] == "remote" {
				check := len(args) == 5 && args[4] == "--check"
				if check {
					args = args[:4]
				}
				configPath, err := parseWorkerOptions(args[2:])
				if err != nil {
					return err
				}
				config, err := restserver.LoadRemoteWorkerConfig(configPath)
				if err != nil {
					return err
				}
				ctx, stop := foregroundContext()
				defer stop()
				if check {
					return workerruntime.CheckRemoteWorker(ctx, config)
				}
				return workerruntime.RunRemoteWorker(ctx, config)
			}
			configPath, err := parseWorkerOptions(args[1:])
			if err != nil {
				return err
			}
			config, err := restserver.LoadWorkerConfig(configPath)
			if err != nil {
				return err
			}
			ctx, stop := foregroundContext()
			defer stop()
			return workerruntime.RunWorker(ctx, config)
		case "intake-owner":
			return runIntakeOwnerCommand(args[1:], out)
		case "gateway":
			configPath, err := parseGatewayOptions(args[1:])
			if err != nil {
				return err
			}
			config, err := restserver.LoadGatewayConfig(configPath)
			if err != nil {
				return err
			}
			ctx, stop := foregroundContext()
			defer stop()
			return gateway.Serve(ctx, config)
		case "issue-poller":
			if len(args) > 1 && (args[1] == "list" || args[1] == "resolve") {
				ctx, stop := foregroundContext()
				defer stop()
				return poller.OperatorCommand(ctx, args[1:], out)
			}
			configPath, err := parseIssuePollerOptions(args[1:])
			if err != nil {
				return err
			}
			config, err := poller.LoadConfig(configPath)
			if err != nil {
				return err
			}
			ctx, stop := foregroundContext()
			defer stop()
			return poller.Run(ctx, config)
		case "server":
			if len(args) > 1 && installedAction(args[1]) {
				return runInstalledServer(args[1], args[2:], out)
			}
			if len(args) > 1 && args[1] == "doctor" {
				configPath, err := parseServerDoctorOptions(args[2:])
				if err != nil {
					return err
				}
				config, err := restserver.LoadConfig(configPath)
				if err != nil && !errors.Is(err, restserver.ErrDSNFile) {
					fmt.Fprintln(out, "REST server preflight (local-only)")
					fmt.Fprintln(out, "config: invalid")
					return fmt.Errorf("REST server config is missing or invalid")
				}
				return runServerDoctor(out, config)
			}
			if len(args) > 1 && args[1] == "bundle" {
				return runServerBundle(args[2:], out)
			}
			if len(args) > 1 && args[1] == "restore" {
				return runStackRestore("server", args[2:], out)
			}
			if len(args) > 1 && args[1] == "backup" {
				if !slices.Contains(args[2:], "--config") {
					return runStackBackup("server", args[2:], out)
				}
				configPath, destination, err := parseServerBackupOptions(args[2:])
				if err != nil {
					return err
				}
				config, err := restserver.LoadConfig(configPath)
				if err != nil {
					return err
				}
				if config.Persistence.Backend != restserver.PersistenceBackendSQLite {
					return errors.New("server backup requires configured SQLite persistence")
				}
				return restjobs.BackupSQLiteDatabase(context.Background(), config.Persistence.Path, destination)
			}
			configPath, err := parseServerOptions(args[1:])
			if err != nil {
				return err
			}
			var config restserver.Config
			if os.Getenv("FACTORY_IMAGE_ROLE") == "controller" {
				config, err = restserver.LoadControlPlaneConfig(configPath)
			} else {
				config, err = restserver.LoadConfig(configPath)
			}
			if err != nil {
				return err
			}
			ctx, stop := foregroundContext()
			defer stop()
			return serverruntime.Run(ctx, config)
		case "help":
			printRootHelp(out)
			return nil
		case "-h", "--help":
			printRootHelp(out)
			return nil
		case "run":
			cfg, err := factory.LoadConfig("")
			if err != nil {
				return err
			}
			ctx, stop := foregroundContext()
			defer stop()
			return factory.RunCommand(ctx, args[1:], cfg, out)
		case "job":
			cfg, err := factory.LoadConfig("")
			if err != nil {
				return err
			}
			workdir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("get target repository directory: %w", err)
			}
			ctx, stop := foregroundContext()
			defer stop()
			stdin, inputIsFile := inputFile(in)
			stdout, outputIsFile := out.(*os.File)
			watchTerminal := inputIsFile && outputIsFile && isTerminal(stdin) && isTerminal(stdout) && strings.TrimSpace(os.Getenv("TERM")) != "dumb"
			return factory.JobCommandContextWithTerminal(ctx, args[1:], cfg, workdir, in, out, watchTerminal)
		case "monitor":
			cfg, err := factory.LoadConfig("")
			if err != nil {
				return err
			}
			workdir, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("get current directory: %w", err)
			}
			return factory.MonitorCommand(args[1:], cfg, workdir, in, out, errOut)
		case "work":
			cfg, err := factory.LoadConfig("")
			if err != nil {
				return err
			}
			ctx, stop := foregroundContext()
			defer stop()
			return factory.WorkCommand(ctx, args[1:], cfg, out)
		case "implement":
			gate, detached, task, err := parseWorkflowOptions(args[1:])
			if err != nil {
				return err
			}
			if gate && detached {
				return fmt.Errorf("factory implement --gate cannot be combined with --detach")
			}
			if detached {
				return startDetachedImplementation(strings.Join(task, " "), out)
			}
			ctx, stop := foregroundContext()
			defer stop()
			return runPipelineContext(ctx, task, gate, in, out)
		case "tidy":
			gate, detached, task, err := parseWorkflowOptions(args[1:])
			if err != nil {
				return err
			}
			if gate && detached {
				return fmt.Errorf("factory tidy --gate cannot be combined with --detach")
			}
			if detached {
				description := strings.TrimSpace(strings.Join(task, " "))
				if description == "" {
					description = "Review, fix, document, and verify the target repository without publishing changes."
				}
				return startDetachedTidy(description, out)
			}
			if len(task) != 0 {
				return fmt.Errorf("factory tidy accepts only --gate; use --detach with a description for a detached job")
			}
			ctx, stop := foregroundContext()
			defer stop()
			return runCleanContext(ctx, gate, in, out, errOut)
		default:
			if args[0] == "--gate" {
				gate, detached, task, err := parseWorkflowOptions(args)
				if err != nil {
					return err
				}
				if gate && detached {
					return fmt.Errorf("factory implement --gate cannot be combined with --detach")
				}
				ctx, stop := foregroundContext()
				defer stop()
				return runPipelineContext(ctx, task, gate, in, out)
			}
			return fmt.Errorf("unknown command %q (try factory help)", args[0])
		}
	}
	if launcherByDefault(in, out) {
		return runDoubleClick(out)
	}
	ctx, stop := foregroundContext()
	defer stop()
	return runPipelineContext(ctx, nil, false, in, out)
}

func validateImageRoleArgs(role string, args []string) error {
	if role == "" {
		return nil
	}
	if role == "controller" {
		if len(args) == 1 && (args[0] == "version" || args[0] == "setup-token") || len(args) > 0 && args[0] == "probe" {
			return nil
		}
		// The sandboxed Compose stack runs the model gateway from this image.
		if slices.Equal(args, []string{"gateway", "--config", "/etc/factory/gateway.json"}) {
			return nil
		}
		if len(args) != 3 || args[0] != "server" || args[1] != "--config" {
			return errors.New("controller image only supports the REST control plane")
		}
		if args[2] != "/etc/factory/server.json" {
			return errors.New("controller image requires config /etc/factory/server.json")
		}
		return nil
	}
	if role == "remote-worker" {
		// The image-only Compose stack prepares its files and starts its Worker with these.
		if slices.Equal(args, []string{"compose", "prepare"}) || slices.Equal(args, []string{"compose", "worker"}) {
			return nil
		}
		if len(args) == 1 && args[0] == "version" || slices.Equal(args, []string{"worker", "remote", "--config", "/etc/factory/remote-worker.json"}) || slices.Equal(args, []string{"worker", "remote", "--config", "/etc/factory/remote-worker.json", "--check"}) {
			return nil
		}
		// Only looks, at the same config.
		if len(args) > 1 && args[0] == "worker" && args[1] == "check" {
			if rest := slices.DeleteFunc(slices.Clone(args[2:]), func(arg string) bool { return arg == "--json" }); len(rest) == 0 || slices.Equal(rest, []string{"--config", imageWorkerConfig}) {
				return nil
			}
		}
		return errors.New("remote worker image only supports the configured HTTP Worker")
	}
	if role == "worker" {
		if len(args) == 1 && args[0] == "version" {
			return nil
		}
		if len(args) != 3 || args[0] != "worker" || args[1] != "--config" {
			return errors.New("worker image only supports the PostgreSQL job worker")
		}
		if args[2] != "/etc/factory/worker.json" {
			return errors.New("worker image requires config /etc/factory/worker.json")
		}
		return nil
	}
	return fmt.Errorf("unknown Factory image role %q", role)
}

func validateNestedCommand(args []string) error {
	if len(args) < 2 || args[1] == "" || strings.HasPrefix(args[1], "-") {
		return nil
	}
	switch args[0] {
	case "server":
		if strings.ContainsAny(args[1], "./\\") {
			return nil
		}
		switch args[1] {
		case "doctor", "backup", "restore", "bundle", "help", "status", "stop", "logs", "uninstall", "upgrade", "rollback":
			return nil
		default:
			return fmt.Errorf("unknown server subcommand %q (try factory server help)", args[1])
		}
	case "issue-poller":
		switch args[1] {
		case "list", "resolve", "help":
			return nil
		default:
			return fmt.Errorf("unknown issue-poller command %q (try factory issue-poller help)", args[1])
		}
	case "intake-owner":
		switch args[1] {
		case "register", "inspect", "transfer", "help":
			return nil
		default:
			return fmt.Errorf("unknown intake-owner action %q (try factory intake-owner help)", args[1])
		}
	}
	return nil
}

func rejectRemovedAlias(args []string) error {
	if len(args) == 0 {
		return nil
	}
	switch args[0] {
	case "pipeline", "clean":
		return fmt.Errorf("unknown command %q (try factory help)", args[0])
	}
	if len(args) > 1 {
		if args[0] == "job" || args[0] == "run" {
			if args[1] == "show" {
				return fmt.Errorf("unknown %s subcommand %q (try factory %s help)", args[0], args[1], args[0])
			}
		}
		if args[0] == "monitor" && args[1] == "describe" {
			return fmt.Errorf("unknown monitor subcommand %q (try factory monitor help)", args[1])
		}
	}
	return nil
}

func commandHelpRequested(args []string) bool {
	if len(args) < 2 {
		return false
	}
	if args[0] == "server" {
		if len(args) == 2 && (args[1] == "-h" || args[1] == "--help" || args[1] == "help") {
			return true
		}
		if len(args) == 3 && (installedAction(args[1]) || args[1] == "doctor" || args[1] == "backup" || args[1] == "restore" || args[1] == "bundle") && (args[2] == "-h" || args[2] == "--help" || args[2] == "help") {
			return true
		}
		return len(args) == 4 && args[1] == "bundle" && (args[2] == "create" || args[2] == "verify" || args[2] == "inspect" || args[2] == "restore") && (args[3] == "-h" || args[3] == "--help" || args[3] == "help")
	}
	switch args[0] {
	case "implement", "tidy", "job", "run", "monitor", "work", "rest", "doctor", "worker", "gateway", "issue-poller", "intake-owner", "probe", "compose", "install", "start", "stop", "status":
		for _, arg := range args[1:] {
			if arg == "-h" || arg == "--help" || arg == "help" && len(args) == 2 {
				return true
			}
		}
	}
	return false
}

func printCommandHelp(out io.Writer, args []string) {
	command, subcommand := args[0], ""
	if len(args) > 1 {
		subcommand = args[1]
	}
	if command == "server" && subcommand == "bundle" && len(args) > 2 {
		subcommand += "/" + args[2]
	}
	canonical := command

	var title string
	var commands []helpCommand
	var paragraphs []string
	switch canonical {
	case "install":
		fmt.Fprintln(out, installUsage)
		fmt.Fprintln(out, "Start a Docker server on this computer with sign-in and the sandbox on.\nUse --share off to stop sharing. Use --public with a domain name for public HTTPS.\nRun factory install again to start it with saved settings.")
		return
	case "rest":
		title = "REST job client"
		commands = restClientHelp()
	case "start", "stop", "status":
		title = "Desktop launcher"
		commands = []helpCommand{
			{"factory start", "Prepare Factory's private state, pull or reuse its images, start the stack, and open the setup page."},
			{"factory stop", "Stop the stack and keep its volumes."},
			{"factory status", "Show the address and whether Factory answers."},
		}
		paragraphs = []string{"State lives in FACTORY_HOME, or the user configuration directory's Factory folder. FACTORY_IMAGE_TAG selects the image tag (a development build needs it set), FACTORY_REGISTRY the registry, FACTORY_UI_PORT the port (otherwise 8443 or the next free port), FACTORY_SKIP_PULL=1 skips pulling, and FACTORY_NO_BROWSER=1 leaves the browser closed."}
	case "compose":
		title = "Local Compose stack"
		commands = []helpCommand{{"factory compose init [--share <name|off> [--check-share]] [--runtime-dir <dir>] [--env-file <file>] [--harness claude|pi|codex|opencode|gemini|LIST|all] [--claude-credentials <file>] [--pi-dir <dir>] [--sandbox-image <name@sha256:digest> --docker-gid <gid> [--gateway-upstream <url>]]", "Create the private files the local Compose stack needs; --sandbox-image runs agents in the per-job Docker sandbox."},
			{"factory compose backup [--destination <dir>] [--wait <duration>]", "Save everything the stack keeps in one private file, ~/factory-backups by default."},
			{"factory compose restore [--replace] <backup-file>", "Check a backup and restore it; --replace sets an existing Factory's data aside first."},
			{"factory compose restore --recover", "Undo or finish a restore that was interrupted."}}
		paragraphs = []string{"Writes .env (PostgreSQL password, runtime directory, user and group IDs) and .local/factory-runtime with Controller and Worker configuration, random secrets, and an initial Git checkout. Existing files are kept, never overwritten. --pi-dir copies only auth.json and models.json. make up runs init for you.", "Run backup and restore in the folder that holds docker-compose.yaml. A backup waits for running jobs, then stops the Controller and Worker while it copies. It holds secrets, but not the coding agent's login. See docs/guides/compose-backup-restore.md."}
	case "doctor":
		title = "Setup diagnostics"
		commands = []helpCommand{{"factory doctor", "Check config and required executables without starting work."}}
	case "worker":
		title = "REST job worker"
		commands = []helpCommand{
			{"factory worker join <address> [<code>] [--certificate <fingerprint>] [--no-sandbox]", "Let this computer work for a Factory server, with the line and the code that an admin of it made. Without the code it asks for it, or reads one line of standard input."},
			{"factory worker install [--compose-dir <folder>] [--no-sandbox]", "Install or update a Linux user service, for Compose or after factory worker join. Build with make build. Only --no-sandbox gives agents full account access."},
			{"factory worker check [--config <absolute-path>] [--json]", "Say what this computer has and what it lacks: programs, agents and their versions, sandbox and sign-in. It changes nothing, also while the Worker runs."},
			{"factory worker status [--json]", "Check the host Worker. Success means connected."},
			{"factory worker uninstall", "Remove the user service, or what factory worker join wrote, not your projects or logins."},
			{"factory worker --config <absolute-path>", "Start a PostgreSQL-backed worker without an HTTP listener."}, {"factory worker remote --config <absolute-path>", "Start a standalone HTTP-polling worker without PostgreSQL access."}}
		paragraphs = []string{"The direct worker uses a worker-mode server JSON config and shared PostgreSQL persistence. Worker mode supports PostgreSQL workers; caller API credentials are not required. The remote worker uses a separate strict config with a Controller URL, shared credential file, worker identity, trusted repository roots, and local harness profiles. Remote HTTP is restricted to localhost; use HTTPS for all other Controller URLs. The direct worker requires matching limits.workers."}
	case "implement":
		title = "Implement workflow"
		commands = []helpCommand{
			{"factory implement [-d|--detach] [--gate] [description...]", "Start an implementation workflow; --gate runs in the foreground."},
		}
	case "tidy":
		title = "Tidy workflow"
		commands = []helpCommand{
			{"factory tidy [-d|--detach] [--gate] [description...]", "Review, fix, document, and verify; detached mode returns immediately."},
		}
	case "job":
		title = "Detached jobs"
		commands, paragraphs = jobHelp(subcommand)
	case "run":
		title = "Gated runs"
		commands, paragraphs = runHelp(subcommand)
	case "monitor":
		title = "Monitor management"
		commands, paragraphs = monitorHelp(subcommand)
	case "work":
		title = "Issue work requests"
		commands, paragraphs = workHelp(subcommand)
	case "gateway":
		title = "Model gateway"
		commands = []helpCommand{{"factory gateway --config <absolute-path>", "Start the model gateway that holds provider API keys for sandboxed jobs."}}
		paragraphs = []string{"The strict JSON config names a listener for sandbox traffic, a separate admin listener bound to one IP address (never a wildcard) with a generated bearer secret file, the model provider upstreams with optional static key files, and default per-attempt budgets. It never logs keys or tokens. See docs/reference/model-gateway.md."}
	case "intake-owner":
		title = "GitHub issue intake owner"
		commands = []helpCommand{{"factory intake-owner register --config <path> --source <owner/repo> --label <label> --kind webhook|poller", "Assign one exact source/label pair before starting its adapter."}, {"factory intake-owner inspect --config <path> --source <owner/repo> --label <label>", "Show the current sticky owner and append-only transfer audit."}, {"factory intake-owner transfer --config <path> --source <owner/repo> --label <label> --kind webhook|poller --attest <statement>", "Transfer ownership after stopping the old adapter and reconciling source effects."}}
		paragraphs = []string{"Uses the PostgreSQL job database. Transfer attestation is an operator statement, not machine proof; stop old binaries before migrating. Different databases and old binaries cannot be fenced remotely."}
	case "issue-poller":
		title = "GitHub issue poller"
		commands = []helpCommand{{"factory issue-poller --config <absolute-path>", "Start a dedicated allowlisted GitHub issue admission process."}, {"factory issue-poller list --config <absolute-path> [--limit <1..100>]", "List safe unresolved quarantine/operator outcomes."}, {"factory issue-poller resolve --config <absolute-path> --source <owner/repo> --issue <number> --version <sha256>", "Record explicit handling of one unresolved issue-poller outcome."}}
		paragraphs = []string{"Requires PostgreSQL shared with factory server/worker. Issue work enters the ordinary durable job queue; issue state and job delivery status remain distinct. Ledger queries expose identity/version/reason class only, not issue text or secrets."}
	case "server":
		if subcommand == "upgrade" || subcommand == "rollback" {
			title = "Change the installed server version"
			commands = versionCommands
			break
		}
		if subcommand == "doctor" {
			title = "REST server preflight"
			commands = []helpCommand{{"factory server doctor --config <absolute-path>", "Check strict config and local prerequisites without starting the server."}}
			paragraphs = []string{"Local-only, read-only checks. Provider reachability is not tested; no database is opened or created and no listener or workflow is started."}
			break
		}
		if subcommand == "backup" {
			title = "Server backup"
			commands = []helpCommand{{"factory server backup [--destination DIR] [--wait DURATION]", "Save the installed server in one private file. Default: ~/factory-backups, wait up to 10 minutes."}, {"factory server backup --config <absolute-path> --destination <absolute-path>", "Create a consistent online SQLite database backup."}}
			paragraphs = []string{"The installed server stops briefly. Keep the file private: it holds passwords and keys and is not encrypted.", "With --config: SQLite-only. The server may remain running; the backup contains the database, not separate retained workspaces. The destination directory must already exist and be private."}
			break
		}
		if subcommand == "restore" {
			title = "Restore an installed server"
			commands = []helpCommand{{"factory server restore [--replace] FILE", "Restore a server backup. --replace sets existing data aside."}, {"factory server restore --recover", "Undo or finish an interrupted restore."}}
			paragraphs = []string{"Use only trusted backups. Run factory install afterwards. A new server starts on this computer only."}
			break
		}
		if subcommand == "bundle" || strings.HasPrefix(subcommand, "bundle/") {
			title = "Portable recovery bundle"
			commands = []helpCommand{
				{"factory server bundle create --config <absolute-path> --destination <absolute-path>", "Create a SQLite and retained-workspace recovery bundle."},
				{"factory server bundle verify --source <absolute-path>", "Validate a recovery bundle without extracting it."},
				{"factory server bundle inspect --source <absolute-path>", "Display bounded recovery bundle job metadata."},
				{"factory server bundle restore --source <absolute-path> --destination <absolute-path>", "Restore a verified bundle into a new private directory."},
			}
			paragraphs = []string{"Bundle creation is SQLite-only and requires a stopped server and stopped workspace writers. Verify and inspect accept only a source; restore accepts a source and destination. Bundles do not replay interrupted work."}
			if strings.HasPrefix(subcommand, "bundle/") {
				selected := strings.TrimPrefix(subcommand, "bundle/")
				for _, command := range commands {
					if strings.Contains(command.usage, "bundle "+selected+" ") {
						commands = []helpCommand{command}
						break
					}
				}
			}
			break
		}
		title = "REST API server"
		commands = []helpCommand{
			{"factory server backup [--destination DIR] [--wait DURATION]", "Save the installed server in a private file."},
			{"factory server restore [--replace] FILE | --recover", "Restore an installed server or recover an interrupted restore."},
			versionCommands[0], versionCommands[1],
			{"factory server status|stop|logs|uninstall", "Manage a Docker server created by factory install. Uninstall keeps data."},
			{"factory server --config <absolute-path>", "Start the local REST job service using a server-only JSON config."},
			{"factory server doctor --config <absolute-path>", "Check local config and prerequisites without starting the server."},
			{"factory server backup --config <absolute-path> --destination <absolute-path>", "Create a consistent SQLite online backup."},
			{"factory server bundle create --config <absolute-path> --destination <absolute-path>", "Create a stopped-server SQLite and retained-workspace recovery bundle."},
			{"factory server bundle verify --source <absolute-path>", "Validate a recovery bundle without extracting it."},
			{"factory server bundle inspect --source <absolute-path>", "Display bounded recovery bundle job metadata."},
			{"factory server bundle restore --source <absolute-path> --destination <absolute-path>", "Restore a verified bundle into a new private directory."},
		}
		paragraphs = []string{"The REST API uses a shared API key and executes the configured Factory workflow locally. Server doctor is local-only; provider reachability is not tested. See docs/guides/sqlite-backup.md for backup and docs/guides/interrupted-work.md for recovery."}
	}
	width := detectHelpWidth(out)
	_, noColor := os.LookupEnv("NO_COLOR")
	color := helpOutputIsTerminal(out) && !noColor && width >= 40
	if width <= 0 {
		width = 80
	}
	style := func(text string) string {
		if color {
			return "\033[1;34m" + text + "\033[0m"
		}
		return text
	}
	fmt.Fprintln(out, style("factory - "+title))
	if len(commands) > 0 {
		printHelpCommands(out, commands, width)
	}
	for _, paragraph := range paragraphs {
		for _, line := range wrapHelpText(paragraph, width) {
			fmt.Fprintln(out, line)
		}
	}
}

func jobHelp(subcommand string) ([]helpCommand, []string) {
	all := []helpCommand{
		{"factory job start implementation <description>", "Start an implementation job."},
		{"factory job start tidy <description>", "Start a nonpublishing tidy job."},
		{"factory job start monitor <description>", "Start a PR monitor."},
		{"factory job list [--json] [--details] [--limit <n>] [--scan-limit <n>] [--status <status>] [--type <type>]", "List detached jobs; --json emits stable machine-readable inspection output and --details adds safe session metadata."},
		{"Job list filters", "Status: queued, running, complete, closed, failed, stopped, cancelled, interrupted, recoverable_failure. Type: implementation, tidy, monitor. Filters affect listing only, not execution or recovery."},
		{"Scan bound", "--scan-limit processes at most N valid job directories in filesystem iteration order before filtering/display limit; later records may be omitted. Omitted jobs remain addressable by ID. Omission does not protect a specific status; use an unbounded list to inspect all history."},
		{"Example", "factory job list --scan-limit 100 --status failed"},
		{"Full history", "factory job list without --scan-limit reconciles all records; use factory job get <id> for a known record and inspect interrupted/failed jobs before recovery."},
		{"JSON output", "--details requires --json. JSON is a read-only inspection interface; errors are written to stderr. See docs/reference/jobs.md for schema version 1 and redaction."},

		{"factory job get <id> [--json] [--details]", "Show job status; --json emits stable machine-readable inspection output and --details adds safe session metadata."},
		{"factory job logs <id> [--session <id>] [--follow]", "Read or follow logs."},
		{"factory job attach <id>", "Follow worker output."},
		{"factory job stop <id>", "Request cancellation."},
		{"factory job watch <id>...", "Refresh selected job status and latest activity, with monitor phase, check freshness, and recent events."},
		{"Configuration: detached_job_max_concurrency", "Optional active detached-job cap (1–64) across shared state; omitted means unlimited. Independent of implementation subtask parallelism."},
		{"Configuration: worktree_parent", "Parent path template for implementation and monitor worktrees; {repo} is the primary checkout name."},
	}
	return selectCommandHelp(all, subcommand, "")
}

func runHelp(subcommand string) ([]helpCommand, []string) {
	all := []helpCommand{
		{"factory run list [--limit <n>]", "List gated runs, optionally limited to the newest positive number of runs."},
		{"factory run get <id> [--details]", "Show run status; --details includes metadata."},
		{"factory run events <id> [--follow]", "Read or follow events."},
		{"factory run stop <id>", "Request cancellation."},
	}
	return selectCommandHelp(all, subcommand, "")
}

func monitorHelp(subcommand string) ([]helpCommand, []string) {
	all := []helpCommand{
		{"factory monitor <description>", "Start monitoring an open PR."},
		{"factory monitor list [--limit <n>]", "List monitor jobs, optionally limited to the newest positive number of jobs."},
		{"factory monitor get <id> [--details]", "Show concise phase, latest PR check, and pending approval; --details includes proposals, recent events, and diagnostics."},
		{"factory monitor approve <id>", "Approve a proposal with a scope."},
		{"factory monitor reject <id>", "Reject a pending proposal."},
		{"factory monitor stop <id>", "Stop monitoring."},
		{"factory monitor reset <id>", "Reset a recoverable failure."},
	}
	return selectCommandHelp(all, subcommand, "")
}

func workHelp(subcommand string) ([]helpCommand, []string) {
	all := []helpCommand{
		{"factory work submit --tracker <provider> --issue <issue-ref> --code-host <provider> --repository <repo> [--dedup-key <key>]", "Queue a request only; providers and a worker are not configured."},
		{"factory work list", "List persisted work request identities and states."},
		{"factory work get <dedup-key>", "Show a persisted work request."},
		{"factory work issue <dedup-key>", "Fetch and show one ephemeral GitHub issue snapshot for a queued request."},
		{"factory work refresh <dedup-key>", "Fetch one GitHub issue snapshot and durably record it if its version is new."},
		{"factory work history <dedup-key>", "List durable issue snapshots recorded by explicit refreshes or watches."},
		{"factory work watch <dedup-key> [--interval <duration>]", "Poll a GitHub issue in the foreground and record each snapshot until it closes."},
		{"factory work respond <dedup-key> --version <issue-version> --instruction <text>", "Record human direction for the exact latest open version while waiting; does not resume work."},
		{"factory work directions <dedup-key>", "List locally persisted human directions without contacting a provider."},
	}
	return selectCommandHelp(all, subcommand, "Issue reads and direction records do not change the queue or start work. Respond records version-pinned input only; it does not approve or resume engineering. Watch is opt-in foreground polling, not an autonomous worker; no command performs PR engineering or writes to GitHub.")
}

func selectCommandHelp(all []helpCommand, subcommand, example string) ([]helpCommand, []string) {
	if subcommand == "" || subcommand == "--help" || subcommand == "-h" || subcommand == "help" {
		if example == "" {
			return all, nil
		}
		return all, []string{example}
	}
	name := subcommand
	var selected []helpCommand
	for _, command := range all {
		fields := strings.Fields(command.usage)
		if len(fields) >= 3 && fields[2] == name {
			selected = append(selected, command)
		}
	}
	if len(selected) == 0 {
		if example == "" {
			return all, nil
		}
		return all, []string{example}
	}
	return selected, nil
}

func runDoctor(out io.Writer) error {
	cfg, err := factory.LoadConfig("")
	if err != nil {
		fmt.Fprintln(out, "config: invalid")
		return fmt.Errorf("doctor could not load a valid config")
	}
	fmt.Fprintln(out, "config: valid")
	if cfg.DetachedJobMaxConcurrency == nil {
		fmt.Fprintln(out, "detached job concurrency: unlimited (not configured)")
	} else {
		fmt.Fprintf(out, "detached job concurrency: %d\n", *cfg.DetachedJobMaxConcurrency)
	}

	failed := false
	check := func(label, executable string) {
		if _, err := exec.LookPath(executable); err != nil {
			fmt.Fprintf(out, "%s: missing\n", label)
			failed = true
			return
		}
		fmt.Fprintf(out, "%s: available\n", label)
	}
	check("agent executable", cfg.Command)
	check("git", "git")
	if cfg.AutoPublish {
		check("gh", "gh")
	} else {
		fmt.Fprintln(out, "gh: skipped (auto_publish is false)")
	}
	fmt.Fprintf(out, "pipeline checks: %d configured", len(cfg.PipelineChecks))
	if len(cfg.PipelineChecks) == 0 && cfg.AutoPublish {
		fmt.Fprint(out, " (advisory: verification confidence is incomplete with auto_publish enabled)")
	}
	fmt.Fprintln(out)
	if failed {
		return fmt.Errorf("doctor found missing required executables")
	}
	return nil
}

func parseServerDoctorOptions(args []string) (string, error) {
	if len(args) != 2 || args[0] != "--config" || !filepath.IsAbs(args[1]) {
		return "", fmt.Errorf("usage: factory server doctor --config <absolute-path>")
	}
	return args[1], nil
}

func runServerDoctor(out io.Writer, config restserver.Config) error {
	fmt.Fprintln(out, "REST server preflight (local-only)")
	fmt.Fprintln(out, "config: valid")
	issues := restserver.CheckLocalPrerequisites(config)
	if len(issues) == 0 {
		fmt.Fprintln(out, "local prerequisites: available")
	} else {
		for _, issue := range issues {
			fmt.Fprintf(out, "local prerequisite: %s\n", issue)
		}
	}
	fmt.Fprintln(out, "provider reachability: not tested")
	fmt.Fprintln(out, "database, listener, and workflow: not started")
	if len(issues) != 0 {
		return fmt.Errorf("REST server preflight found unavailable local prerequisites")
	}
	return nil
}

func parseServerOptions(args []string) (string, error) {
	if len(args) != 2 || args[0] != "--config" || !filepath.IsAbs(args[1]) {
		return "", fmt.Errorf("usage: factory server --config <absolute-path>")
	}
	return args[1], nil
}

func parseWorkerOptions(args []string) (string, error) {
	if len(args) != 2 || args[0] != "--config" || !filepath.IsAbs(args[1]) {
		return "", fmt.Errorf("usage: factory worker --config <absolute-path>")
	}
	return args[1], nil
}

func parseGatewayOptions(args []string) (string, error) {
	if len(args) != 2 || args[0] != "--config" || !filepath.IsAbs(args[1]) {
		return "", fmt.Errorf("usage: factory gateway --config <absolute-path>")
	}
	return args[1], nil
}

func parseIssuePollerOptions(args []string) (string, error) {
	if len(args) != 2 || args[0] != "--config" || !filepath.IsAbs(args[1]) {
		return "", fmt.Errorf("usage: factory issue-poller --config <absolute-path>")
	}
	return args[1], nil
}

func parseServerBackupOptions(args []string) (string, string, error) {
	if len(args) != 4 || args[0] != "--config" || args[2] != "--destination" || !filepath.IsAbs(args[1]) || !filepath.IsAbs(args[3]) {
		return "", "", fmt.Errorf("usage: factory server backup --config <absolute-path> --destination <absolute-path>")
	}
	return args[1], args[3], nil
}

func foregroundContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func parseGate(args []string) (bool, []string, error) {
	gate, _, task, err := parseWorkflowOptions(args)
	return gate, task, err
}

func parseWorkflowOptions(args []string) (bool, bool, []string, error) {
	gate, detached := false, false
	task := make([]string, 0, len(args))
	for _, arg := range args {
		switch arg {
		case "--gate":
			if gate {
				return false, false, nil, fmt.Errorf("--gate may only be specified once")
			}
			gate = true
		case "--detach", "-d":
			if detached {
				return false, false, nil, fmt.Errorf("--detach may only be specified once")
			}
			detached = true
		default:
			task = append(task, arg)
		}
	}
	return gate, detached, task, nil
}

func runPipelineContext(ctx context.Context, args []string, gate bool, in io.Reader, out io.Writer) error {
	return runPipelineContextWithTerminalCheck(ctx, args, gate, in, out, isTerminal)
}

func runPipelineContextWithTerminalCheck(ctx context.Context, args []string, gate bool, in io.Reader, out io.Writer, terminalCheck func(*os.File) bool) error {
	if file, ok := in.(*os.File); ok {
		in = &contextStdin{file: file, ctx: ctx}
	}
	stdout, outputIsFile := out.(*os.File)
	stdin, inputIsFile := inputFile(in)
	terminal := inputIsFile && outputIsFile && terminalCheck(stdin) && terminalCheck(stdout)
	if gate && !terminal {
		return fmt.Errorf("factory implement --gate requires an interactive terminal for approvals")
	}
	return runPipelineTask(args, in, out, func(task string, workflowIn io.Reader) error {
		cfg, err := factory.LoadConfig("")
		if err != nil {
			return err
		}
		workdir, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("get target repository directory: %w", err)
		}
		if gate && cfg.AutoPublish {
			return factory.RunAutomaticImplementation(ctx, cfg, filepath.Clean(workdir), task, workflowIn, out, terminal, true)
		}
		if gate {
			if err := factory.ValidateImplementationCheckout(filepath.Clean(workdir)); err != nil {
				return err
			}
			workflow := workflow.Workflow{Agent: workflow.Runner{Config: cfg}, Config: cfg, In: workflowIn, Out: out, Workdir: filepath.Clean(workdir), Terminal: terminal, Gate: true, Managed: true}
			return workflow.RunContext(ctx, task)
		}
		id, err := factory.StartImplementationJob(cfg, workdir, task)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Started pipeline job %s. Attach is active; Ctrl-C detaches without stopping the job.\n", id)
		storeRoot, err := factory.JobStateRoot(cfg.StateDir)
		if err != nil {
			return err
		}
		store, err := factory.NewJobStore(storeRoot)
		if err != nil {
			return err
		}
		return factory.AttachImplementationJob(ctx, store, id, out)
	})
}

func startDetachedImplementation(task string, out io.Writer) error {
	if strings.TrimSpace(task) == "" {
		return fmt.Errorf("detached implementation requires a description")
	}
	cfg, err := factory.LoadConfig("")
	if err != nil {
		return err
	}
	workdir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get target repository directory: %w", err)
	}
	id, err := factory.StartImplementationJob(cfg, workdir, task)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Started implementation job %s. Use factory job attach %s to follow progress.\n", id, id)
	return nil
}

func startDetachedTidy(task string, out io.Writer) error {
	cfg, err := factory.LoadConfig("")
	if err != nil {
		return err
	}
	workdir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get target repository directory: %w", err)
	}
	id, err := factory.StartTidyJob(cfg, workdir, task)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Started tidy job %s. Changes will remain unpublished; use factory job attach %s to follow progress.\n", id, id)
	return nil
}

func runCleanContext(ctx context.Context, gate bool, in io.Reader, out, errOut io.Writer) error {
	if file, ok := in.(*os.File); ok {
		in = &contextStdin{file: file, ctx: ctx}
	}
	cfg, err := factory.LoadConfig("")
	if err != nil {
		return err
	}
	workdir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get target repository directory: %w", err)
	}
	stdout, outputIsFile := out.(*os.File)
	stdin, inputIsFile := inputFile(in)
	terminal := inputIsFile && outputIsFile && isTerminal(stdin) && isTerminal(stdout)
	if gate && !terminal {
		return fmt.Errorf("factory tidy --gate requires an interactive terminal for approvals")
	}
	return (factory.CleanWorkflow{Agent: foregroundAgent{ctx: ctx, agent: workflow.Runner{Config: cfg}}, Config: cfg, In: in, Out: out, Workdir: filepath.Clean(workdir), Terminal: terminal, Gate: gate}).RunContext(ctx, "")
}

type foregroundAgent struct {
	ctx   context.Context
	agent workflow.Agent
}

func (a foregroundAgent) Run(stage, prompt, task, workdir, logPath string) error {
	return a.RunWithContext(a.ctx, stage, prompt, task, workdir, logPath)
}

func (a foregroundAgent) RunWithContext(ctx context.Context, stage, prompt, task, workdir, logPath string) error {
	mergedCtx, cleanup := a.mergedContext(ctx)
	defer cleanup()
	if contextual, ok := a.agent.(interface {
		RunWithContext(context.Context, string, string, string, string, string) error
	}); ok {
		return contextual.RunWithContext(mergedCtx, stage, prompt, task, workdir, logPath)
	}
	return fmt.Errorf("agent does not support context-aware execution")
}

func (a foregroundAgent) mergedContext(ctx context.Context) (context.Context, func()) {
	mergedCtx, cancel := context.WithCancel(a.ctx)
	stop := context.AfterFunc(ctx, cancel)
	return mergedCtx, func() {
		stop()
		cancel()
	}
}

func (a foregroundAgent) RunWithOutputContext(ctx context.Context, stage, prompt, task, workdir, logPath string) (string, error) {
	mergedCtx, cleanup := a.mergedContext(ctx)
	defer cleanup()
	if contextual, ok := a.agent.(interface {
		RunWithOutputContext(context.Context, string, string, string, string, string) (string, error)
	}); ok {
		return contextual.RunWithOutputContext(mergedCtx, stage, prompt, task, workdir, logPath)
	}
	return "", fmt.Errorf("agent does not provide stdout protocol output")
}

func runPipelineTask(args []string, in io.Reader, out io.Writer, run func(string, io.Reader) error) error {
	var task string
	workflowIn := in
	if len(args) > 0 {
		task = strings.Join(args, " ")
	} else {
		stdin, inputIsFile := inputFile(in)
		stdout, outputIsFile := out.(*os.File)
		if !inputIsFile || !outputIsFile || !isTerminal(stdin) || !isTerminal(stdout) {
			return fmt.Errorf("an interactive terminal is required; run factory implement from a terminal")
		}
		fmt.Fprintln(out, "Factory task (enter one line per paragraph; a line containing only . ends input):")
		if stdin, ok := in.(*contextStdin); ok {
			var err error
			task, err = readTaskContext(stdin, out)
			if err != nil {
				return err
			}
			workflowIn = stdin
		} else {
			reader := bufio.NewReader(in)
			var err error
			task, err = readTask(reader, out)
			if err != nil {
				return err
			}
			workflowIn = reader
		}
	}
	if strings.TrimSpace(task) == "" {
		return fmt.Errorf("task must not be empty")
	}
	return run(task, workflowIn)
}

func inputFile(in io.Reader) (*os.File, bool) {
	if file, ok := in.(*os.File); ok {
		return file, true
	}
	if stdin, ok := in.(*contextStdin); ok {
		return stdin.file, true
	}
	return nil, false
}

func readTaskContext(reader *contextStdin, out io.Writer) (string, error) {
	fmt.Fprintln(out, "Tip: describe the outcome you want and how it should be verified.")
	var lines []string
	for {
		line, err := reader.ReadLineContext(reader.ctx)
		trimmed := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if trimmed == "." {
			return strings.Join(lines, "\n"), nil
		}
		if line != "" {
			lines = append(lines, trimmed)
		}
		if err != nil {
			if err == io.EOF {
				return strings.Join(lines, "\n"), nil
			}
			return "", err
		}
	}
}

func readTask(reader *bufio.Reader, out io.Writer) (string, error) {
	fmt.Fprintln(out, "Tip: describe the outcome you want and how it should be verified.")
	var lines []string
	for {
		line, err := reader.ReadString('\n')
		if strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r") == "." {
			return strings.Join(lines, "\n"), nil
		}
		if line != "" {
			trimmed := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			lines = append(lines, trimmed)
		}
		if err != nil {
			if err == io.EOF {
				return strings.Join(lines, "\n"), nil
			}
			return "", err
		}
	}
}

func printRootHelp(out io.Writer) {
	_, noColor := os.LookupEnv("NO_COLOR")
	printRootHelpWithOptions(out, detectHelpWidth(out), helpOutputIsTerminal(out), noColor)
}

func printRootHelpWithOptions(out io.Writer, width int, terminal, noColor bool) {
	if width <= 0 {
		width = 80
	}
	color := terminal && !noColor && width >= 40
	style := func(text string) string {
		if color {
			return "\033[1;36m" + text + "\033[0m"
		}
		return text
	}
	for _, line := range wrapHelpText("factory - software factory workflows", width) {
		fmt.Fprintln(out, style(line))
	}
	fmt.Fprintln(out)
	for _, line := range wrapHelpText("Usage: factory [--gate] [description...]", width) {
		fmt.Fprintln(out, line)
	}
	for _, line := range wrapHelpText("       factory <command> [options]", width) {
		fmt.Fprintln(out, line)
	}
	fmt.Fprintln(out)
	commands := []helpCommand{
		{"factory implement [-d|--detach] [--gate] [description...]", "Run a bounded task locally in a Git checkout; see docs/guides/primary-workflow.md."},
		{"factory tidy [-d|--detach] [--gate] [description...]", "Review, fix, document, and verify."},
		{"factory monitor <description>", "Monitor an open pull request."},
		{"factory work <command>", "Queue and inspect issue work requests; does not start engineering."},
		{"factory job <command>", "Manage detached jobs."},
		{"factory run <command>", "Manage gated runs."},
		versionCommands[0], versionCommands[1],
		{"factory server backup|restore", "Save or restore a server created by factory install."},
		{"factory install", "Install or start a Docker server with sign-in and sandboxed agents."},
		{"factory server --config <absolute-path>", "Start the REST API server."},
		{"factory worker check", "Say what this computer lacks to work for Factory."},
		{"factory worker install|status|uninstall", "Manage a Linux host Worker for Docker Compose."},
		{"factory worker --config <absolute-path>", "Start a PostgreSQL-backed worker without an HTTP listener."},
		{"factory worker remote --config <absolute-path>", "Start a standalone HTTP-polling worker without PostgreSQL access."},
		{"factory gateway --config <absolute-path>", "Start the model gateway for sandboxed jobs."},
		{"factory issue-poller --config <absolute-path>", "Poll allowlisted GitHub issues and admit jobs into PostgreSQL."},
		{"factory intake-owner register|inspect|transfer --config <absolute-path> --source <owner/repo> --label <exact-label> --kind webhook|poller [--attest <statement>]", "Register, inspect, or transfer ownership of one exact PostgreSQL issue-intake pair."},
		{"factory issue-poller list|resolve --config <absolute-path>", "Inspect or resolve bounded issue-poller operator outcomes."},
		{"factory rest <command>", "Submit and inspect jobs on a configured REST server."},
		{"factory doctor", "Check local setup without starting work."},
		{"factory start", "Start Factory in Docker and open the setup page; with no arguments, a double-click does the same."},
		{"factory stop", "Stop Factory and keep its data."},
		{"factory status", "Show the Factory address and whether it is running."},
		{"factory compose init [--share <name|off>] [--harness claude|pi|codex|opencode|gemini|LIST|all]", "Create the private files the local Compose stack needs (used by make up)."},
		{"factory compose backup|restore", "Save the local Compose stack in one private file, or restore it."},
		{"factory probe --url <readyz-url>", "Check a readiness endpoint for container health checks."},
		{"factory version", "Print the build version."},
		{"factory help, -h, --help", "Show this concise help."},
	}
	printHelpCommands(out, commands, width)
	for _, paragraph := range []string{
		"For local coding tasks, start with `factory doctor`, then `factory implement <task>` from a named-branch Git checkout. Automatic PR publication also requires `gh`, an origin remote, and a clean checkout.",
		"This local workflow is separate from the configured REST job service (`factory server` / `factory rest`). See docs/guides/primary-workflow.md.",
	} {
		for _, line := range wrapHelpText(paragraph, width) {
			fmt.Fprintln(out, line)
		}
	}
}

func detectHelpWidth(out io.Writer) int {
	file, ok := out.(*os.File)
	if !ok || !isTerminal(file) {
		return 80
	}
	return helpWidthFromEnvironment(os.Getenv("COLUMNS"), func() (int, error) {
		return terminalWidth(file)
	})
}

func helpWidthFromEnvironment(columns string, query func() (int, error)) int {
	if width, err := query(); err == nil && width > 0 {
		return width
	}
	if width, err := strconv.Atoi(columns); err == nil && width > 0 {
		return width
	}
	return 80
}

func helpOutputIsTerminal(out io.Writer) bool {
	file, ok := out.(*os.File)
	return ok && isTerminal(file)
}

type helpCommand struct {
	usage string
	desc  string
}

func printHelpCommands(out io.Writer, commands []helpCommand, width int) {
	if width < 40 {
		for _, command := range commands {
			for _, line := range wrapHelpText(command.usage, max(1, width-2)) {
				fmt.Fprintf(out, "  %s\n", line)
			}
			for _, line := range wrapHelpText(command.desc, max(1, width-4)) {
				fmt.Fprintf(out, "    %s\n", line)
			}
		}
		return
	}

	maxUsage := 0
	for _, command := range commands {
		maxUsage = max(maxUsage, helpTextWidth(command.usage))
	}
	usageWidth := min(maxUsage, max(12, width/2))
	gap := 2
	descWidth := max(1, width-usageWidth-gap-2)
	for _, command := range commands {
		usageLines := wrapHelpText(command.usage, usageWidth)
		descLines := wrapHelpText(command.desc, descWidth)
		if helpTextWidth(command.usage) > usageWidth {
			for i, usage := range usageLines {
				indent := "  "
				if i > 0 {
					indent = "    "
				}
				fmt.Fprintf(out, "%s%s\n", indent, usage)
			}
			for _, desc := range descLines {
				fmt.Fprintf(out, "    %s\n", desc)
			}
			continue
		}
		for i := 0; i < max(len(usageLines), len(descLines)); i++ {
			usage, desc := "", ""
			if i < len(usageLines) {
				usage = usageLines[i]
			}
			if i < len(descLines) {
				desc = descLines[i]
			}
			fmt.Fprintf(out, "  %s%s  %s\n", usage, strings.Repeat(" ", usageWidth-helpTextWidth(usage)), desc)
		}
	}
}

func wrapHelpText(text string, width int) []string {
	if width < 1 {
		width = 1
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	line := ""
	for _, word := range words {
		for helpTextWidth(word) > width {
			chunk, rest := splitHelpWord(word, width)
			if line != "" {
				lines = append(lines, line)
				line = ""
			}
			lines = append(lines, chunk)
			word = rest
		}
		if line == "" {
			line = word
			continue
		}
		if helpTextWidth(line)+1+helpTextWidth(word) <= width {
			line += " " + word
			continue
		}
		lines = append(lines, line)
		line = word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

func splitHelpWord(word string, width int) (string, string) {
	type cluster struct {
		text  string
		width int
	}
	var clusters []cluster
	for _, r := range word {
		if (unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r)) && len(clusters) > 0 {
			clusters[len(clusters)-1].text += string(r)
			continue
		}
		clusters = append(clusters, cluster{text: string(r), width: helpRuneWidth(r)})
	}
	var chunk strings.Builder
	used, end := 0, 0
	for _, item := range clusters {
		if used+item.width > width && end > 0 {
			return word[:end], word[end:]
		}
		chunk.WriteString(item.text)
		used += item.width
		end += len(item.text)
	}
	return chunk.String(), ""
}

func helpTextWidth(text string) int {
	width := 0
	for _, r := range text {
		width += helpRuneWidth(r)
	}
	return width
}

func helpRuneWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if isWideHelpRune(r) {
		return 2
	}
	return 1
}

func isWideHelpRune(r rune) bool {
	return r >= 0x1100 && (r <= 0x115f || r == 0x2329 || r == 0x232a ||
		(r >= 0x2e80 && r <= 0xa4cf && r != 0x303f) ||
		(r >= 0xac00 && r <= 0xd7a3) || (r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe10 && r <= 0xfe19) || (r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff00 && r <= 0xff60) || (r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) || (r >= 0x20000 && r <= 0x3fffd))
}
