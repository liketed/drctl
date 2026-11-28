package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/liketed/dreamrouter-go/fakerouter"
	"github.com/liketed/dreamrouter-go/unifi"
)

func confValue(t *testing.T, conf, key string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + key + ` = (.+)$`).FindStringSubmatch(conf)
	if m == nil {
		t.Fatalf("no %s in\n%s", key, conf)
	}
	return m[1]
}

func TestWireGuard(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	dir := t.TempDir()
	drctl(t, r, "vpn", "wireguard", "list").ok(t)
	drctl(t, r, "vpn", "wireguard", "user", "list").fails(t, 1, "the router has no WireGuard server")

	// No RADIUS needed; the router's suggested port.
	drctl(t, r, "vpn", "wireguard", "create", "--subnet", "192.168.4.1/24", "--name", "Home WG").ok(t).
		says(t, `created WireGuard server "Home WG" on wan, UDP port 51820, for clients in 192.168.4.1/24`, "accepts WireGuard (UDP 51820)")
	if r.RADIUSSetting() != nil {
		t.Fatal("RADIUS was turned on for WireGuard")
	}
	drctl(t, r, "vpn", "wireguard", "create", "--subnet", "192.168.4.1/24", "--name", "Other", "--port", "51821").fails(t, 1, `overlaps network "Home WG"`)
	drctl(t, r, "vpn", "wireguard", "show").ok(t).says(t, "Home WG (enabled)", "UDP port 51820", "192.168.4.2-192.168.4.254", "public key:  ")

	// A user: keys made here, only the public key sent, a configuration written.
	out := filepath.Join(dir, "anne.conf")
	drctl(t, r, "vpn", "wireguard", "user", "add", "anne", "--endpoint", "home.duckdns.org", "--out", out).ok(t).
		says(t, `added WireGuard user anne (192.168.4.2) to "Home WG"`, "wrote "+out, "qrencode")
	b, _ := os.ReadFile(out)
	conf := string(b)
	if st, _ := os.Stat(out); st.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v", st.Mode())
	}
	stored := r.WireGuardUsers()[0]
	pub, err := unifi.WireGuardPublicKey(confValue(t, conf, "PrivateKey"))
	if err != nil || pub != stored["public_key"] {
		t.Fatalf("the config's private key doesn't match the stored public key: %v", err)
	}
	if _, ok := stored["private_key"]; ok {
		t.Fatal("the private key reached the router")
	}
	var srvPub string
	for _, n := range r.Networks() {
		if n["vpn_type"] == "wireguard-server" {
			srvPub = n["wireguard_public_key"].(string)
		}
	}
	if confValue(t, conf, "PublicKey") != srvPub || confValue(t, conf, "Endpoint") != "home.duckdns.org:51820" ||
		confValue(t, conf, "Address") != "192.168.4.2/32" || confValue(t, conf, "DNS") != "192.168.4.1" ||
		confValue(t, conf, "AllowedIPs") != "0.0.0.0/0" || confValue(t, conf, "PresharedKey") != stored["preshared_key"] {
		t.Fatalf("config:\n%s", conf)
	}

	// A second user gets the next address; split tunnel and no preshared key.
	res := drctl(t, r, "vpn", "wireguard", "user", "add", "bob", "--endpoint", "home.duckdns.org:443", "--out", "-", "--split-tunnel", "--no-preshared-key").ok(t)
	if !strings.Contains(res.stdout, "Address = 192.168.4.3/32") || !strings.Contains(res.stdout, "AllowedIPs = 192.168.1.0/24, 192.168.4.0/24") ||
		!strings.Contains(res.stdout, "Endpoint = home.duckdns.org:443") || strings.Contains(res.stdout, "PresharedKey") {
		t.Fatalf("bob:\n%s", res.stdout)
	}
	drctl(t, r, "vpn", "wireguard", "user", "add", "ANNE", "--endpoint", "home.duckdns.org", "--out", "-").fails(t, 1, `named "anne" already exists`)
	drctl(t, r, "vpn", "wireguard", "user", "add", "carl", "--endpoint", "home.duckdns.org", "--ip", "192.168.4.2", "--out", "-").fails(t, 1, `already the address of "anne"`)
	drctl(t, r, "vpn", "wireguard", "user", "add", "carl", "--out", "-").fails(t, 2, "needs --endpoint")
	drctl(t, r, "vpn", "wireguard", "user", "list").ok(t).says(t, "anne", "192.168.4.2", "bob", "192.168.4.3")

	// Rekey: new keys, the old configuration stops matching.
	old := stored["public_key"]
	drctl(t, r, "vpn", "wireguard", "user", "rekey", "anne", "--endpoint", "home.duckdns.org", "--out", out).ok(t).says(t, "new keys", "old configuration no longer works")
	b, _ = os.ReadFile(out)
	newPub, _ := unifi.WireGuardPublicKey(confValue(t, string(b), "PrivateKey"))
	if r.WireGuardUsers()[0]["public_key"] == old || r.WireGuardUsers()[0]["public_key"] != newPub {
		t.Fatal("rekey didn't change the key")
	}

	drctl(t, r, "vpn", "wireguard", "disable").ok(t).says(t, `disabled WireGuard server "Home WG"`)
	drctl(t, r, "vpn", "wireguard", "set", "--port", "51830", "--dns", "1.1.1.1").ok(t).says(t, "UDP port 51830", "Endpoint needs the new port")
	drctl(t, r, "vpn", "wireguard", "set").fails(t, 2, "say what to change")
	drctl(t, r, "vpn", "wireguard", "list").ok(t).says(t, "Home WG", "disabled", "51830", "2")

	// Two servers: commands need --server.
	drctl(t, r, "vpn", "wireguard", "create", "--subnet", "192.168.5.1/24", "--name", "Second", "--port", "51831").ok(t)
	drctl(t, r, "vpn", "wireguard", "show").fails(t, 2, "several WireGuard servers; choose one with --server (servers: Home WG, Second)")
	drctl(t, r, "vpn", "wireguard", "show", "--server", "second").ok(t).says(t, "Second (enabled)")

	drctl(t, r, "vpn", "wireguard", "user", "delete", "bob", "--server", "Home WG").ok(t).says(t, `deleted WireGuard user bob from "Home WG"`)
	drctl(t, r, "vpn", "wireguard", "delete", "--server", "Home WG").ok(t).says(t, `deleted WireGuard server "Home WG" and its 1 users`)
	if len(r.WireGuardUsers()) != 0 {
		t.Fatalf("users left: %v", r.WireGuardUsers())
	}
}

// The router this was found on: Internet 1 down. drctl says which to use.
func TestWireGuardOnDownConnection(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	r.AddWAN2()
	r.SetPortLink("eth4", true)
	r.SetPortLink("eth3", false)
	res := drctl(t, r, "vpn", "wireguard", "create", "--subnet", "192.168.4.1/24").ok(t)
	if !strings.Contains(res.stderr, "wan2 is up (198.51.100.9): use --interface wan2") {
		t.Fatalf("no warning: %q", res.stderr)
	}
	drctl(t, r, "vpn", "wireguard", "set", "--interface", "wan2").ok(t).says(t, "wan2, UDP port 51820")
}
