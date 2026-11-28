package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/liketed/dreamrouter-go/fakerouter"
)

const testKey = "abcdefghijkmnopqrstuvwxyz234567"

func TestVPNL2TP(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	drctl(t, r, "vpn", "radius", "show").ok(t).says(t, "RADIUS server: off")
	drctl(t, r, "vpn", "l2tp", "show").fails(t, 1, "the router has no L2TP server")

	drctl(t, r, "vpn", "l2tp", "create", "--subnet", "192.168.3.1/24", "--dry-run").ok(t).says(t, "would turn on the router's RADIUS server", "would create L2TP server")
	if r.RADIUSSetting() != nil || len(r.Networks()) != 2 {
		t.Fatal("--dry-run changed the router")
	}
	// A random key, shown once; RADIUS turned on first.
	res := drctl(t, r, "vpn", "l2tp", "create", "--subnet", "192.168.3.1/24", "--name", "Home VPN", "--dns", "1.1.1.1").ok(t).
		says(t, "turned on the router's RADIUS server", `created L2TP server "Home VPN" on wan for clients in 192.168.3.1/24`, "accepts IPsec (UDP 500 and 4500)")
	m := regexp.MustCompile(`pre-shared key: (\S+)`).FindStringSubmatch(res.stdout)
	if m == nil || len(m[1]) != 32 {
		t.Fatalf("no generated key in %q", res.stdout)
	}
	if rs := r.RADIUSSetting(); rs["enabled"] != true || len(rs["x_secret"].(string)) != 32 {
		t.Fatalf("radius: %v", rs)
	}
	var vpn map[string]any
	for _, n := range r.Networks() {
		if n["purpose"] == "remote-user-vpn" {
			vpn = n
		}
	}
	if vpn["vpn_type"] != "l2tp-server" || vpn["x_ipsec_pre_shared_key"] != m[1] || vpn["enabled"] != true || vpn["l2tp_local_wan_ip"] != "any" ||
		vpn["dhcpd_start"] != "192.168.3.2" || vpn["dhcpd_dns_1"] != "1.1.1.1" || vpn["radiusprofile_id"] != fakerouter.RADIUSProfileID {
		t.Fatalf("stored: %v", vpn)
	}
	drctl(t, r, "vpn", "l2tp", "show").ok(t).says(t, "Home VPN (enabled)", "connection:  wan", "192.168.3.2-192.168.3.254", "DNS:         1.1.1.1")
	if s := drctl(t, r, "vpn", "l2tp", "show").stdout; strings.Contains(s, m[1]) {
		t.Fatal("show printed the key without --show-key")
	}
	drctl(t, r, "vpn", "l2tp", "show", "--show-key").ok(t).says(t, "shared key:  "+m[1])

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--subnet", "192.168.4.1/24"}, "allows only one"},
		{[]string{}, "needs --subnet"},
	} {
		code := 1
		if len(tc.args) == 0 {
			code = 2
		}
		drctl(t, r, append([]string{"vpn", "l2tp", "create"}, tc.args...)...).fails(t, code, tc.want)
	}
	drctlIn(t, r, "short\n", "vpn", "l2tp", "key", "--key-stdin").fails(t, 1, "at least 16 characters")
	drctlIn(t, r, testKey+"\n", "vpn", "l2tp", "key", "--key-stdin").ok(t).says(t, "changed the pre-shared key")
	drctl(t, r, "vpn", "l2tp", "disable").ok(t).says(t, `disabled L2TP server "Home VPN"`)
	drctl(t, r, "vpn", "l2tp", "disable").ok(t).says(t, "already disabled")
	drctl(t, r, "vpn", "l2tp", "enable").ok(t).says(t, "enabled L2TP server")

	// The server needs RADIUS: refused while it exists.
	drctl(t, r, "vpn", "radius", "off").fails(t, 1, "uses the RADIUS server for its users")

	// Users and a profile.
	drctlIn(t, r, "correcthorse1\ncorrecthorse1\n", "vpn", "user", "add", "anne", "--password-stdin").ok(t).says(t, "added VPN user anne")
	res = drctl(t, r, "vpn", "user", "add", "bob", "--generate").ok(t).says(t, "added VPN user bob", "password: ")
	drctl(t, r, "vpn", "user", "add", "ANNE", "--generate").fails(t, 1, `named "anne" already exists`)
	drctlIn(t, r, "short\n", "vpn", "user", "add", "carl", "--password-stdin").fails(t, 1, "at least 8 characters")
	drctl(t, r, "vpn", "user", "list").ok(t).says(t, "anne", "bob")
	if u := r.RADIUSUsers(); u[0]["tunnel_type"] != 3.0 || u[0]["tunnel_medium_type"] != 1.0 || u[0]["x_password"] != "correcthorse1" {
		t.Fatalf("stored: %v", u)
	}
	drctl(t, r, "vpn", "user", "password", "anne", "--generate").ok(t).says(t, "changed the password of VPN user anne", "password: ")

	out := filepath.Join(t.TempDir(), "anne.mobileconfig")
	drctl(t, r, "vpn", "profile", "anne", "--server", "home.duckdns.org", "--out", out).ok(t).says(t, "wrote "+out+" for anne", "send it privately")
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(out); st.Mode().Perm() != 0o600 {
		t.Fatalf("profile mode %v", st.Mode())
	}
	for _, want := range []string{"<string>home.duckdns.org</string>", "<string>anne</string>", "<string>L2TP</string>", "<key>OverridePrimary</key><integer>1</integer>"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("profile lacks %s", want)
		}
	}
	drctl(t, r, "vpn", "profile", "nobody", "--server", "home.duckdns.org", "--out", out).fails(t, 1, `no VPN user "nobody" (users: anne, bob)`)
	drctl(t, r, "vpn", "profile", "anne", "--out", out).fails(t, 2, "needs --server")

	drctl(t, r, "vpn", "user", "delete", "bob").ok(t).says(t, "deleted VPN user bob")
	drctl(t, r, "vpn", "l2tp", "delete").ok(t).says(t, `deleted L2TP server "Home VPN"`)
	drctl(t, r, "vpn", "radius", "off").ok(t).says(t, "turned off the RADIUS server")
	if r.RADIUSSetting()["enabled"] != false {
		t.Fatal("RADIUS still on")
	}
}

// The router this was found on: Internet 1 down, Internet 2 carrying the
// traffic. A server on wan doesn't start; drctl says so and which to use.
func TestVPNL2TPOnDownConnection(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	r.AddWAN2()
	r.SetPortLink("eth4", true)
	r.SetPortLink("eth3", false)
	res := drctl(t, r, "vpn", "l2tp", "create", "--subnet", "192.168.3.1/24").ok(t)
	if !strings.Contains(res.stderr, "internet connection wan has no address, so the VPN server won't start until it has one; wan2 is up (198.51.100.9): use --interface wan2") {
		t.Fatalf("no warning: %q", res.stderr)
	}
	res = drctl(t, r, "vpn", "l2tp", "interface", "wan2").ok(t).says(t, `moved L2TP server "L2TP VPN" to wan2`)
	if res.stderr != "" {
		t.Fatalf("warned about a working connection: %q", res.stderr)
	}
	drctl(t, r, "vpn", "l2tp", "interface", "wan2").ok(t).says(t, "already on wan2")
	drctl(t, r, "vpn", "l2tp", "interface", "eth4").fails(t, 1, "must be an internet connection")
}
