package netguard

import (
	"net/netip"
	"testing"
)

func TestPublicAddressRefusesNonPublicAddresses(t *testing.T) {
	refused := []string{
		"127.0.0.1", "127.1.2.3", "10.0.0.5", "172.16.4.4", "192.168.1.9", "169.254.169.254",
		"100.64.0.1", "100.127.255.254", "0.0.0.0", "224.0.0.1", "240.0.0.1", "255.255.255.255", "192.0.2.10", "198.18.0.1",
		"::1", "::", "fe80::1", "fc00::1", "fd12:3456::1", "ff02::1", "::ffff:127.0.0.1", "::ffff:10.1.2.3", "::ffff:100.64.0.1",
		"64:ff9b::7f00:1", "2002:7f00:1::1",
	}
	for _, text := range refused {
		if PublicAddress(netip.MustParseAddr(text)) {
			t.Errorf("address %s allowed; want refused", text)
		}
	}
	if PublicAddress(netip.Addr{}) {
		t.Error("the zero address was allowed; want refused")
	}
	for _, text := range []string{"93.184.216.34", "140.82.112.3", "100.128.0.1", "::ffff:93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"} {
		if !PublicAddress(netip.MustParseAddr(text)) {
			t.Errorf("public address %s refused", text)
		}
	}
}
