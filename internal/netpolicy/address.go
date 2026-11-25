// Package netpolicy classifies IP addresses without performing network I/O.
package netpolicy

import "net/netip"

var (
	ipv6Global = netip.MustParsePrefix("2000::/3")
	reserved   = [...]netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"), // shared/CGNAT
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"), // deprecated 6to4 relay
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("2001::/32"),    // Teredo
		netip.MustParsePrefix("2001:2::/48"),  // benchmarking
		netip.MustParsePrefix("2001:10::/28"), // ORCHID
		netip.MustParsePrefix("2001:20::/28"), // ORCHIDv2
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"), // 6to4
		netip.MustParsePrefix("3fff::/20"), // documentation
	}
)

// BlockedAddress reports whether an address is unsuitable for public media.
func BlockedAddress(address netip.Addr) bool {
	address = address.Unmap()
	if !address.IsGlobalUnicast() || address.IsPrivate() || (address.Is6() && !ipv6Global.Contains(address)) {
		return true
	}
	for _, prefix := range reserved {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}
