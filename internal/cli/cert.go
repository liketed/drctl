package cli

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/liketed/dreamrouter-go/check"
	"github.com/liketed/dreamrouter-go/unifi"
)

// Certificates for the router's web interface and API (UniFi OS: Settings →
// Control Plane → Console → Certificates). Uploading stores one; activating
// makes the router serve it instead of its own self-signed unifi.local
// certificate. Activating reloads the router's web server without a restart.

func certList(ctx context.Context, c *command) error {
	fs := c.flags("[--format table|csv|json]")
	format := fs.String("format", "table", "output format: table, csv or json")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	list, err := api.ListCertificates(ctx)
	if err != nil {
		return err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	var rows [][]string
	active := false
	for _, cert := range list {
		state := ""
		if cert.Active {
			state, active = "active", true
		}
		rows = append(rows, []string{cert.Name, state, strings.Join(cert.DNSNames(), ", "), cert.Issuer["CN"],
			cert.ValidTo.Local().Format("2006-01-02"), expiresIn(cert.ValidTo), cert.Source})
	}
	if err := output(c.env.Stdout, *format, []string{"name", "state", "names", "issuer", "valid to", "expires", "source"}, rows); err != nil {
		return err
	}
	if !active && *format == "table" {
		c.out("none active: the router serves its own self-signed certificate")
	}
	return nil
}

func expiresIn(t time.Time) string {
	d := time.Until(t)
	switch {
	case d < 0:
		return "expired"
	case d < 48*time.Hour:
		return fmt.Sprintf("in %dh", int(d.Hours()))
	default:
		return fmt.Sprintf("in %d days", int(d.Hours()/24))
	}
}

func certAdd(ctx context.Context, c *command) error {
	fs := c.flags("NAME --cert FILE --key FILE [--activate]")
	certFile := fs.String("cert", "", "the certificate, PEM (may be followed by intermediate certificates)")
	keyFile := fs.String("key", "", "its private key, PEM, without a passphrase")
	activate := fs.Bool("activate", false, "also make it the certificate the router serves")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	if *certFile == "" || *keyFile == "" {
		return usagef("a certificate needs --cert FILE and --key FILE")
	}
	certPEM, err := os.ReadFile(*certFile)
	if err != nil {
		return err
	}
	keyPEM, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	host, _ := c.target()
	warnings, err := check.Certificate(string(certPEM), string(keyPEM), check.HostOnly(host))
	if err != nil {
		return fmt.Errorf("%s: %w", *certFile, err)
	}
	for _, w := range warnings {
		c.warn("%s", w)
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	name := args[0]
	if c.dryRun {
		list, err := api.ListCertificates(ctx)
		if err != nil {
			return err
		}
		for _, cert := range list {
			if cert.Name == name {
				return fmt.Errorf("the router already has a certificate named %q", name)
			}
		}
	} else {
		cert, err := api.UploadCertificate(ctx, name, string(certPEM), string(keyPEM))
		if err != nil {
			return err
		}
		if *activate {
			if err := api.SetCertificateActive(ctx, cert.ID, true); err != nil {
				return fmt.Errorf("uploaded %q, but activating it failed: %w", name, err)
			}
		}
	}
	c.out("%s certificate %q", c.verb("uploaded", "upload"), name)
	if *activate {
		c.out("%s it: the router's web interface and API now use it (the web server reloads; open pages may need a refresh)", c.verb("activated", "activate"))
	} else {
		c.out("it isn't in use yet: drctl cert activate %s", quoteArg(name))
	}
	return nil
}

func certActivate(ctx context.Context, c *command) error {
	c.flags("NAME")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	cert, err := api.FindCertificate(ctx, args[0])
	if err != nil {
		return err
	}
	if cert.Active {
		c.out("certificate %q is already active", cert.Name)
		return nil
	}
	if !c.dryRun {
		if err := api.SetCertificateActive(ctx, cert.ID, true); err != nil {
			return err
		}
	}
	c.out("%s certificate %q (%s) for the router's web interface and API", c.verb("activated", "activate"), cert.Name, strings.Join(cert.DNSNames(), ", "))
	return nil
}

func certDeactivate(ctx context.Context, c *command) error {
	c.flags("[NAME]")
	args, err := c.parse(0, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	list, err := api.ListCertificates(ctx)
	if err != nil {
		return err
	}
	var active *unifi.Certificate
	for i := range list {
		if list[i].Active {
			active = &list[i]
		}
	}
	if active == nil {
		c.out("no certificate is active; the router already serves its own")
		return nil
	}
	if len(args) == 1 && args[0] != active.Name && args[0] != active.ID {
		return fmt.Errorf("%q isn't the active certificate (%q is)", args[0], active.Name)
	}
	if !c.dryRun {
		if err := api.SetCertificateActive(ctx, active.ID, false); err != nil {
			return err
		}
	}
	c.out("%s certificate %q: the router serves its own self-signed certificate again (the upload is kept)", c.verb("deactivated", "deactivate"), active.Name)
	return nil
}

func certDelete(ctx context.Context, c *command) error {
	c.flags("NAME")
	args, err := c.parse(1, 1)
	if err != nil {
		return err
	}
	api, err := c.connect()
	if err != nil {
		return err
	}
	cert, err := api.FindCertificate(ctx, args[0])
	if err != nil {
		return err
	}
	if !c.dryRun {
		if err := api.DeleteCertificate(ctx, cert.ID); err != nil {
			return err
		}
	}
	c.out("%s certificate %q", c.verb("deleted", "delete"), cert.Name)
	if cert.Active {
		c.out("it was active: the router serves its own self-signed certificate again")
	}
	return nil
}

// quoteArg quotes a name for a shell command line if it needs it.
func quoteArg(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r == '-' || r == '.' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
