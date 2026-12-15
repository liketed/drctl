package cli

import (
	"strings"
	"testing"

	"github.com/liketed/dreamrouter-go/unifi"
)

// IPv6 as set up on the real router: Internet 2 up, getting IPv6 by
// DHCPv6 and delegating its prefix; the Default LAN taking a /64 of it.
func TestIPv6(t *testing.T) {
	r := wanRouter(t)
	r.SetPortLink("eth4", true) // Internet 2 up

	drctl(t, r, "network", "ipv6").fails(t, 1, `no internet connection delegates an IPv6 prefix; turn that on first, e.g.: drctl wan set 'Internet 1' --ipv6 dhcpv6`)
	drctl(t, r, "wan", "show", "Internet 2").ok(t).says(t, "ipv6:        off")

	drctl(t, r, "wan", "set", "Internet 2", "--ipv6", "dhcpv6", "--dry-run").ok(t).
		says(t, "would change IPv6 from off to DHCPv6, prefix delegation (size auto) on Internet 2")
	drctl(t, r, "wan", "set", "Internet 2", "--ipv6", "dhcpv6").ok(t).
		says(t, "changed IPv6 from off to DHCPv6, prefix delegation (size auto) on Internet 2")
	drctl(t, r, "wan", "set", "Internet 2", "--ipv6", "dhcpv6").ok(t).says(t, "nothing to change on Internet 2")
	drctl(t, r, "wan", "show", "Internet 2").ok(t).says(t, "ipv6:        DHCPv6, prefix delegation (size auto); address 2001:db8:2200::")

	drctl(t, r, "network", "ipv6", "--dry-run").ok(t).
		says(t, "would change IPv6 on network Default from off to a /64 of Internet 2's prefix (prefix ID auto), SLAAC")
	drctl(t, r, "network", "ipv6").ok(t).
		says(t, "changed IPv6 on network Default from off to a /64 of Internet 2's prefix (prefix ID auto), SLAAC",
			"network Default has 2001:db8:2200::1/64")
	drctl(t, r, "network", "ipv6").ok(t).says(t, "nothing to change on network Default")
	drctl(t, r, "network", "show").ok(t).
		says(t, "IPv6             a /64 of Internet 2's prefix (prefix ID auto), SLAAC; now 2001:db8:2200::1/64")
	drctl(t, r, "network", "show", "--format", "csv").ok(t).says(t, ",pd,wan2,auto,2001:db8:2200::1/64\n")
	drctl(t, r, "status").ok(t).says(t, "ipv6:       2001:db8:2200:: via Internet 2; 2001:db8:2200::1/64 on Default")
	drctl(t, r, "status", "--format", "json").ok(t).says(t, `"subnets": [`, `"2001:db8:2200::1/64"`, `"from": "wan2"`)

	// A fixed /64, then the checks.
	drctl(t, r, "network", "ipv6", "--prefix-id", "1a").ok(t).
		says(t, "from a /64 of Internet 2's prefix (prefix ID auto), SLAAC to a /64 of Internet 2's prefix (prefix ID 1a), SLAAC",
			"network Default has 2001:db8:2200:1a::1/64")
	drctl(t, r, "network", "ipv6", "--prefix-id", "zz").fails(t, 1, `prefix ID "zz" must be hex`)
	drctl(t, r, "network", "ipv6", "--from", "Internet 1").fails(t, 1, "Internet 1 doesn't get IPv6 by DHCPv6 (it is off); turn that on first")
	drctl(t, r, "network", "ipv6", "--from", "wan9").fails(t, 1, `no internet connection "wan9"`)
	drctl(t, r, "network", "ipv6", "--off", "--slaac").fails(t, 2, "--off takes no other options")
	drctl(t, r, "wan", "set", "Internet 2", "--pd-size", "40").fails(t, 1, "prefix size /40 must be from /48 to /64")
	drctl(t, r, "wan", "set", "Internet 1", "--pd-size", "56").fails(t, 2, "--pd-size and --no-delegation go with --ipv6 dhcpv6")

	// The connection's IPv6 can't go while a network uses its prefix.
	drctl(t, r, "wan", "set", "Internet 2", "--ipv6", "off").
		fails(t, 1, "Default takes its IPv6 from Internet 2's prefix; turn that off first: drctl network ipv6 Default --off")
	drctl(t, r, "network", "ipv6", "--off").ok(t).says(t, "changed IPv6 on network Default from a /64 of Internet 2's prefix (prefix ID 1a), SLAAC to off")
	drctl(t, r, "wan", "set", "Internet 2", "--ipv6", "off").ok(t).says(t, "changed IPv6 from DHCPv6, prefix delegation (size auto) to off on Internet 2")
	if out := drctl(t, r, "status").ok(t).stdout; strings.Contains(out, "ipv6:") {
		t.Fatalf("status still shows IPv6: %s", out)
	}

	// A fixed prefix size, and IPv6 DNS servers.
	drctl(t, r, "wan", "set", "Internet 2", "--ipv6", "dhcpv6", "--pd-size", "60", "--ipv6-dns", "2606:4700:4700::1111").ok(t).
		says(t, "IPv6 from off to DHCPv6, prefix delegation (size /60), DNS 2606:4700:4700::1111")
	drctl(t, r, "network", "ipv6", "--prefix-id", "10").fails(t, 1, "prefix ID 10 doesn't fit Internet 2's /60 (0 to f)")
	drctl(t, r, "wan", "set", "Internet 2", "--ipv6-dns", "1.1.1.1").fails(t, 1, `"1.1.1.1" is not an IPv6 address`)
}

func TestPickNetworkSkipsVPN(t *testing.T) {
	lans := []unifi.Network{
		{ID: "1", Name: "Default", Purpose: "corporate", Subnet: "192.168.1.1/24"},
		{ID: "2", Name: "WireGuard VPN", Purpose: unifi.PurposeRemoteUserVPN, Subnet: "192.168.4.1/24"},
	}
	if n, err := pickNetwork(lans, ""); err != nil || n.Name != "Default" {
		t.Fatalf("pickNetwork = %q, %v; want Default", n.Name, err)
	}
	if n, err := pickNetwork(lans, "wireguard vpn"); err != nil || n.ID != "2" {
		t.Fatalf("by name = %q, %v", n.Name, err)
	}
	lans = append(lans, unifi.Network{ID: "3", Name: "IoT", Purpose: "corporate", Subnet: "192.168.2.1/24"})
	if _, err := pickNetwork(lans, ""); err == nil {
		t.Fatal("two local networks: want an error")
	}
}
