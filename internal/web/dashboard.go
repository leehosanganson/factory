//go:build !dashboard

package restweb

import "embed"

// embedded holds the built dashboard. Without a dashboard build it holds only the tracked README.md, so Go code
// compiles without Node.js. The builds people install use the dashboard tag, which refuses that.
//
//go:embed assets/*
var embedded embed.FS
