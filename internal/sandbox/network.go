package sandbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// ErrAddressPool reports that the Docker daemon has no address range left for
// another attempt network.
var ErrAddressPool = errors.New("docker has no free address pool for another sandbox network")

// Network is one attempt's own Docker network. It is internal (no route out),
// the host has no address on it, and the model gateway is the only other
// container on it, so the attempt reaches the gateway and nothing else, and
// attempts cannot reach each other.
type Network struct {
	Name string

	docker  *Docker
	label   string
	removal sync.Mutex
}

// CreateNetwork creates an attempt network for one attempt and connects the
// gateway container to it. If any step fails, the network is removed again.
func (d *Docker) CreateNetwork(ctx context.Context, jobID string, generation int64) (*Network, error) {
	if d.cfg.Gateway == "" {
		return nil, errors.New("sandbox attempt networks need the gateway container's name")
	}
	if !dockerJobIDPattern.MatchString(jobID) || len(jobID) > maxJobIDBytes || generation < 0 {
		return nil, errors.New("sandbox network needs a job ID of letters, digits, '.', '_' or '-' and a non-negative generation")
	}
	var id [8]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	run := hex.EncodeToString(id[:])
	n := &Network{Name: "factory-sbx-" + run, docker: d, label: labelRun + "=" + run}
	args := []string{"network", "create", "--driver=bridge", "--internal", "--ipv6=false", "--opt=com.docker.network.bridge.inhibit_ipv4=true"}
	for _, label := range d.labels(jobID, generation, run) {
		args = append(args, "--label="+label)
	}
	if _, err := d.commandContext(ctx, dockerCommandTimeout, append(args, n.Name)...); err != nil {
		if strings.Contains(err.Error(), "non-overlapping IPv4 address pool") || strings.Contains(err.Error(), "fully subnetted") {
			err = fmt.Errorf("%w: raise default-address-pools in the daemon's daemon.json or run fewer attempts at once (%v)", ErrAddressPool, err)
		}
		return nil, errors.Join(fmt.Errorf("create sandbox network: %w", err), n.Remove())
	}
	if err := d.checkNetwork(ctx, n.Name); err != nil {
		return nil, errors.Join(err, n.Remove())
	}
	if _, err := d.commandContext(ctx, dockerCommandTimeout, "network", "connect", n.Name, d.cfg.Gateway); err != nil {
		return nil, errors.Join(fmt.Errorf("connect gateway container %s to the sandbox network: %w", d.cfg.Gateway, err), n.Remove())
	}
	return n, nil
}

// Remove disconnects everything from the network and removes it. Call it
// after the attempt's sandbox is cleaned up. A network that is already gone
// counts as removed, so Remove can be repeated.
func (n *Network) Remove() error {
	n.removal.Lock()
	defer n.removal.Unlock()
	ctx := context.Background()
	removeErr := n.docker.removeNetwork(ctx, n.Name)
	if removeErr == nil {
		return nil
	}
	names, err := n.docker.networks(ctx, []string{n.label})
	if err != nil {
		return errors.Join(removeErr, err)
	}
	if len(names) == 0 {
		return nil
	}
	return removeErr
}

// removeNetwork disconnects every container still on the network, the
// gateway included, then removes it.
func (d *Docker) removeNetwork(ctx context.Context, name string) error {
	out, err := d.commandContext(ctx, dockerCommandTimeout, "network", "inspect", "--format={{range .Containers}}{{.Name}}\n{{end}}", name)
	if err != nil {
		return fmt.Errorf("inspect sandbox network %s: %w", name, err)
	}
	for _, container := range strings.Fields(string(out)) {
		// A container that left meanwhile makes this fail; rm then decides.
		_, _ = d.commandContext(ctx, dockerCommandTimeout, "network", "disconnect", "--force", name, container)
	}
	if _, err := d.commandContext(ctx, dockerCommandTimeout, "network", "rm", name); err != nil {
		return fmt.Errorf("remove sandbox network %s: %w", name, err)
	}
	return nil
}

// networks lists the names of sandbox networks that carry every label.
func (d *Docker) networks(ctx context.Context, labels []string) ([]string, error) {
	args := []string{"network", "ls", "--format={{.Name}}"}
	for _, label := range labels {
		args = append(args, "--filter=label="+label)
	}
	out, err := d.commandContext(ctx, dockerCommandTimeout, args...)
	if err != nil {
		return nil, fmt.Errorf("list sandbox networks: %w", err)
	}
	names := strings.Fields(string(out))
	for _, name := range names {
		if !networkPattern.MatchString(name) {
			return nil, fmt.Errorf("docker listed an unexpected network name %q", name)
		}
	}
	return names, nil
}

// checkNetwork refuses a network unless it is internal, has no IPv6, and
// gives the host no address.
func (d *Docker) checkNetwork(ctx context.Context, name string) error {
	out, err := d.commandContext(ctx, dockerCommandTimeout, "network", "inspect", "--format="+networkCheckFormat, name)
	if err != nil {
		return fmt.Errorf("check sandbox network: %w", err)
	}
	if strings.TrimSpace(string(out)) != "internal=true ipv6=false inhibit_ipv4=true" {
		return fmt.Errorf("sandbox network %q must be internal, without IPv6, and give the host no address; create it with docker network create --internal --opt com.docker.network.bridge.inhibit_ipv4=true", name)
	}
	return nil
}

// Sweep removes the containers and attempt networks this worker left behind,
// such as after a crash: only those labelled with this worker's ID, never
// another worker's. Run it at worker start, before the worker takes a job.
// Something already gone counts as removed, so Sweep can be repeated.
func (d *Docker) Sweep(ctx context.Context) error {
	if d.cfg.WorkerID == "" {
		return errors.New("sandbox sweep needs the worker ID, so it removes only this worker's leftovers")
	}
	labels := []string{labelSandbox + "=true", labelWorker + "=" + d.cfg.WorkerID}
	h := &dockerHandle{docker: d, labels: labels}
	ids, err := h.containers(ctx)
	if err != nil {
		return err
	}
	var errs []error
	if len(ids) > 0 {
		if _, err := d.commandContext(ctx, dockerCommandTimeout, append([]string{"rm", "--force"}, ids...)...); err != nil {
			errs = append(errs, err)
		}
	}
	names, err := d.networks(ctx, labels)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := d.removeNetwork(ctx, name); err != nil {
			errs = append(errs, err)
		}
	}
	if ids, err = h.containers(ctx); err != nil {
		return err
	}
	if names, err = d.networks(ctx, labels); err != nil {
		return err
	}
	if len(ids) > 0 || len(names) > 0 {
		return fmt.Errorf("sandbox sweep left %d containers and %d networks of worker %s: %w", len(ids), len(names), d.cfg.WorkerID, errors.Join(errs...))
	}
	return nil
}
