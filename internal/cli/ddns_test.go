package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/liketed/dreamrouter-go/fakerouter"
	"github.com/liketed/dreamrouter-go/unifi"
)

const duckToken = "1a2b3c4d-0000-4000-8000-0123456789ab"

func TestDDNS(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	drctl(t, r, "ddns", "list").ok(t)

	drctlIn(t, r, duckToken+"\n", "ddns", "add", "duckdns", "home.duckdns.org", "--secret-stdin", "--dry-run").ok(t).says(t, "would add dynamic DNS home.duckdns.org (duckdns) on wan")
	if len(r.DynamicDNS()) != 0 {
		t.Fatal("--dry-run added the entry")
	}
	drctlIn(t, r, duckToken+"\n", "ddns", "add", "DuckDNS", "home.duckdns.org", "--secret-stdin").ok(t).says(t, "added dynamic DNS home.duckdns.org (duckdns) on wan")
	d := r.DynamicDNS()[0]
	// The router sends DuckDNS the login as the token.
	if d["login"] != duckToken || d["x_password"] != "unused" || d["service"] != "duckdns" || d["interface"] != "wan" || d["server"] != "" {
		t.Fatalf("stored: %v", d)
	}
	secret := writeTemp(t, "cf-api-token\n")
	drctl(t, r, "ddns", "add", "cloudflare", "home.example.com", "--login", "example.com", "--secret-file", secret, "--interface", "wan2").ok(t)
	if d := r.DynamicDNS()[1]; d["login"] != "example.com" || d["x_password"] != "cf-api-token" {
		t.Fatalf("stored: %v", d)
	}
	res := drctl(t, r, "ddns", "list").ok(t).says(t, "wan", "duckdns", "home.duckdns.org", "(token)", "wan2", "cloudflare", "example.com")
	if strings.Contains(res.stdout, duckToken) || strings.Contains(res.stdout, "cf-api-token") {
		t.Fatalf("list shows a secret: %s", res.stdout)
	}

	for _, tc := range []struct {
		in   string
		args []string
		want string
	}{
		{duckToken, []string{"duckdns", "home", "--secret-stdin"}, "write the full name home.duckdns.org"},
		{"nouser", []string{"duckdns", "cabin.duckdns.org", "--secret-stdin"}, "login must be the account token"},
		{duckToken, []string{"duckdns", "HOME.duckdns.org", "--secret-stdin"}, "already exists"},
		{"pw", []string{"noip", "x.ddns.net", "--secret-stdin"}, "needs a username"},
		{"pw", []string{"nope", "x", "--login", "a", "--secret-stdin"}, "isn't one the router offers"},
		{"pw", []string{"custom", "x", "--login", "a", "--secret-stdin"}, "custom service needs a server"},
		{"pw", []string{"noip", "x", "--login", "a", "--interface", "eth4", "--secret-stdin"}, "must be an internet connection"},
	} {
		drctlIn(t, r, tc.in+"\n", append([]string{"ddns", "add"}, tc.args...)...).fails(t, 1, tc.want)
	}
	drctlIn(t, r, duckToken+"\n", "ddns", "add", "duckdns", "cabin.duckdns.org", "--login", "nouser", "--secret-stdin").fails(t, 2, "duckdns takes no --login")
	// No secret and no terminal: refused before anything else is asked.
	drctl(t, r, "ddns", "add", "duckdns", "cabin.duckdns.org").fails(t, 2, "--secret-file FILE or --secret-stdin")
	drctl(t, r, "ddns", "add", "duckdns", "cabin").fails(t, 1, "write the full name cabin.duckdns.org")
	if len(r.DynamicDNS()) != 2 {
		t.Fatalf("invalid entries reached the router: %v", r.DynamicDNS())
	}

	newToken := "ffffffff-0000-4000-8000-0123456789ab"
	drctlIn(t, r, newToken+"\n", "ddns", "secret", "home.duckdns.org", "--secret-stdin").ok(t).says(t, "changed the token for dynamic DNS home.duckdns.org")
	if d := r.DynamicDNS()[0]; d["login"] != newToken || d["x_password"] != "unused" {
		t.Fatalf("stored: %v", d)
	}
	drctl(t, r, "ddns", "delete", "home.example.com").ok(t).says(t, "deleted dynamic DNS home.example.com (cloudflare) on wan2")
	drctl(t, r, "ddns", "delete", "nope.duckdns.org").fails(t, 1, `no dynamic DNS entry "nope.duckdns.org" (entries: home.duckdns.org)`)
}

