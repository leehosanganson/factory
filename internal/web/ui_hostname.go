package restweb

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// uiHostnameEnv names the optional shared address other people use for the UI.
// Compose always sets it: "localhost" means no shared address.
const uiHostnameEnv = "FACTORY_UI_HOSTNAME"

var (
	dnsLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	digitsOnly      = regexp.MustCompile(`^[0-9]+$`)
)

// ValidateUIHostname accepts "" and "localhost", which mean no shared address,
// and otherwise a lowercase DNS name. IP addresses are refused because Caddy's
// internal CA does not complete a TLS handshake for an IP site address. Anything
// with a scheme, port, path, wildcard, or IPv6 address is refused too, so the
// value is safe to use as one Caddy site address.
func ValidateUIHostname(name string) error {
	if name == "" || name == "localhost" {
		return nil
	}
	if len(name) > 253 {
		return fmt.Errorf("%s must be at most 253 characters", uiHostnameEnv)
	}
	if strings.Contains(name, ":") {
		return fmt.Errorf("%s takes a DNS name only, not a scheme, port, or IPv6 address", uiHostnameEnv)
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if !dnsLabelPattern.MatchString(label) {
			return fmt.Errorf("%s %q must be a DNS name of letters, digits, hyphens and dots (lowercase, no scheme, port, path, or wildcard)", uiHostnameEnv, name)
		}
	}
	if digitsOnly.MatchString(labels[len(labels)-1]) {
		return fmt.Errorf("%s %q must be a name, not an IP address: the last part is all digits", uiHostnameEnv, name)
	}
	return nil
}

// sharedUIName returns the shared address from the environment, or "" when
// the UI is reached only as localhost. Callers validate it first.
func sharedUIName() string {
	name := os.Getenv(uiHostnameEnv)
	if name == "localhost" {
		return ""
	}
	return name
}
