// Package runtime starts a Worker and does everything that it does on its own computer: it takes jobs, runs agents and
// checks, and sends results back. The Controller starts in internal/server/runtime, which uses this package when it runs
// jobs itself.
package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const defaultShutdownTimeout = 15 * time.Second

// ProcessBootIDWithReader makes the ID that tells this start of a process from the one before.
func ProcessBootIDWithReader(reader io.Reader) (string, error) {
	var value [16]byte
	if _, err := io.ReadFull(reader, value[:]); err != nil {
		return "", errors.New("generate worker boot ID: secure random source unavailable")
	}
	return hex.EncodeToString(value[:]), nil
}

// NewShutdownContext limits how long a stop may take. A timeout of 0 means the usual one.
func NewShutdownContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = defaultShutdownTimeout
	}
	return context.WithTimeout(context.Background(), timeout)
}

// CloneVerificationChecks copies the checks, so that a change to one list does not reach the other.
func CloneVerificationChecks(checks [][]string) [][]string {
	cloned := make([][]string, len(checks))
	for i, check := range checks {
		cloned[i] = append([]string(nil), check...)
	}
	return cloned
}

// ServerResultsBase is the folder that holds what jobs on this computer leave behind.
func ServerResultsBase() (string, error) {
	stateHome := os.Getenv("XDG_STATE_HOME")
	if stateHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find state directory: %w", err)
		}
		stateHome = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(stateHome) {
		return "", errors.New("XDG_STATE_HOME must be absolute")
	}
	return filepath.Join(stateHome, "factory", "rest-server"), nil
}

// AliasDirectory is the folder name for a project, safe for every alias.
func AliasDirectory(alias string) string {
	digest := sha256.Sum256([]byte(alias))
	return hex.EncodeToString(digest[:])
}
