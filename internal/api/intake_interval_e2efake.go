//go:build e2efake

package restapi

import "time"

// Only the end-to-end image builds with the e2efake tag (see e2e/compose.yaml), and its test waits for the next look.
const intakePollInterval = 5 * time.Second
