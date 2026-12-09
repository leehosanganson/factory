package launcher

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// composeFile is the Compose file the launcher runs. It is rewritten on every
// start, so an upgrade of the launcher takes effect on the next run.
//
//go:embed compose.yaml
var composeFile []byte

const (
	pullTimeout = 20 * time.Minute
	upTimeout   = 15 * time.Minute
	downTimeout = 5 * time.Minute
)

// compose runs `docker compose` inside the state directory with the .env file
// and no shell. Output goes to the terminal and, redacted, to the log.
type compose struct {
	paths   statePaths
	project string
	tag     string
	port    int
	out     io.Writer
	session *session
}

func (c compose) run(parent context.Context, timeout time.Duration, args ...string) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	full := append([]string{"compose", "--project-name", c.project, "--env-file", envFileName, "-f", composeFileName}, args...)
	command := exec.CommandContext(ctx, "docker", full...)
	command.Dir = c.paths.home
	command.Env = c.environment()
	command.WaitDelay = 5 * time.Second
	output := io.MultiWriter(c.session.terminal(c.out), c.session)
	command.Stdout = output
	command.Stderr = output
	c.session.logf("running docker compose %v", args)
	err := command.Run()
	c.session.flush()
	if err != nil {
		c.session.logf("docker compose %v failed: %v", args, err)
	}
	return err
}

// environment drops POSTGRES_PASSWORD from the inherited environment: an
// exported value would override the generated one and lock the Controller out.
func (c compose) environment() []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "POSTGRES_PASSWORD=") {
			env = append(env, entry)
		}
	}
	// Later entries win, so these override anything the shell exported.
	return append(env,
		"FACTORY_IMAGE_TAG="+c.tag,
		fmt.Sprintf("FACTORY_UI_PORT=%d", c.port),
	)
}

// writeComposeFile installs the embedded Compose file in the state directory.
func writeComposeFile(paths statePaths) error {
	if err := writeFileAtomic(paths.compose, composeFile, 0o600); err != nil {
		return fmt.Errorf("write Compose file: %w", err)
	}
	return nil
}

// imageRef returns the name of one Factory image, such as the worker.
func imageRef(registry, role, tag string) string {
	return fmt.Sprintf("%s/factory-%s:%s", registry, role, tag)
}

// imageRefs returns the three images the embedded Compose file pulls.
func imageRefs(registry, tag string) []string {
	var refs []string
	for _, role := range []string{"controller", "worker", "ui"} {
		refs = append(refs, imageRef(registry, role, tag))
	}
	return refs
}

// imagesPresent reports whether every image is already available locally.
func imagesPresent(parent context.Context, refs []string) bool {
	for _, ref := range refs {
		ctx, cancel := context.WithTimeout(parent, dockerCheckTimeout)
		command := exec.CommandContext(ctx, "docker", "image", "inspect", ref)
		command.WaitDelay = 2 * time.Second
		err := command.Run()
		cancel()
		if err != nil {
			return false
		}
	}
	return true
}
