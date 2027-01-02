package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Runtime modes for PreflightOptions.Runtime.
const (
	// RuntimeAuto uses gVisor (runsc) when the daemon has it, and the
	// daemon's default runtime otherwise.
	RuntimeAuto  = "auto"
	RuntimeRunsc = "runsc"
	RuntimeRunc  = "runc"
)

// PreflightOptions says what the worker requires of the Docker host.
type PreflightOptions struct {
	// Runtime is RuntimeAuto (the default), RuntimeRunsc, or RuntimeRunc.
	Runtime string
	// RequireGVisor fails the preflight unless containers run under gVisor.
	RequireGVisor bool
	// CheckGateway, when set, checks that the model gateway's admin API
	// answers and accepts the worker's secret.
	CheckGateway func(context.Context) error
	// LookOnly changes nothing on the Docker host: a missing image is not pulled, so it fails, and no network is tried.
	LookOnly bool
}

// PreflightReport is what the preflight found. Use Runtime as
// DockerConfig.Runtime.
type PreflightReport struct {
	WorkingNotes bool
	// TicketSteps says that the image can run an independent check; see JobSpec.Review.
	TicketSteps bool
	// AgentVersions maps an adapter to its exact version. It is empty unless the image is one that Factory published.
	AgentVersions map[string]string
	ServerVersion string
	// Runtime is the runtime to request: "runsc", "runc", or "" for the
	// daemon's default, DefaultRuntime.
	Runtime        string
	DefaultRuntime string
	GVisor         bool
	Rootless       bool
	// BridgeNetworks is how many bridge networks exist, and AddressPools
	// roughly how many the daemon can create. Each running attempt uses one.
	BridgeNetworks int
	AddressPools   int
	Warnings       []string
}

// FreeNetworks is about how many more attempts can have a network, and whether those are so few that it needs a warning.
func (r PreflightReport) FreeNetworks() (free int, few bool) {
	free = r.AddressPools - r.BridgeNetworks
	return max(free, 0), free < addressPoolHeadroom
}

// PreflightError reports which check failed, with what to do about it.
type PreflightError struct {
	Check string
	Err   error
}

func (e *PreflightError) Error() string {
	return "sandbox preflight: " + e.Check + ": " + e.Err.Error()
}

func (e *PreflightError) Unwrap() error { return e.Err }

const (
	// publishedImage must match REGISTRY and the sandbox image in .github/workflows/images.yml.
	publishedImage   = "ghcr.io/leehosanganson/factory-sandbox-agent"
	imagePullTimeout = 10 * time.Minute
	// defaultAddressPools is how many bridge networks Docker's default pools
	// hold: 172.17-31.0.0/16 and 192.168.0.0/16 split into /20s.
	defaultAddressPools = 31
	// addressPoolHeadroom is how few free pools make the preflight warn.
	addressPoolHeadroom = 8
)