// An entry made in the web UI the way its field names suggest, with the
// DuckDNS token as the password: list warns, and secret fixes it.
func TestDDNSFixWebUIEntry(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	c, err := unifi.New(unifi.Config{Host: r.Host(), Username: fakerouter.Username, Password: fakerouter.Password, InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CreateDynamicDNS(context.Background(), unifi.DynamicDNS{Service: "duckdns", HostName: "home", Login: "nouser", Password: duckToken}); err != nil {
		t.Fatal(err)
	}
	res := drctl(t, r, "ddns", "list").ok(t)
	if !strings.Contains(res.stderr, "home: for DuckDNS the login must be the account token") {
		t.Fatalf("no warning: %q", res.stderr)
	}
	// The bare name is a problem too, so secret alone can't fix it; set fixes both.
	drctlIn(t, r, duckToken+"\n", "ddns", "secret", "home", "--secret-stdin").fails(t, 1, "write the full name home.duckdns.org")
	drctlIn(t, r, duckToken+"\n", "ddns", "set", "home", "--new-host-name", "home.duckdns.org", "--secret-stdin").ok(t).
		says(t, "host name home → home.duckdns.org", "a new token")
	if d := r.DynamicDNS()[0]; d["host_name"] != "home.duckdns.org" || d["login"] != duckToken || d["x_password"] != "unused" {
		t.Fatalf("stored: %v", d)
	}
	if res := drctl(t, r, "ddns", "list").ok(t); res.stderr != "" {
		t.Fatalf("still warned: %q", res.stderr)
	}
}

func TestDDNSAmbiguous(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	drctlIn(t, r, duckToken+"\n", "ddns", "add", "duckdns", "home.duckdns.org", "--secret-stdin").ok(t)
	drctlIn(t, r, duckToken+"\n", "ddns", "add", "duckdns", "home.duckdns.org", "--interface", "wan2", "--secret-stdin").ok(t)
	drctl(t, r, "ddns", "delete", "home.duckdns.org").fails(t, 2, "has entries on wan (duckdns), wan2 (duckdns); choose one with --interface")
	drctl(t, r, "ddns", "delete", "home.duckdns.org", "--interface", "wan2").ok(t).says(t, "on wan2")
}

func TestDDNSSet(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	drctlIn(t, r, duckToken+"\n", "ddns", "add", "duckdns", "home.duckdns.org", "--secret-stdin").ok(t)
	drctl(t, r, "ddns", "set", "home.duckdns.org", "--new-interface", "wan2", "--dry-run").ok(t).says(t, "would change dynamic DNS home.duckdns.org: interface wan → wan2")
	if r.DynamicDNS()[0]["interface"] != "wan" {
		t.Fatal("--dry-run changed it")
	}
	// Moved to another connection in place: same entry, token kept.
	id := r.DynamicDNS()[0]["_id"]
	drctl(t, r, "ddns", "set", "home.duckdns.org", "--new-interface", "WAN2").ok(t).says(t, "changed dynamic DNS home.duckdns.org: interface wan → wan2")
	if d := r.DynamicDNS()[0]; d["_id"] != id || d["interface"] != "wan2" || d["login"] != duckToken || len(r.DynamicDNS()) != 1 {
		t.Fatalf("stored: %v", r.DynamicDNS())
	}
	drctl(t, r, "ddns", "set", "home.duckdns.org", "--new-host-name", "cabin.duckdns.org").ok(t).says(t, "host name home.duckdns.org → cabin.duckdns.org")
	drctl(t, r, "ddns", "set", "cabin.duckdns.org", "--new-interface", "wan2").ok(t).says(t, "already like that")

	drctl(t, r, "ddns", "set", "cabin.duckdns.org").fails(t, 2, "say what to change")
	drctl(t, r, "ddns", "set", "cabin.duckdns.org", "--login", "nouser").fails(t, 2, "duckdns takes no --login")
	drctl(t, r, "ddns", "set", "cabin.duckdns.org", "--new-host-name", "cabin").fails(t, 1, "write the full name cabin.duckdns.org")
	drctl(t, r, "ddns", "set", "cabin.duckdns.org", "--new-interface", "eth4").fails(t, 1, "must be an internet connection")
	drctl(t, r, "ddns", "set", "nope.duckdns.org", "--new-interface", "wan").fails(t, 1, `no dynamic DNS entry "nope.duckdns.org"`)

	// Cloudflare: the zone (login) can change.
	drctlIn(t, r, "cf-token\n", "ddns", "add", "cloudflare", "home.example.com", "--login", "example.com", "--secret-stdin").ok(t)
	drctl(t, r, "ddns", "set", "home.example.com", "--login", "example.org", "--new-host-name", "home.example.org").ok(t).
		says(t, "host name home.example.com → home.example.org", "login example.com → example.org")
}
