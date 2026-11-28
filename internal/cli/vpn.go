package cli

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"os"
	"sort"
	"strings"

	"github.com/liketed/dreamrouter-go/appleprofile"
	"github.com/liketed/dreamrouter-go/check"
	"github.com/liketed/dreamrouter-go/unifi"
)

// newSecret returns n random characters that are easy to read and type:
// letters and digits without 0/O/1/l/I.
func newSecret(n int) string {
	const alphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	var b strings.Builder
	for i := 0; i < n; i++ {
		k, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(err)
		}
		b.WriteByte(alphabet[k.Int64()])
	}
	return b.String()
}

// readOrNewSecret reads a secret from --FLAG-file or --FLAG-stdin, or, with
// neither, makes a random one of n characters (generated reports which).
func (c *command) readOrNewSecret(flag, file string, fromStdin bool, n int) (secret string, generated bool, err error) {
	if file == "" && !fromStdin {
		return newSecret(n), true, nil
	}
	s, err := c.readNewSecretFlag(flag, flag, file, fromStdin)
	return s, false, err
}

func l2tpServer(ctx context.Context, api *unifi.Client) (unifi.VPNServer, error) {
	servers, err := api.ListVPNServers(ctx)
	if err != nil {
		return unifi.VPNServer{}, err
	}
	for _, s := range servers {
		if s.VPNType == unifi.VPNTypeL2TP {
			return s, nil
		}
	}
	return unifi.VPNServer{}, fmt.Errorf(`the router has no L2TP server; create one with "drctl vpn l2tp create --subnet 192.168.3.1/24"`)
}

// warnWAN warns when iface has no address (the server won't start) or
// doesn't carry the router's traffic.
func (c *command) warnWAN(ctx context.Context, api *unifi.Client, iface string) {
	st, err := api.WANStatusOf(ctx, iface)
	if err != nil {
		return
	}
	switch {
	case !st.Up:
		other := map[string]string{"wan": "wan2", "wan2": "wan"}[iface]
		hint := ""
		if o, err := api.WANStatusOf(ctx, other); err == nil && o.Up {
			hint = fmt.Sprintf("; %s is up (%s): use --interface %s", other, o.IP, other)
		}
		c.warn("internet connection %s has no address, so the VPN server won't start until it has one%s", iface, hint)
	case !st.Active:
		c.warn("internet connection %s (%s) is up but doesn't carry the router's traffic now; clients must connect to %s", iface, st.IP, st.IP)
	}
}

// ensureRADIUS turns the router's RADIUS server on, which VPN servers need
// for local users, with a random shared secret if it has none.
func (c *command) ensureRADIUS(ctx context.Context, api *unifi.Client) error {
	rs, err := api.GetRADIUSServer(ctx)
	if err != nil {
		return err
	}
	if rs.Enabled {
		return nil
	}
	rs.Enabled = true
	if rs.Secret == "" {
		rs.Secret = newSecret(32)
	}
	if !c.dryRun {
		if err := api.SetRADIUSServer(ctx, rs); err != nil {
			return err
		}
	}
	c.out("%s the router's RADIUS server (VPN users need it; it is not reachable from the internet)", c.verb("turned on", "turn on"))
	return nil
}

