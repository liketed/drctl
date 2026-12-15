package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/liketed/dreamrouter-go/check"
	"github.com/liketed/dreamrouter-go/unifi"
)

// networkIPv6 gives a LAN network IPv6 from an internet connection's
// delegated prefix, a fixed /64, or none.
func networkIPv6(ctx context.Context, c *command) error {
	usage := "[NETWORK] [--from wan2] [--prefix-id auto|HEX] [--slaac | --dhcpv6] [--ra-priority high|medium|low] | --static SUBNET | --off"
	fs := c.flags(usage)
	from := fs.String("from", "", `internet connection whose delegated prefix to use: wan, wan2 or its name (default: the one that delegates its prefix)`)
	prefixID := fs.String("prefix-id", "", `which /64 of the prefix, in hex (0 to ff for a /56), or "auto" for the router's choice (the default)`)
	slaac := fs.Bool("slaac", false, "devices make their own addresses (the default)")
	dhcpv6 := fs.Bool("dhcpv6", false, "devices get addresses from the router's DHCPv6 server")
	raPrio := fs.String("ra-priority", "", "router advertisement priority: high (the default), medium or low")
	static := fs.String("static", "", "a fixed /64 instead, the router's address on it, e.g. 2001:db8:0:1::1/64")
	off := fs.Bool("off", false, "no IPv6 on this network")
	args, err := c.parse(0, 1)
	if err != nil {
		return err
	}
	if *slaac && *dhcpv6 {
		return usagef("use only one of --slaac and --dhcpv6")
	}
	if *off && (*from != "" || *prefixID != "" || *slaac || *dhcpv6 || *raPrio != "" || *static != "") {
		return usagef("--off takes no other options")
	}
	if *static != "" && (*from != "" || *prefixID != "") {
		return usagef("--static doesn't go with --from or --prefix-id")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	lans, err := lanNetworks(ctx, api)
	if err != nil {
		return err
	}
	name := ""
	if len(args) == 1 {
		name = args[0]
	}
	n, err := pickNetwork(lans, name)
	if err != nil {
		return err
	}
	all, err := api.ListNetworks(ctx)
	if err != nil {
		return err
	}
	wans, err := api.ListWANs(ctx)
	if err != nil {
		return err
	}

	v := n.NetworkIPv6
	switch {
	case *off:
		v = unifi.NetworkIPv6{IPv6Type: unifi.LANIPv6None}
	case *static != "":
		v.IPv6Type, v.IPv6Subnet = unifi.LANIPv6Static, *static
	default:
		v.IPv6Type = unifi.LANIPv6PD
		switch {
		case *from != "":
			w, err := findWAN(wans, *from)
			if err != nil {
				if w, err = findWANByInterface(wans, *from); err != nil {
					return err
				}
			}
			v.PDInterface = unifi.WANInterfaceName(w.NetworkGroup)
		case n.IPv6Type != unifi.LANIPv6PD || v.PDInterface == "":
			var delegating []unifi.WAN
			for _, w := range wans {
				if w.Delegation == unifi.DelegationPD && w.Mode == unifi.IPv6DHCPv6 {
					delegating = append(delegating, w)
				}
			}
			switch len(delegating) {
			case 0:
				return fmt.Errorf("no internet connection delegates an IPv6 prefix; turn that on first, e.g.: drctl wan set %s --ipv6 dhcpv6", quoteArg(primaryName(wans)))
			case 1:
				v.PDInterface = unifi.WANInterfaceName(delegating[0].NetworkGroup)
			default:
				return usagef("several connections delegate a prefix; say which with --from")
			}
		}
		switch {
		case *prefixID == "auto" || (*prefixID == "" && n.IPv6Type != unifi.LANIPv6PD):
			v.PDPrefixIDAuto, v.PDPrefixID = true, ""
		case *prefixID != "":
			v.PDPrefixIDAuto, v.PDPrefixID = false, unifi.PrefixID(strings.ToLower(strings.TrimPrefix(*prefixID, "0x")))
		}
	}
	if v.IPv6On() {
		switch {
		case *dhcpv6:
			v.IPv6Assignment = "dhcpv6"
		case *slaac || v.IPv6Assignment == "":
			v.IPv6Assignment = "slaac"
		}
		if *raPrio != "" {
			v.IPv6RAPriority = *raPrio
		}
		v.IPv6RA = true
	}
	if err := check.NetworkIPv6(&v, n.ID, all, wans); err != nil {
		return err
	}
	before, after := ipv6Text(n.NetworkIPv6, wans), ipv6Text(v, wans)
	if before == after {
		c.out("nothing to change on network %s (IPv6 %s)", n.Name, after)
		return nil
	}
	if !c.dryRun {
		if _, err := api.UpdateNetwork(ctx, n.ID, v.Fields()); err != nil {
			return err
		}
	}
	c.out("%s IPv6 on network %s from %s to %s", c.verb("changed", "change"), n.Name, before, after)
	if !c.dryRun && v.IPv6On() {
		c.out("devices pick up IPv6 from the router's next advertisement (within minutes; at once when they reconnect)")
		if v.IPv6Type == unifi.LANIPv6PD {
			if _, live, err := api.IPv6Status(ctx); err == nil {
				for _, l := range live {
					if l.NetworkID == n.ID && len(l.Subnets) > 0 {
						c.out("network %s has %s", n.Name, strings.Join(l.Subnets, ", "))
					}
				}
			}
		}
	}
	return nil
}

// ipv6Text describes a network's IPv6 settings, e.g. "a /64 of Internet 2's
// prefix (prefix ID auto), SLAAC".
func ipv6Text(v unifi.NetworkIPv6, wans []unifi.WAN) string {
	var s string
	switch v.IPv6Type {
	case "", unifi.LANIPv6None:
		return "off"
	case unifi.LANIPv6PD:
		from := v.PDInterface
		for _, w := range wans {
			if unifi.WANInterfaceName(w.NetworkGroup) == v.PDInterface {
				from = w.Name
			}
		}
		id := "auto"
		if !v.PDPrefixIDAuto {
			id = string(v.PDPrefixID)
		}
		s = fmt.Sprintf("a /64 of %s's prefix (prefix ID %s)", from, id)
	case unifi.LANIPv6Static:
		s = "static " + v.IPv6Subnet
	case unifi.LANIPv6Single:
		s = "the connection's own /64"
	default:
		s = v.IPv6Type
	}
	assign := map[string]string{"slaac": "SLAAC", "dhcpv6": "DHCPv6"}[v.IPv6Assignment]
	if assign != "" {
		s += ", " + assign
	}
	if !v.IPv6RA {
		s += ", no router advertisements"
	}
	return s
}

func findWANByInterface(wans []unifi.WAN, iface string) (unifi.WAN, error) {
	var names []string
	for _, w := range wans {
		if unifi.WANInterfaceName(w.NetworkGroup) == strings.ToLower(iface) {
			return w, nil
		}
		names = append(names, fmt.Sprintf("%s (%s)", unifi.WANInterfaceName(w.NetworkGroup), w.Name))
	}
	return unifi.WAN{}, fmt.Errorf("no internet connection %q (connections: %s)", iface, strings.Join(names, ", "))
}

func primaryName(wans []unifi.WAN) string {
	for _, w := range wans {
		if w.IsPrimary() {
			return w.Name
		}
	}
	if len(wans) > 0 {
		return wans[0].Name
	}
	return "NAME"
}

// liveIPv6Text is a network's live IPv6 subnets, from lans (IPv6Status).
func liveIPv6Text(n unifi.Network, live []unifi.LANIPv6) string {
	for _, l := range live {
		if l.NetworkID == n.ID || (l.NetworkID == "" && l.Name == n.Name) {
			return strings.Join(l.Subnets, ", ")
		}
	}
	return ""
}
