// Package netguard decides whether a network address is public. The Worker
// uses it before it reaches an address that a person or a web page named, so
// that such a link cannot reach a machine inside the operator's network.
package netguard

import "net/netip"

// PublicAddress reports whether addr is a public address. Loopback, private,
// link-local, multicast, unspecified, shared (CGNAT), documentation,
// benchmark, reserved, and NAT64 or 6to4 forms are refused, because each can
// reach a machine inside the operator's network. An IPv4-mapped IPv6 address
// is checked as its IPv4 address.
func PublicAddress(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	for _, prefix := range reservedPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

// reservedPrefixes are ranges that are not public: IPv4 "this network",
// shared CGNAT, IETF protocol assignments, documentation, benchmarking,
// reserved, and the NAT64 and 6to4 forms that embed an IPv4 address.
var reservedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("100::/64"),
}