// Preflight checks that the Docker host can run sandboxes safely before the
// worker takes a job: a Linux daemon with seccomp, the runtime the options
// ask for, the image present and pinned, the gateway reachable, and attempt
// networks that can be created and removed. It returns a *PreflightError for
// the first check that fails.
func Preflight(ctx context.Context, cfg DockerConfig, opts PreflightOptions) (PreflightReport, error) {
	d, err := NewDocker(cfg)
	if err != nil {
		return PreflightReport{}, &PreflightError{Check: "config", Err: err}
	}
	out, err := d.commandContext(ctx, dockerCommandTimeout, "info", "--format={{json .}}")
	if err != nil {
		return PreflightReport{}, &PreflightError{Check: "docker", Err: fmt.Errorf("the docker CLI cannot reach the daemon (set DOCKER_HOST or docker_binary for a separate sandbox host): %w", err)}
	}
	report, err := checkDockerInfo(out, opts)
	if err != nil {
		return PreflightReport{}, err
	}
	if err := d.checkImage(ctx, !opts.LookOnly); err != nil {
		return report, &PreflightError{Check: "image", Err: err}
	}
	label, inspectErr := d.commandContext(ctx, dockerCommandTimeout, "image", "inspect", `--format={{index .Config.Labels "factory.working-notes"}}`, d.cfg.Image)
	report.WorkingNotes = inspectErr == nil && strings.TrimSpace(string(label)) == "1"
	label, inspectErr = d.commandContext(ctx, dockerCommandTimeout, "image", "inspect", `--format={{index .Config.Labels "factory.ticket-steps"}}`, d.cfg.Image)
	if report.TicketSteps = inspectErr == nil && strings.TrimSpace(string(label)) == "1"; !report.TicketSteps {
		report.Warnings = append(report.Warnings, "the sandbox image is too old for an independent check, so this Worker takes no tickets with a build and a check; use the sandbox image of this Factory version and restart the Worker")
	}
	origin, inspectErr := d.commandContext(ctx, dockerCommandTimeout, "image", "inspect", `--format={"label":{{json (index .Config.Labels "factory.agents")}},"digests":{{json .RepoDigests}}}`, d.cfg.Image)
	if inspectErr == nil {
		report.AgentVersions = agentVersions(origin)
	}
	if opts.CheckGateway != nil {
		if err := opts.CheckGateway(ctx); err != nil {
			return report, &PreflightError{Check: "gateway", Err: err}
		}
	}
	if cfg.Gateway != "" && !opts.LookOnly {
		network, err := d.CreateNetwork(ctx, "preflight", 0)
		if err == nil {
			err = network.Remove()
		}
		if err != nil {
			return report, &PreflightError{Check: "network", Err: err}
		}
	}
	if out, err := d.commandContext(ctx, dockerCommandTimeout, "network", "ls", "--quiet", "--filter=driver=bridge"); err == nil {
		report.BridgeNetworks = len(strings.Fields(string(out)))
	}
	if free, few := report.FreeNetworks(); few {
		report.Warnings = append(report.Warnings, fmt.Sprintf("%d bridge networks exist and the daemon's address pools hold about %d, so only about %d attempts can run at once; raise default-address-pools in daemon.json", report.BridgeNetworks, report.AddressPools, free))
	}
	return report, nil
}

var agentLabel = regexp.MustCompile(`^([a-z]{1,20})=(\d{1,6}\.\d{1,6}\.\d{1,6})$`)

// agentVersions reads the versions that Factory gives its image as a label. An image built from it has the same label
// and can have other agents, so only an image that came from Factory's own registry is believed.
func agentVersions(data []byte) map[string]string {
	// The label is JSON, so its text cannot pass for a digest.
	var origin struct {
		Label   string
		Digests []string
	}
	if json.Unmarshal(data, &origin) != nil || !slices.ContainsFunc(origin.Digests, func(digest string) bool { return strings.HasPrefix(digest, publishedImage+"@") }) {
		return nil
	}
	versions := map[string]string{}
	for _, agent := range strings.Fields(origin.Label) {
		match := agentLabel.FindStringSubmatch(agent)
		if match == nil {
			return nil
		}
		versions[match[1]] = match[2]
	}
	return versions
}

// dockerInfo is the part of `docker info` the preflight reads.
type dockerInfo struct {
	OSType          string
	ServerVersion   string
	SecurityOptions []string
	Runtimes        map[string]json.RawMessage
	DefaultRuntime  string
	// DefaultAddressPools is empty when the daemon uses Docker's defaults.
	DefaultAddressPools []struct {
		Base string
		Size int
	}
}