func vpnRADIUS(ctx context.Context, c *command) error {
	fs := c.flags("show|on|off [--secret-file FILE | --secret-stdin]")
	secretFile := fs.String("secret-file", "", "with on: read the shared secret from this file (default: keep it, or make one)")
	secretStdin := fs.Bool("secret-stdin", false, "with on: read the shared secret from the first line of standard input")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	action := args[0]
	if action != "show" && action != "on" && action != "off" {
		return usagef("drctl vpn radius takes show, on or off")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	rs, err := api.GetRADIUSServer(ctx)
	if err != nil {
		return err
	}
	switch action {
	case "show":
		state := "off"
		if rs.Enabled {
			state = "on"
		}
		c.out("RADIUS server: %s (ports %d/%d)", state, rs.AuthPort, rs.AcctPort)
		return nil
	case "off":
		servers, err := api.ListVPNServers(ctx)
		if err != nil {
			return err
		}
		for _, s := range servers {
			switch s.VPNType {
			case unifi.VPNTypeL2TP:
				return fmt.Errorf("the L2TP server %q uses the RADIUS server for its users; delete it first (drctl vpn l2tp delete)", s.Name)
			case unifi.VPNTypeOpenVPN:
				return fmt.Errorf("the OpenVPN server %q uses the RADIUS server for its users; delete it first (drctl vpn openvpn delete)", s.Name)
			}
		}
		if !rs.Enabled {
			c.out("the RADIUS server is already off")
			return nil
		}
		rs.Enabled = false
	case "on":
		if *secretFile != "" || *secretStdin {
			if rs.Secret, err = c.readNewSecretFlag("RADIUS shared secret", "secret", *secretFile, *secretStdin); err != nil {
				return err
			}
		} else if rs.Secret == "" {
			rs.Secret = newSecret(32)
		}
		if err := check.RADIUSSecret(rs.Secret); err != nil {
			return err
		}
		rs.Enabled = true
	}
	if !c.dryRun {
		if err := api.SetRADIUSServer(ctx, rs); err != nil {
			return err
		}
	}
	c.out("%s the RADIUS server", c.verb("turned "+action, "turn "+action))
	return nil
}

func l2tpShow(ctx context.Context, c *command) error {
	fs := c.flags("[--show-key]")
	showKey := fs.Bool("show-key", false, "also show the pre-shared key")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := l2tpServer(ctx, api)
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
	c.out("connection:  %s", s.L2TPInterface)
	c.out("subnet:      %s (clients get %s-%s)", s.Subnet, s.DHCPStart, s.DHCPStop)
	c.out("DNS:         %s", dns)
	if *showKey {
		c.out("shared key:  %s", s.PreSharedKey)
	}
	if s.Enabled {
		c.warnWAN(ctx, api, s.L2TPInterface)
	}
	return nil
}

func l2tpCreate(ctx context.Context, c *command) error {
	fs := c.flags("--subnet ADDR/PREFIX [--name NAME] [--interface wan] [--dns IP[,IP]] [--key-file FILE | --key-stdin] [--disabled] [--legacy-ciphers] [--require-mschapv2]")
	subnet := fs.String("subnet", "", "the router's address on the VPN clients' network, e.g. 192.168.3.1/24 (a private range no network uses)")
	name := fs.String("name", "L2TP VPN", "name shown in the web UI")
	iface := fs.String("interface", "wan", "internet connection clients connect to: wan, wan2, …")
	dns := fs.String("dns", "", "DNS servers for clients, at most two (default: the router)")
	keyFile := fs.String("key-file", "", "read the IPsec pre-shared key from this file (default: make a random one)")
	keyStdin := fs.Bool("key-stdin", false, "read the pre-shared key from the first line of standard input")
	disabled := fs.Bool("disabled", false, "create the server switched off (no ports opened)")
	legacy := fs.Bool("legacy-ciphers", false, "also allow weak ciphers, for old clients")
	mschap := fs.Bool("require-mschapv2", false, "accept only MS-CHAPv2 authentication")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	if *subnet == "" {
		return usagef("an L2TP server needs --subnet, e.g. --subnet 192.168.3.1/24")
	}
	key, generated, err := c.readOrNewSecret("key", *keyFile, *keyStdin, 32)
	if err != nil {
		return err
	}
	spec := unifi.L2TPServerSpec{Name: *name, Enabled: !*disabled, Subnet: *subnet, PreSharedKey: key, Interface: *iface,
		DNS: splitList(*dns), AllowWeakCiphers: *legacy, RequireMSCHAPv2: *mschap}
	api, err := c.connect()
	if err != nil {
		return err
	}
	networks, err := api.ListNetworks(ctx)
	if err != nil {
		return err
	}
	servers, err := api.ListVPNServers(ctx)
	if err != nil {
		return err
	}
	if err := check.L2TPServer(&spec, "", networks, servers); err != nil {
		return err
	}
	if err := c.ensureRADIUS(ctx, api); err != nil {
		return err
	}
	if !c.dryRun {
		if _, err := api.CreateL2TPServer(ctx, spec); err != nil {
			return err
		}
	}
	state := ""
	if *disabled {
		state = " (disabled)"
	}
	c.out("%s L2TP server %q on %s for clients in %s%s", c.verb("created", "create"), spec.Name, spec.Interface, spec.Subnet, state)
	if generated && !c.dryRun {
		c.out("pre-shared key: %s", key)
		c.out("(every user needs it; drctl vpn l2tp show --show-key shows it again)")
	}
	if !*disabled {
		c.out("the router now accepts IPsec (UDP 500 and 4500) from the internet on %s", spec.Interface)
		c.warnWAN(ctx, api, spec.Interface)
	}
	return nil
}

func l2tpEnable(ctx context.Context, c *command) error  { return c.setL2TPEnabled(ctx, true) }
func l2tpDisable(ctx context.Context, c *command) error { return c.setL2TPEnabled(ctx, false) }

func (c *command) setL2TPEnabled(ctx context.Context, enable bool) error {
	c.flags("")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := l2tpServer(ctx, api)
	if err != nil {
		return err
	}
	word := map[bool][2]string{true: {"enabled", "enable"}, false: {"disabled", "disable"}}[enable]
	if s.Enabled == enable {
		c.out("L2TP server %q is already %s", s.Name, word[0])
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
	c.out("%s L2TP server %q", c.verb(word[0], word[1]), s.Name)
	if enable {
		c.warnWAN(ctx, api, s.L2TPInterface)
	}
	return nil
}

func l2tpKey(ctx context.Context, c *command) error {
	fs := c.flags("[--key-file FILE | --key-stdin]")
	keyFile := fs.String("key-file", "", "read the new pre-shared key from this file (default: make a random one)")
	keyStdin := fs.Bool("key-stdin", false, "read the new pre-shared key from the first line of standard input")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	key, generated, err := c.readOrNewSecret("key", *keyFile, *keyStdin, 32)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := l2tpServer(ctx, api)
	if err != nil {
		return err
	}
	networks, err := api.ListNetworks(ctx)
	if err != nil {
		return err
	}
	servers, err := api.ListVPNServers(ctx)
	if err != nil {
		return err
	}
	spec := unifi.L2TPServerSpec{Name: s.Name, Subnet: s.Subnet, PreSharedKey: key, Interface: s.L2TPInterface, DNS: s.DNS()}
	if err := check.L2TPServer(&spec, s.ID, networks, servers); err != nil {
		return err
	}
	if !c.dryRun {
		if _, err := api.UpdateVPNServer(ctx, s.ID, map[string]any{"x_ipsec_pre_shared_key": key}); err != nil {
			return err
		}
	}
	c.out("%s the pre-shared key of L2TP server %q; every client needs the new one", c.verb("changed", "change"), s.Name)
	if generated && !c.dryRun {
		c.out("pre-shared key: %s", key)
	}
	return nil
}

func l2tpInterface(ctx context.Context, c *command) error {
	c.flags("wan|wan2|…")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := l2tpServer(ctx, api)
	if err != nil {
		return err
	}
	networks, err := api.ListNetworks(ctx)
	if err != nil {
		return err
	}
	servers, err := api.ListVPNServers(ctx)
	if err != nil {
		return err
	}
	spec := unifi.L2TPServerSpec{Name: s.Name, Subnet: s.Subnet, PreSharedKey: s.PreSharedKey, Interface: args[0], DNS: s.DNS()}
	if err := check.L2TPServer(&spec, s.ID, networks, servers); err != nil {
		return err
	}
	if spec.Interface == s.L2TPInterface {
		c.out("L2TP server %q is already on %s", s.Name, s.L2TPInterface)
		return nil
	}
	if !c.dryRun {
		if _, err := api.UpdateVPNServer(ctx, s.ID, map[string]any{"l2tp_interface": spec.Interface}); err != nil {
			return err
		}
	}
	c.out("%s L2TP server %q to %s", c.verb("moved", "move"), s.Name, spec.Interface)
	c.warnWAN(ctx, api, spec.Interface)
	return nil
}

func l2tpDelete(ctx context.Context, c *command) error {
	c.flags("")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := l2tpServer(ctx, api)
	if err != nil {
		return err
	}
	if !c.dryRun {
		if err := api.DeleteVPNServer(ctx, s.ID); err != nil {
			return err
		}
	}
	c.out("%s L2TP server %q (its users are kept; drctl vpn radius off turns the RADIUS server off)", c.verb("deleted", "delete"), s.Name)
	return nil
}

func vpnUsers(ctx context.Context, api *unifi.Client) (vpn, all []unifi.RADIUSUser, err error) {
	all, err = api.ListRADIUSUsers(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, u := range all {
		if u.IsVPNUser() {
			vpn = append(vpn, u)
		}
	}
	sort.Slice(vpn, func(i, j int) bool { return strings.ToLower(vpn[i].Name) < strings.ToLower(vpn[j].Name) })
	return vpn, all, nil
}

func findVPNUser(users []unifi.RADIUSUser, name string) (unifi.RADIUSUser, error) {
	var names []string
	for _, u := range users {
		if strings.EqualFold(u.Name, name) {
			return u, nil
		}
		names = append(names, u.Name)
	}
	if len(names) == 0 {
		return unifi.RADIUSUser{}, fmt.Errorf("no VPN user %q (there are none)", name)
	}
	return unifi.RADIUSUser{}, fmt.Errorf("no VPN user %q (users: %s)", name, strings.Join(names, ", "))
}

func vpnUserList(ctx context.Context, c *command) error {
	fs := c.flags("[--format table|csv|json]")
	format := fs.String("format", "table", "output format: table, csv or json")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	users, _, err := vpnUsers(ctx, api)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, u := range users {
		rows = append(rows, []string{u.Name})
	}
	return output(c.env.Stdout, *format, []string{"name"}, rows)
}

func vpnUserAdd(ctx context.Context, c *command) error {
	fs := c.flags("NAME [--password-file FILE | --password-stdin | --generate]")
	pwFile := fs.String("password-file", "", "read the password from this file")
	pwStdin := fs.Bool("password-stdin", false, "read the password from the first line of standard input")
	generate := fs.Bool("generate", false, "make a random password and show it")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	var pw string
	if *generate {
		pw = newSecret(20)
	} else if pw, err = c.readNewSecret("VPN password for "+args[0], *pwFile, *pwStdin); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	_, all, err := vpnUsers(ctx, api)
	if err != nil {
		return err
	}
	u := unifi.NewL2TPUser(args[0], pw)
	if err := check.RADIUSUser(&u, all); err != nil {
		return err
	}
	if !c.dryRun {
		if _, err := api.CreateRADIUSUsers(ctx, []unifi.RADIUSUser{u}); err != nil {
			return err
		}
	}
	c.out("%s VPN user %s", c.verb("added", "add"), u.Name)
	if *generate && !c.dryRun {
		c.out("password: %s", pw)
	}
	return nil
}

func vpnUserPassword(ctx context.Context, c *command) error {
	fs := c.flags("NAME [--password-file FILE | --password-stdin | --generate]")
	pwFile := fs.String("password-file", "", "read the new password from this file")
	pwStdin := fs.Bool("password-stdin", false, "read the new password from the first line of standard input")
	generate := fs.Bool("generate", false, "make a random password and show it")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	users, all, err := vpnUsers(ctx, api)
	if err != nil {
		return err
	}
	u, err := findVPNUser(users, args[0])
	if err != nil {
		return err
	}
	if *generate {
		u.Password = newSecret(20)
	} else if u.Password, err = c.readNewSecret("VPN password for "+u.Name, *pwFile, *pwStdin); err != nil {
		return err
	}
	if err := check.RADIUSUser(&u, all); err != nil {
		return err
	}
	if !c.dryRun {
		if _, err := api.UpdateRADIUSUsers(ctx, []unifi.RADIUSUser{u}); err != nil {
			return err
		}
	}
	c.out("%s the password of VPN user %s", c.verb("changed", "change"), u.Name)
	if *generate && !c.dryRun {
		c.out("password: %s", u.Password)
	}
	return nil
}

func vpnUserDelete(ctx context.Context, c *command) error {
	c.flags("NAME")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	users, _, err := vpnUsers(ctx, api)
	if err != nil {
		return err
	}
	u, err := findVPNUser(users, args[0])
	if err != nil {
		return err
	}
	if !c.dryRun {
		if err := api.DeleteRADIUSUsers(ctx, []string{u.ID}); err != nil {
			return err
		}
	}
	c.out("%s VPN user %s", c.verb("deleted", "delete"), u.Name)
	return nil
}

func vpnProfile(ctx context.Context, c *command) error {
	fs := c.flags("USER --server HOST --out FILE [--name NAME] [--split-tunnel]")
	server := fs.String("server", "", "address clients connect to, e.g. home.duckdns.org (a dynamic DNS name if the address changes)")
	out := fs.String("out", "", `file to write, e.g. anne.mobileconfig ("-" for standard output)`)
	name := fs.String("name", "Home VPN", "name of the VPN on the device")
	split := fs.Bool("split-tunnel", false, "send only the VPN subnet through the VPN, not all traffic")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	if *server == "" || *out == "" {
		return usagef("a profile needs --server (e.g. home.duckdns.org) and --out FILE")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	s, err := l2tpServer(ctx, api)
	if err != nil {
		return err
	}
	users, _, err := vpnUsers(ctx, api)
	if err != nil {
		return err
	}
	u, err := findVPNUser(users, args[0])
	if err != nil {
		return err
	}
	b, err := appleprofile.L2TP{Name: *name, Server: *server, Account: u.Name, Password: u.Password,
		SharedSecret: s.PreSharedKey, SendAllTraffic: !*split}.Profile()
	if err != nil {
		return err
	}
	if *out == "-" {
		_, err := c.env.Stdout.Write(b)
		return err
	}
	if err := os.WriteFile(*out, b, 0o600); err != nil {
		return err
	}
	c.out("wrote %s for %s: it holds the password and pre-shared key, so send it privately and delete it after installing", *out, u.Name)
	if !s.Enabled {
		c.warn("the L2TP server is disabled: drctl vpn l2tp enable")
	}
	return nil
}
