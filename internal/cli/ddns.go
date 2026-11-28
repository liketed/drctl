package cli

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/liketed/dreamrouter-go/check"
	"github.com/liketed/dreamrouter-go/unifi"
)

// secretWord names what a dynamic DNS service's secret is.
func secretWord(service string) string {
	switch service {
	case "duckdns":
		return "token"
	case "cloudflare":
		return "API token"
	}
	return "password"
}

// findDDNS finds a dynamic DNS entry by host name, on iface if given.
func findDDNS(list []unifi.DynamicDNS, host, iface string) (unifi.DynamicDNS, error) {
	var found []unifi.DynamicDNS
	var names []string
	for _, d := range list {
		names = append(names, d.HostName)
		if strings.EqualFold(d.HostName, host) && (iface == "" || strings.EqualFold(d.Interface, iface)) {
			found = append(found, d)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) > 1:
		var where []string
		for _, d := range found {
			where = append(where, d.Interface+" ("+d.Service+")")
		}
		return unifi.DynamicDNS{}, usagef("%s has entries on %s; choose one with --interface", host, strings.Join(where, ", "))
	case len(names) == 0:
		return unifi.DynamicDNS{}, fmt.Errorf("no dynamic DNS entry %q (there are none)", host)
	}
	return unifi.DynamicDNS{}, fmt.Errorf("no dynamic DNS entry %q (entries: %s)", host, strings.Join(names, ", "))
}

func ddnsList(ctx context.Context, c *command) error {
	fs := c.flags("[--format table|csv|json]")
	format := fs.String("format", "table", "output format: table, csv or json")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	list, err := api.ListDynamicDNS(ctx)
	if err != nil {
		return err
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Interface != list[j].Interface {
			return list[i].Interface < list[j].Interface
		}
		return list[i].HostName < list[j].HostName
	})
	var rows [][]string
	for _, d := range list {
		login := d.Login
		if unifi.SecretInLogin(d.Service) {
			login = "(" + secretWord(d.Service) + ")" // the login is the secret
		}
		rows = append(rows, []string{d.Interface, d.Service, d.HostName, login, d.Server})
		// Entries made in the web UI can have mistakes it doesn't catch.
		e := d
		if err := check.DynamicDNS(&e, nil); err != nil {
			c.warn("%s: %v", d.HostName, err)
		}
	}
	return output(c.env.Stdout, *format, []string{"interface", "service", "host name", "login", "server"}, rows)
}