// checkDockerInfo checks `docker info --format={{json .}}` output against the
// options and picks the runtime.
func checkDockerInfo(data []byte, opts PreflightOptions) (PreflightReport, error) {
	var info dockerInfo
	if err := json.Unmarshal(data, &info); err != nil {
		return PreflightReport{}, &PreflightError{Check: "docker", Err: errors.New("docker info returned output that is not JSON")}
	}
	if info.OSType != "linux" {
		return PreflightReport{}, &PreflightError{Check: "docker", Err: fmt.Errorf("the daemon runs %q containers; sandboxes need a Linux daemon", info.OSType)}
	}
	report := PreflightReport{ServerVersion: info.ServerVersion, DefaultRuntime: info.DefaultRuntime, AddressPools: addressPools(info)}
	security := map[string]string{}
	for _, option := range info.SecurityOptions {
		fields := strings.Split(option, ",")
		name, _ := strings.CutPrefix(fields[0], "name=")
		security[name] = strings.Join(fields[1:], ",")
	}
	seccomp, ok := security["seccomp"]
	if !ok || strings.Contains(seccomp, "profile=unconfined") {
		return PreflightReport{}, &PreflightError{Check: "seccomp", Err: errors.New("the daemon does not apply a seccomp profile; run a daemon with seccomp support and without seccomp-profile=unconfined")}
	}
	_, report.Rootless = security["rootless"]
	_, hasRunsc := info.Runtimes[RuntimeRunsc]
	switch mode := opts.Runtime; mode {
	case "", RuntimeAuto:
		if hasRunsc {
			report.Runtime = RuntimeRunsc
		}
	case RuntimeRunsc:
		if !hasRunsc {
			return PreflightReport{}, &PreflightError{Check: "runtime", Err: errors.New("the runtime is runsc but the daemon has no runsc runtime; install gVisor and register it in daemon.json")}
		}
		report.Runtime = RuntimeRunsc
	case RuntimeRunc:
		if _, ok := info.Runtimes[RuntimeRunc]; !ok {
			return PreflightReport{}, &PreflightError{Check: "runtime", Err: errors.New("the runtime is runc but the daemon has no runc runtime")}
		}
		report.Runtime = RuntimeRunc
	default:
		return PreflightReport{}, &PreflightError{Check: "runtime", Err: fmt.Errorf("runtime %q must be auto, runsc, or runc", mode)}
	}
	report.GVisor = report.Runtime == RuntimeRunsc || report.Runtime == "" && info.DefaultRuntime == RuntimeRunsc
	if opts.RequireGVisor && !report.GVisor {
		return PreflightReport{}, &PreflightError{Check: "runtime", Err: errors.New("gVisor is required but containers would not run under runsc; install gVisor, or turn off require_gvisor")}
	}
	if !report.GVisor {
		_, apparmor := security["apparmor"]
		_, selinux := security["selinux"]
		if !apparmor && !selinux {
			report.Warnings = append(report.Warnings, "the daemon has neither AppArmor nor SELinux and containers do not run under gVisor; sandboxes rely on seccomp, dropped capabilities, and namespaces alone")
		}
	}
	return report, nil
}

// addressPools is roughly how many bridge networks the daemon's address
// pools hold.
func addressPools(info dockerInfo) int {
	if len(info.DefaultAddressPools) == 0 {
		return defaultAddressPools
	}
	total := 0
	for _, pool := range info.DefaultAddressPools {
		prefix, err := netip.ParsePrefix(pool.Base)
		if err != nil || pool.Size < prefix.Bits() || pool.Size-prefix.Bits() > 20 {
			continue
		}
		total += 1 << (pool.Size - prefix.Bits())
	}
	return total
}

// checkImage makes sure the pinned image is present, pulling it if it is
// not, and that it is the image the digest names. An image pinned by its ID
// was built on this Docker host and cannot be pulled: `docker pull` would read
// the ID as a tag of a repository named sha256.
func (d *Docker) checkImage(ctx context.Context, pull bool) error {
	inspect := func() ([]byte, error) {
		return d.commandContext(ctx, dockerCommandTimeout, "image", "inspect", "--format={{.Id}}{{range .RepoDigests}} {{.}}{{end}}", d.cfg.Image)
	}
	name, digest, byDigest := strings.Cut(d.cfg.Image, "@")
	if !byDigest {
		digest = name
	}
	out, err := inspect()
	if err != nil && !byDigest {
		return fmt.Errorf("the image %s is not on the Docker host, and an image ID cannot be pulled; run make up again to rebuild and pin it: %w", d.cfg.Image, err)
	}
	if err != nil && !pull {
		return fmt.Errorf("the image %s is not present: %w", d.cfg.Image, err)
	}
	if err != nil {
		if _, pullErr := d.commandContext(ctx, imagePullTimeout, "pull", "--quiet", d.cfg.Image); pullErr != nil {
			return fmt.Errorf("the image %s is not present and could not be pulled: %w", d.cfg.Image, pullErr)
		}
		if out, err = inspect(); err != nil {
			return fmt.Errorf("inspect the image %s: %w", d.cfg.Image, err)
		}
	}
	fields := strings.Fields(string(out))
	if !slices.ContainsFunc(fields, func(field string) bool { return field == digest || strings.HasSuffix(field, "@"+digest) }) {
		return fmt.Errorf("the image present as %s is not the pinned digest", d.cfg.Image)
	}
	return nil
}
