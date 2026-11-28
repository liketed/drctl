package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/liketed/dreamrouter-go/check"
	"github.com/liketed/dreamrouter-go/unifi"
)

func openVPNServer(ctx context.Context, api *unifi.Client) (unifi.VPNServer, error) {
	servers, err := api.ListVPNServers(ctx)
	if err != nil {
		return unifi.VPNServer{}, err
	}
	for _, s := range servers {
		if s.VPNType == unifi.VPNTypeOpenVPN {
			return s, nil
		}
	}
	return unifi.VPNServer{}, fmt.Errorf(`the router has no OpenVPN server; create one with "drctl vpn openvpn create --subnet 192.168.5.1/24"`)
}

func ovpnCreate(ctx context.Context, c *command) error {
	fs := c.flags("--subnet ADDR/PREFIX [--name NAME] [--port N] [--protocol udp|tcp] [--interface wan] [--dns IP[,IP]] [--disabled]")
	subnet := fs.String("subnet", "", "the router's address on the VPN clients' network, e.g. 192.168.5.1/24 (a private range no network uses)")
	name := fs.String("name", "OpenVPN", "name shown in the web UI (at most 32 characters)")
	port := fs.Int("port", 0, "port clients connect to (default: the router's suggestion, usually 1194)")
	proto := fs.String("protocol", "udp", "udp, or tcp (gets through more networks that block VPNs; not on the router's own TCP ports 22, 80, 443, 8443)")
	iface := fs.String("interface", "wan", "internet connection clients connect to: wan, wan2, …")
	dns := fs.String("dns", "", "DNS servers for clients, at most two (default: the router)")
	disabled := fs.Bool("disabled", false, "create the server switched off (no port opened)")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	if *subnet == "" {
		return usagef("an OpenVPN server needs --subnet, e.g. --subnet 192.168.5.1/24")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	if *port == 0 {
		if *port, err = api.SuggestOpenVPNPort(ctx); err != nil {
			*port = 1194
		}
	}
	networks, err := api.ListNetworks(ctx)
	if err != nil {
		return err
	}
	servers, err := api.ListVPNServers(ctx)
	if err != nil {
		return err
	}
	spec := unifi.OpenVPNServerSpec{Name: *name, Enabled: !*disabled, Subnet: *subnet, Port: *port, Protocol: *proto, Interface: *iface, DNS: splitList(*dns)}
	if err := check.OpenVPNServer(&spec, "", networks, servers); err != nil {
		return err
	}
	if err := c.ensureRADIUS(ctx, api); err != nil {
		return err
	}
	if !c.dryRun {
		if _, err := api.CreateOpenVPNServer(ctx, spec); err != nil {
			return err
		}
	}
	state := ""
	if *disabled {
		state = " (disabled)"
	}
	proto2 := strings.ToLower(spec.Protocol)
	c.out("%s OpenVPN server %q on %s, %s port %d, for clients in %s%s", c.verb("created", "create"), spec.Name, spec.Interface, proto2, spec.Port, spec.Subnet, state)
	if !*disabled {
		c.out("the router now accepts OpenVPN (%s %d) from the internet on %s", proto2, spec.Port, spec.Interface)
		c.warnWAN(ctx, api, spec.Interface)
	}
	c.out(`users are the VPN users ("drctl vpn user add NAME"); write the clients' file with "drctl vpn openvpn config --endpoint HOST"`)
	return nil
}

func ovpnShow(ctx context.Context, c *command) error {
	c.flags("")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := openVPNServer(ctx, api)
	if err != nil {
		return err
	}
	state := "enabled"
	if !s.Enabled {
		state = "disabled"
	}
	dns := "the router"
	if d := s.DNS(); len(d) > 0 {
		dns = strings.Join(d, ", ")
	}
	c.out("name:        %s (%s)", s.Name, state)
	c.out("connection:  %s, %s port %d", s.OpenVPNInterface, strings.ToLower(s.Protocol), s.LocalPort)
	c.out("subnet:      %s (clients get %s-%s)", s.Subnet, s.DHCPStart, s.DHCPStop)
	c.out("DNS:         %s", dns)
	if s.Enabled {
		c.warnWAN(ctx, api, s.OpenVPNInterface)
	}
	return nil
}

func ovpnEnable(ctx context.Context, c *command) error  { return c.setOVPNEnabled(ctx, true) }
func ovpnDisable(ctx context.Context, c *command) error { return c.setOVPNEnabled(ctx, false) }

func (c *command) setOVPNEnabled(ctx context.Context, enable bool) error {
	c.flags("")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := openVPNServer(ctx, api)
	if err != nil {
		return err
	}
	word := map[bool][2]string{true: {"enabled", "enable"}, false: {"disabled", "disable"}}[enable]
	if s.Enabled == enable {
		c.out("OpenVPN server %q is already %s", s.Name, word[0])
		return nil
	}
	if enable {
		if err := c.ensureRADIUS(ctx, api); err != nil {
			return err
		}
	}
	if !c.dryRun {
		if _, err := api.UpdateVPNServer(ctx, s.ID, map[string]any{"enabled": enable}); err != nil {
			return err
		}
	}
	c.out("%s OpenVPN server %q", c.verb(word[0], word[1]), s.Name)
	if enable {
		c.warnWAN(ctx, api, s.OpenVPNInterface)
	}
	return nil
}

func ovpnSet(ctx context.Context, c *command) error {
	fs := c.flags("[--port N] [--protocol udp|tcp] [--interface wan2] [--dns IP[,IP] | --dns router]")
	port := fs.Int("port", 0, "a new port (every client needs a new file)")
	proto := fs.String("protocol", "", "udp or tcp (every client needs a new file)")
	iface := fs.String("interface", "", "another internet connection: wan, wan2, …")
	dns := fs.String("dns", "", `DNS servers for clients, at most two, or "router"`)
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	if *port == 0 && *proto == "" && *iface == "" && *dns == "" {
		return usagef("say what to change: --port, --protocol, --interface or --dns")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := openVPNServer(ctx, api)
	if err != nil {
		return err
	}
	spec := unifi.OpenVPNServerSpec{Name: s.Name, Subnet: s.Subnet, Port: s.LocalPort, Protocol: s.Protocol, Interface: s.OpenVPNInterface, DNS: s.DNS()}
	if *port != 0 {
		spec.Port = *port
	}
	if *proto != "" {
		spec.Protocol = *proto
	}
	if *iface != "" {
		spec.Interface = *iface
	}
	switch *dns {
	case "":
	case "router":
		spec.DNS = nil
	default:
		spec.DNS = splitList(*dns)
	}
	networks, err := api.ListNetworks(ctx)
	if err != nil {
		return err
	}
	servers, err := api.ListVPNServers(ctx)
	if err != nil {
		return err
	}
	if err := check.OpenVPNServer(&spec, s.ID, networks, servers); err != nil {
		return err
	}
	fields := map[string]any{"local_port": spec.Port, "vpn_protocol": spec.Protocol, "openvpn_interface": spec.Interface}
	for k, v := range unifi.VPNDNSFields(spec.DNS) {
		fields[k] = v
	}
	if !c.dryRun {
		if _, err := api.UpdateVPNServer(ctx, s.ID, fields); err != nil {
			return err
		}
	}
	c.out("%s OpenVPN server %q: %s, %s port %d", c.verb("changed", "change"), s.Name, spec.Interface, strings.ToLower(spec.Protocol), spec.Port)
	if spec.Port != s.LocalPort || spec.Protocol != s.Protocol {
		c.out("every client needs a new file: drctl vpn openvpn config --endpoint HOST")
	}
	c.warnWAN(ctx, api, spec.Interface)
	return nil
}

func ovpnDelete(ctx context.Context, c *command) error {
	c.flags("")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := openVPNServer(ctx, api)
	if err != nil {
		return err
	}
	if !c.dryRun {
		if err := api.DeleteVPNServer(ctx, s.ID); err != nil {
			return err
		}
	}
	c.out("%s OpenVPN server %q (the VPN users are kept; they may also use the L2TP server)", c.verb("deleted", "delete"), s.Name)
	return nil
}

// ovpnConfig writes the clients' .ovpn file. It is the same for every user:
// they sign in with their own VPN user name and password.
func ovpnConfig(ctx context.Context, c *command) error {
	fs := c.flags("--endpoint HOST [--out FILE] [--split-tunnel]")
	endpoint := fs.String("endpoint", "", "address clients connect to, e.g. home.duckdns.org (instead of the router's current address)")
	out := fs.String("out", "openvpn.ovpn", `file to write ("-" for standard output)`)
	split := fs.Bool("split-tunnel", false, "send only the LAN through the VPN (names on the LAN may not resolve on iPhones and Macs)")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	if *endpoint == "" {
		return usagef("the file needs --endpoint, the address clients connect to, e.g. home.duckdns.org")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := openVPNServer(ctx, api)
	if err != nil {
		return err
	}
	conf, err := api.OpenVPNClientConfig(ctx, s.ID)
	if err != nil {
		return err
	}
	conf = unifi.ReplaceOpenVPNRemote(conf, *endpoint)
	if !*split {
		conf = unifi.OpenVPNFullTunnel(conf)
	}
	if *out == "-" {
		_, err := fmt.Fprint(c.env.Stdout, conf)
		return err
	}
	if err := os.WriteFile(*out, []byte(conf), 0o600); err != nil {
		return err
	}
	c.out("wrote %s: import it into the OpenVPN app; users sign in with their VPN user name and password (drctl vpn user add). It holds the server's certificates, so share it only with your users", *out)
	if !s.Enabled {
		c.warn("the OpenVPN server is disabled: drctl vpn openvpn enable")
	}
	return nil
}