func ddnsAdd(ctx context.Context, c *command) error {
	fs := c.flags("SERVICE HOST-NAME [--login L] [--secret-file FILE | --secret-stdin] [--interface wan] [--server S]")
	login := fs.String("login", "", "username; for cloudflare the zone name (DuckDNS has none: its token is the login)")
	secretFile := fs.String("secret-file", "", "read the password or token from this file")
	secretStdin := fs.Bool("secret-stdin", false, "read the password or token from the first line of standard input")
	iface := fs.String("interface", "wan", "internet connection to follow: wan, wan2, …")
	server := fs.String("server", "", `update server, for the "custom" service, e.g. "www.example.com/update?host=%h&ip=%i"`)
	args, err := c.parse(2, 2)
	if err != nil {
		return err
	}
	d := unifi.DynamicDNS{Service: strings.ToLower(args[0]), HostName: args[1], Login: *login, Interface: *iface, Server: *server}
	if unifi.SecretInLogin(d.Service) && d.Login != "" {
		return usagef("%s takes no --login: its %s is the login; give it with --secret-file or --secret-stdin", d.Service, secretWord(d.Service))
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	list, err := api.ListDynamicDNS(ctx)
	if err != nil {
		return err
	}
	// Check what can be checked before asking for the secret.
	probe := d
	probe.SetSecret("x")
	if unifi.SecretInLogin(d.Service) {
		probe.Login = "00000000-0000-0000-0000-000000000000"
	}
	if err := check.DynamicDNS(&probe, list); err != nil {
		return err
	}
	secret, err := c.readNewSecretFlag(d.Service+" "+secretWord(d.Service), "secret", *secretFile, *secretStdin)
	if err != nil {
		return err
	}
	d.SetSecret(secret)
	if err := check.DynamicDNS(&d, list); err != nil {
		return err
	}
	if !c.dryRun {
		if d, err = api.CreateDynamicDNS(ctx, d); err != nil {
			return err
		}
	}
	c.out("%s dynamic DNS %s (%s) on %s", c.verb("added", "add"), d.HostName, d.Service, d.Interface)
	return nil
}

func ddnsSecret(ctx context.Context, c *command) error {
	fs := c.flags("HOST-NAME [--secret-file FILE | --secret-stdin] [--interface wan]")
	secretFile := fs.String("secret-file", "", "read the new password or token from this file")
	secretStdin := fs.Bool("secret-stdin", false, "read the new password or token from the first line of standard input")
	iface := fs.String("interface", "", "the entry's internet connection, when the host name is on several")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	list, err := api.ListDynamicDNS(ctx)
	if err != nil {
		return err
	}
	d, err := findDDNS(list, args[0], *iface)
	if err != nil {
		return err
	}
	secret, err := c.readNewSecretFlag(d.Service+" "+secretWord(d.Service), "secret", *secretFile, *secretStdin)
	if err != nil {
		return err
	}
	d.SetSecret(secret)
	if err := check.DynamicDNS(&d, list); err != nil {
		return err
	}
	if !c.dryRun {
		// Both fields: fixes an entry whose secret was put in the wrong one.
		if _, err := api.UpdateDynamicDNS(ctx, d.ID, map[string]any{"login": d.Login, "x_password": d.Password}); err != nil {
			return err
		}
	}
	c.out("%s the %s for dynamic DNS %s", c.verb("changed", "change"), secretWord(d.Service), d.HostName)
	return nil
}

func ddnsDelete(ctx context.Context, c *command) error {
	fs := c.flags("HOST-NAME [--interface wan]")
	iface := fs.String("interface", "", "the entry's internet connection, when the host name is on several")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	list, err := api.ListDynamicDNS(ctx)
	if err != nil {
		return err
	}
	d, err := findDDNS(list, args[0], *iface)
	if err != nil {
		return err
	}
	if !c.dryRun {
		if err := api.DeleteDynamicDNS(ctx, d.ID); err != nil {
			return err
		}
	}
	c.out("%s dynamic DNS %s (%s) on %s", c.verb("deleted", "delete"), d.HostName, d.Service, d.Interface)
	return nil
}

func ddnsSet(ctx context.Context, c *command) error {
	fs := c.flags("HOST-NAME [--new-host-name NAME] [--new-interface wan2] [--login L] [--server S] [--secret-file FILE | --secret-stdin] [--interface wan]")
	secretFile := fs.String("secret-file", "", "also change the password or token, read from this file")
	secretStdin := fs.Bool("secret-stdin", false, "also change the password or token, read from the first line of standard input")
	newHost := fs.String("new-host-name", "", "change the host name, e.g. to the full DuckDNS name")
	newIface := fs.String("new-interface", "", "move the entry to another internet connection: wan, wan2, …")
	login := fs.String("login", "", "change the login (for cloudflare the zone name; DuckDNS has none)")
	server := fs.String("server", "", `change the update server (the "custom" service)`)
	iface := fs.String("interface", "", "the entry's internet connection, when the host name is on several")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	if *newHost == "" && *newIface == "" && *login == "" && *server == "" && *secretFile == "" && !*secretStdin {
		return usagef("say what to change: --new-host-name, --new-interface, --login, --server or the secret")
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	list, err := api.ListDynamicDNS(ctx)
	if err != nil {
		return err
	}
	old, err := findDDNS(list, args[0], *iface)
	if err != nil {
		return err
	}
	if *login != "" && unifi.SecretInLogin(old.Service) {
		return usagef("%s takes no --login: its %s is the login (drctl ddns secret changes it)", old.Service, secretWord(old.Service))
	}
	d := old
	if *newHost != "" {
		d.HostName = *newHost
	}
	if *newIface != "" {
		d.Interface = *newIface
	}
	if *login != "" {
		d.Login = *login
	}
	if *server != "" {
		d.Server = *server
	}
	newSecret := *secretFile != "" || *secretStdin
	if newSecret {
		secret, err := c.readNewSecretFlag(d.Service+" "+secretWord(d.Service), "secret", *secretFile, *secretStdin)
		if err != nil {
			return err
		}
		d.SetSecret(secret)
	}
	if err := check.DynamicDNS(&d, list); err != nil {
		return err
	}
	var changes []string
	for _, ch := range []struct{ what, from, to string }{
		{"host name", old.HostName, d.HostName}, {"interface", old.Interface, d.Interface},
		{"login", old.Login, d.Login}, {"server", old.Server, d.Server},
	} {
		if ch.from != ch.to {
			if ch.what == "login" && unifi.SecretInLogin(d.Service) {
				continue
			}
			changes = append(changes, fmt.Sprintf("%s %s → %s", ch.what, orNone(ch.from), orNone(ch.to)))
		}
	}
	if newSecret {
		changes = append(changes, "a new "+secretWord(d.Service))
	}
	if len(changes) == 0 {
		c.out("dynamic DNS %s is already like that", old.HostName)
		return nil
	}
	if !c.dryRun {
		fields := map[string]any{"host_name": d.HostName, "interface": d.Interface, "login": d.Login, "server": d.Server}
		if newSecret {
			fields["x_password"] = d.Password
		}
		if _, err := api.UpdateDynamicDNS(ctx, d.ID, fields); err != nil {
			return err
		}
	}
	c.out("%s dynamic DNS %s: %s", c.verb("changed", "change"), old.HostName, strings.Join(changes, ", "))
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
