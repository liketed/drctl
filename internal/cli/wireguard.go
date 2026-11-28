package cli

import (
	"context"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/liketed/dreamrouter-go/check"
	"github.com/liketed/dreamrouter-go/unifi"
	"github.com/liketed/dreamrouter-go/wgconfig"
)

func wgServers(ctx context.Context, api *unifi.Client) ([]unifi.VPNServer, error) {
	all, err := api.ListVPNServers(ctx)
	if err != nil {
		return nil, err
	}
	var out []unifi.VPNServer
	for _, s := range all {
		if s.VPNType == unifi.VPNTypeWireGuard {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// pickWGServer finds the WireGuard server by name, or the only one.
func pickWGServer(ctx context.Context, api *unifi.Client, name string) (unifi.VPNServer, error) {
	servers, err := wgServers(ctx, api)
	if err != nil {
		return unifi.VPNServer{}, err
	}
	var names []string
	for _, s := range servers {
		if name != "" && (strings.EqualFold(s.Name, name) || s.ID == name) {
			return s, nil
		}
		names = append(names, s.Name)
	}
	switch {
	case len(servers) == 0:
		return unifi.VPNServer{}, fmt.Errorf(`the router has no WireGuard server; create one with "drctl vpn wireguard create --subnet 192.168.4.1/24"`)
	case name == "" && len(servers) == 1:
		return servers[0], nil
	case name == "":
		return unifi.VPNServer{}, usagef("the router has several WireGuard servers; choose one with --server (servers: %s)", strings.Join(names, ", "))
	}
	return unifi.VPNServer{}, fmt.Errorf("no WireGuard server %q (servers: %s)", name, strings.Join(names, ", "))
}

func wgCreate(ctx context.Context, c *command) error {
	fs := c.flags("--subnet ADDR/PREFIX [--name NAME] [--port N] [--interface wan] [--dns IP[,IP]] [--disabled]")
	subnet := fs.String("subnet", "", "the router's address on the VPN clients' network, e.g. 192.168.4.1/24 (a private range no network uses)")
	name := fs.String("name", "WireGuard VPN", "name shown in the web UI (at most 32 characters)")
	port := fs.Int("port", 0, "UDP port clients connect to (default: the router's suggestion, usually 51820)")
	iface := fs.String("interface", "wan", "internet connection clients connect to: wan, wan2, …")
	dns := fs.String("dns", "", "DNS servers for clients, at most two (default: the router)")
	disabled := fs.Bool("disabled", false, "create the server switched off (no port opened)")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	if *subnet == "" {
		return usagef("a WireGuard server needs --subnet, e.g. --subnet 192.168.4.1/24")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	if *port == 0 {
		if *port, err = api.SuggestWireGuardPort(ctx); err != nil {
			*port = 51820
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
	spec := unifi.WireGuardServerSpec{Name: *name, Enabled: !*disabled, Subnet: *subnet, Port: *port, Interface: *iface, DNS: splitList(*dns)}
	if err := check.WireGuardServer(&spec, "", networks, servers); err != nil {
		return err
	}
	if !c.dryRun {
		if _, err := api.CreateWireGuardServer(ctx, spec); err != nil {
			return err
		}
	}
	state := ""
	if *disabled {
		state = " (disabled)"
	}
	c.out("%s WireGuard server %q on %s, UDP port %d, for clients in %s%s", c.verb("created", "create"), spec.Name, spec.Interface, spec.Port, spec.Subnet, state)
	if !*disabled {
		c.out("the router now accepts WireGuard (UDP %d) from the internet on %s", spec.Port, spec.Interface)
		c.warnWAN(ctx, api, spec.Interface)
	}
	c.out(`add users with "drctl vpn wireguard user add NAME --endpoint HOST"`)
	return nil
}

func wgList(ctx context.Context, c *command) error {
	fs := c.flags("[--format table|csv|json]")
	format := fs.String("format", "table", "output format: table, csv or json")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	servers, err := wgServers(ctx, api)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, s := range servers {
		state := "enabled"
		if !s.Enabled {
			state = "disabled"
		}
		users, err := api.ListWireGuardUsers(ctx, s.ID)
		if err != nil {
			return err
		}
		rows = append(rows, []string{s.Name, state, s.WireGuardInterface, strconv.Itoa(s.LocalPort), s.Subnet, strconv.Itoa(len(users))})
	}
	return output(c.env.Stdout, *format, []string{"name", "state", "connection", "port", "subnet", "users"}, rows)
}

func wgShow(ctx context.Context, c *command) error {
	fs := c.flags("[--server NAME]")
	server := fs.String("server", "", "the WireGuard server, when there are several")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := pickWGServer(ctx, api, *server)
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
	c.out("connection:  %s, UDP port %d", s.WireGuardInterface, s.LocalPort)
	c.out("subnet:      %s (clients get %s-%s)", s.Subnet, s.DHCPStart, s.DHCPStop)
	c.out("DNS:         %s", dns)
	c.out("public key:  %s", s.WireGuardPublicKey)
	if s.Enabled {
		c.warnWAN(ctx, api, s.WireGuardInterface)
	}
	return nil
}

func wgEnable(ctx context.Context, c *command) error  { return c.setWGEnabled(ctx, true) }
func wgDisable(ctx context.Context, c *command) error { return c.setWGEnabled(ctx, false) }

func (c *command) setWGEnabled(ctx context.Context, enable bool) error {
	fs := c.flags("[--server NAME]")
	server := fs.String("server", "", "the WireGuard server, when there are several")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := pickWGServer(ctx, api, *server)
	if err != nil {
		return err
	}
	word := map[bool][2]string{true: {"enabled", "enable"}, false: {"disabled", "disable"}}[enable]
	if s.Enabled == enable {
		c.out("WireGuard server %q is already %s", s.Name, word[0])
		return nil
	}
	if !c.dryRun {
		if _, err := api.UpdateVPNServer(ctx, s.ID, map[string]any{"enabled": enable}); err != nil {
			return err
		}
	}
	c.out("%s WireGuard server %q", c.verb(word[0], word[1]), s.Name)
	if enable {
		c.warnWAN(ctx, api, s.WireGuardInterface)
	}
	return nil
}

func wgSet(ctx context.Context, c *command) error {
	fs := c.flags("[--server NAME] [--port N] [--interface wan2] [--dns IP[,IP] | --dns router]")
	server := fs.String("server", "", "the WireGuard server, when there are several")
	port := fs.Int("port", 0, "a new UDP port (every client's Endpoint must change too)")
	iface := fs.String("interface", "", "another internet connection: wan, wan2, …")
	dns := fs.String("dns", "", `DNS servers for clients, at most two, or "router"`)
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	if *port == 0 && *iface == "" && *dns == "" {
		return usagef("say what to change: --port, --interface or --dns")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := pickWGServer(ctx, api, *server)
	if err != nil {
		return err
	}
	spec := unifi.WireGuardServerSpec{Name: s.Name, Subnet: s.Subnet, Port: s.LocalPort, Interface: s.WireGuardInterface, DNS: s.DNS()}
	if *port != 0 {
		spec.Port = *port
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
	if err := check.WireGuardServer(&spec, s.ID, networks, servers); err != nil {
		return err
	}
	fields := map[string]any{"local_port": spec.Port, "wireguard_interface": spec.Interface}
	for k, v := range unifi.VPNDNSFields(spec.DNS) {
		fields[k] = v
	}
	if !c.dryRun {
		if _, err := api.UpdateVPNServer(ctx, s.ID, fields); err != nil {
			return err
		}
	}
	c.out("%s WireGuard server %q: %s, UDP port %d", c.verb("changed", "change"), s.Name, spec.Interface, spec.Port)
	if spec.Port != s.LocalPort {
		c.out("every client's Endpoint needs the new port: make new configurations with drctl vpn wireguard user rekey")
	}
	c.warnWAN(ctx, api, spec.Interface)
	return nil
}

func wgDelete(ctx context.Context, c *command) error {
	fs := c.flags("[--server NAME]")
	server := fs.String("server", "", "the WireGuard server, when there are several")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := pickWGServer(ctx, api, *server)
	if err != nil {
		return err
	}
	users, err := api.ListWireGuardUsers(ctx, s.ID)
	if err != nil {
		return err
	}
	if !c.dryRun {
		if len(users) > 0 {
			var ids []string
			for _, u := range users {
				ids = append(ids, u.ID)
			}
			if err := api.DeleteWireGuardUsers(ctx, s.ID, ids); err != nil {
				return err
			}
		}
		if err := api.DeleteVPNServer(ctx, s.ID); err != nil {
			return err
		}
	}
	c.out("%s WireGuard server %q and its %d users", c.verb("deleted", "delete"), s.Name, len(users))
	return nil
}

func findWGUser(users []unifi.WireGuardUser, name string) (unifi.WireGuardUser, error) {
	var names []string
	for _, u := range users {
		if strings.EqualFold(u.Name, name) {
			return u, nil
		}
		names = append(names, u.Name)
	}
	if len(names) == 0 {
		return unifi.WireGuardUser{}, fmt.Errorf("no WireGuard user %q (there are none)", name)
	}
	return unifi.WireGuardUser{}, fmt.Errorf("no WireGuard user %q (users: %s)", name, strings.Join(names, ", "))
}

func wgUserList(ctx context.Context, c *command) error {
	fs := c.flags("[--server NAME] [--format table|csv|json]")
	server := fs.String("server", "", "the WireGuard server, when there are several")
	format := fs.String("format", "table", "output format: table, csv or json")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := pickWGServer(ctx, api, *server)
	if err != nil {
		return err
	}
	users, err := api.ListWireGuardUsers(ctx, s.ID)
	if err != nil {
		return err
	}
	sort.Slice(users, func(i, j int) bool { return strings.ToLower(users[i].Name) < strings.ToLower(users[j].Name) })
	var rows [][]string
	for _, u := range users {
		psk := "no"
		if u.PresharedKey != "" {
			psk = "yes"
		}
		rows = append(rows, []string{u.Name, u.InterfaceIP, u.PublicKey, psk})
	}
	return output(c.env.Stdout, *format, []string{"name", "address", "public key", "preshared key"}, rows)
}

// wgClientFlags are the flags of the commands that write a client
// configuration.
type wgClientFlags struct {
	endpoint, out *string
	split, noPSK  *bool
}

func (c *command) wgClientFlags() wgClientFlags {
	return wgClientFlags{
		endpoint: c.fs.String("endpoint", "", "address clients connect to, e.g. home.duckdns.org (the port is the server's)"),
		out:      c.fs.String("out", "", `file for the client configuration (default NAME.conf; "-" for standard output)`),
		split:    c.fs.Bool("split-tunnel", false, "send only the router's networks through the VPN, not all traffic"),
		noPSK:    c.fs.Bool("no-preshared-key", false, "don't add a preshared key (an extra secret per user)"),
	}
}

// writeWGConfig writes the configuration for user u of server s.
func (c *command) writeWGConfig(ctx context.Context, api *unifi.Client, f wgClientFlags, s unifi.VPNServer, u unifi.WireGuardUser, private string) error {
	endpoint := *f.endpoint
	if _, _, err := net.SplitHostPort(endpoint); err != nil {
		endpoint = net.JoinHostPort(endpoint, strconv.Itoa(s.LocalPort))
	}
	dns := s.DNS()
	if len(dns) == 0 {
		dns = []string{strings.Split(s.Subnet, "/")[0]} // the router, on the VPN subnet
	}
	var allowed []string
	if *f.split {
		networks, err := api.ListNetworks(ctx)
		if err != nil {
			return err
		}
		for _, n := range networks {
			if n.IsLAN() || n.ID == s.ID {
				if _, p, err := net.ParseCIDR(n.Subnet); err == nil {
					allowed = append(allowed, p.String())
				}
			}
		}
	}
	conf, err := wgconfig.Client{PrivateKey: private, Address: u.InterfaceIP, DNS: dns, ServerPublicKey: s.WireGuardPublicKey,
		PresharedKey: u.PresharedKey, Endpoint: endpoint, AllowedIPs: allowed}.Config()
	if err != nil {
		return err
	}
	out := *f.out
	if out == "" {
		out = u.Name + ".conf"
	}
	if out == "-" {
		_, err := fmt.Fprint(c.env.Stdout, conf)
		return err
	}
	if err := os.WriteFile(out, []byte(conf), 0o600); err != nil {
		return err
	}
	c.out("wrote %s: import it into the WireGuard app (or show it as a QR code: qrencode -t ansiutf8 < %s); it holds the private key, so send it privately and delete it after importing", out, out)
	return nil
}

func wgUserAdd(ctx context.Context, c *command) error {
	fs := c.flags("NAME --endpoint HOST [--server NAME] [--ip ADDR] [--out FILE] [--split-tunnel] [--no-preshared-key]")
	server := fs.String("server", "", "the WireGuard server, when there are several")
	ip := fs.String("ip", "", "the user's address in the server's subnet (default: the first free one)")
	f := c.wgClientFlags()
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	if *f.endpoint == "" {
		return usagef("a WireGuard user needs --endpoint, the address clients connect to, e.g. home.duckdns.org")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := pickWGServer(ctx, api, *server)
	if err != nil {
		return err
	}
	users, err := api.ListWireGuardUsers(ctx, s.ID)
	if err != nil {
		return err
	}
	if *ip == "" {
		if *ip, err = check.FreeWireGuardAddress(s, users); err != nil {
			return err
		}
	}
	private, public, err := unifi.NewWireGuardKeyPair()
	if err != nil {
		return err
	}
	u := unifi.WireGuardUser{Name: args[0], InterfaceIP: *ip, PublicKey: public}
	if !*f.noPSK {
		if u.PresharedKey, err = unifi.NewWireGuardPresharedKey(); err != nil {
			return err
		}
	}
	if err := check.WireGuardUser(&u, s, users); err != nil {
		return err
	}
	if c.dryRun {
		c.out("would add WireGuard user %s (%s) to %q and write its configuration", u.Name, u.InterfaceIP, s.Name)
		return nil
	}
	saved, err := api.CreateWireGuardUsers(ctx, s.ID, []unifi.WireGuardUser{u})
	if err != nil {
		return err
	}
	c.out("added WireGuard user %s (%s) to %q", saved[0].Name, saved[0].InterfaceIP, s.Name)
	if !s.Enabled {
		c.warn("the WireGuard server is disabled: drctl vpn wireguard enable")
	}
	return c.writeWGConfig(ctx, api, f, s, saved[0], private)
}

// wgUserRekey gives a user new keys and writes a new configuration: the old
// one stops working. The router never has a user's private key, so this is
// also how to get a configuration again.
func wgUserRekey(ctx context.Context, c *command) error {
	fs := c.flags("NAME --endpoint HOST [--server NAME] [--out FILE] [--split-tunnel] [--no-preshared-key]")
	server := fs.String("server", "", "the WireGuard server, when there are several")
	f := c.wgClientFlags()
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	if *f.endpoint == "" {
		return usagef("a configuration needs --endpoint, the address clients connect to, e.g. home.duckdns.org")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := pickWGServer(ctx, api, *server)
	if err != nil {
		return err
	}
	users, err := api.ListWireGuardUsers(ctx, s.ID)
	if err != nil {
		return err
	}
	u, err := findWGUser(users, args[0])
	if err != nil {
		return err
	}
	private, public, err := unifi.NewWireGuardKeyPair()
	if err != nil {
		return err
	}
	u.PublicKey, u.PresharedKey = public, ""
	if !*f.noPSK {
		if u.PresharedKey, err = unifi.NewWireGuardPresharedKey(); err != nil {
			return err
		}
	}
	if err := check.WireGuardUser(&u, s, users); err != nil {
		return err
	}
	if c.dryRun {
		c.out("would give WireGuard user %s new keys and write a new configuration", u.Name)
		return nil
	}
	saved, err := api.UpdateWireGuardUsers(ctx, s.ID, []unifi.WireGuardUser{u})
	if err != nil {
		return err
	}
	c.out("gave WireGuard user %s new keys; the old configuration no longer works", u.Name)
	return c.writeWGConfig(ctx, api, f, s, saved[0], private)
}

func wgUserDelete(ctx context.Context, c *command) error {
	fs := c.flags("NAME [--server NAME]")
	server := fs.String("server", "", "the WireGuard server, when there are several")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := pickWGServer(ctx, api, *server)
	if err != nil {
		return err
	}
	users, err := api.ListWireGuardUsers(ctx, s.ID)
	if err != nil {
		return err
	}
	u, err := findWGUser(users, args[0])
	if err != nil {
		return err
	}
	if !c.dryRun {
		if err := api.DeleteWireGuardUsers(ctx, s.ID, []string{u.ID}); err != nil {
			return err
		}
	}
	c.out("%s WireGuard user %s from %q", c.verb("deleted", "delete"), u.Name, s.Name)
	return nil
}
