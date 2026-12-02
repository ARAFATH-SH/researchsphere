package safehttp

import "net/netip"

// blocked are the address ranges a fetch may never reach (docs/decisions.md, 2026-12-03),
// beyond what AddrAllowed refuses by kind: everything that is not on the public internet,
// and the IPv6 forms that carry an IPv4 address inside, which are checked by that address.
var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, and the broadcast address
	netip.MustParsePrefix("100::/64"),        // discard
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2001::/23"),       // IETF protocol assignments, Teredo among them
	netip.MustParsePrefix("fec0::/10"),       // site-local (deprecated)
}

// Ranges whose addresses embed an IPv4 address.
var (
	nat64      = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour  = netip.MustParsePrefix("2002::/16")
)

// AddrAllowed reports whether a fetch may connect to a: a public unicast address only. It
// refuses loopback, private (10/8, 172.16/12, 192.168/16, fc00::/7, which holds the cloud
// metadata address fd00:ec2::254), link-local (169.254/16, which holds 169.254.169.254, and
// fe80::/10), multicast, unspecified and the ranges above. An IPv4-mapped IPv6 address is
// judged as its IPv4 address; NAT64 and 6to4 addresses by the IPv4 address inside them too,
// so none of them reaches a private network through a translator.
func AddrAllowed(a netip.Addr) bool {
	if !a.IsValid() {
		return false
	}
	a = a.Unmap()
	if a.Zone() != "" {
		return false
	}
	if a.Is6() {
		switch {
		case nat64.Contains(a) || nat64Local.Contains(a):
			b := a.As16()
			return nat64.Contains(a) && AddrAllowed(netip.AddrFrom4([4]byte(b[12:16])))
		case sixToFour.Contains(a):
			b := a.As16()
			return AddrAllowed(netip.AddrFrom4([4]byte(b[2:6])))
		}
	}
	if !a.IsGlobalUnicast() || a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() ||
		a.IsMulticast() || a.IsUnspecified() || a.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return true
}
