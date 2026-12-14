//go:build !e2efake

package gateway

// plainHTTPFakeModel is empty outside the end-to-end build, so a production
// gateway calls only HTTPS or loopback upstreams.
const plainHTTPFakeModel = ""
