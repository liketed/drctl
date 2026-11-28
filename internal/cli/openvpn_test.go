package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liketed/dreamrouter-go/fakerouter"
)

func TestOpenVPN(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	drctl(t, r, "vpn", "openvpn", "show").fails(t, 1, "the router has no OpenVPN server")
	drctl(t, r, "vpn", "openvpn", "create", "--subnet", "192.168.5.1/24", "--protocol", "sctp").fails(t, 1, "must be UDP or TCP")

	// TCP 443, next to a WireGuard server on UDP: RADIUS turned on first.
	drctl(t, r, "vpn", "wireguard", "create", "--subnet", "192.168.4.1/24").ok(t)
	drctl(t, r, "vpn", "openvpn", "create", "--subnet", "192.168.5.1/24", "--protocol", "tcp", "--port", "443").fails(t, 1, "TCP port 443 is the router's own")
	drctl(t, r, "vpn", "openvpn", "create", "--subnet", "192.168.5.1/24", "--protocol", "tcp", "--port", "1194").ok(t).
		says(t, "turned on the router's RADIUS server", `created OpenVPN server "OpenVPN" on wan, tcp port 1194, for clients in 192.168.5.1/24`, "accepts OpenVPN (tcp 1194)")
	var n map[string]any
	for _, x := range r.Networks() {
		if x["vpn_type"] == "openvpn-server" {
			n = x
		}
	}
	if n["vpn_protocol"] != "TCP" || n["local_port"] != 1194.0 || n["openvpn_compression_disabled"] != true || n["openvpn_local_wan_ip"] != "any" {
		t.Fatalf("stored: %v", n)
	}
	drctl(t, r, "vpn", "openvpn", "create", "--subnet", "192.168.6.1/24", "--port", "1195", "--name", "Other").fails(t, 1, "allows only one")
	drctl(t, r, "vpn", "openvpn", "show").ok(t).says(t, "OpenVPN (enabled)", "wan, tcp port 1194", "192.168.5.2-192.168.5.254")

	// The clients' file, pointed at the dynamic DNS name; users are VPN users.
	out := filepath.Join(t.TempDir(), "home.ovpn")
	drctl(t, r, "vpn", "openvpn", "config", "--endpoint", "home.duckdns.org", "--out", out).ok(t).says(t, "wrote "+out, "VPN user name and password")
	b, _ := os.ReadFile(out)
	if !strings.Contains(string(b), "remote home.duckdns.org 1194\n") || !strings.Contains(string(b), "proto tcp") || !strings.Contains(string(b), "BEGIN CERTIFICATE") || strings.Contains(string(b), "203.0.113.7") {
		t.Fatalf("file:\n%s", b)
	}
	if st, _ := os.Stat(out); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	if !strings.Contains(string(b), "redirect-gateway def1") {
		t.Fatal("not a full tunnel")
	}
	split := drctl(t, r, "vpn", "openvpn", "config", "--endpoint", "home.duckdns.org", "--out", "-", "--split-tunnel").ok(t)
	if strings.Contains(split.stdout, "redirect-gateway") {
		t.Fatal("--split-tunnel still redirects")
	}
	drctl(t, r, "vpn", "openvpn", "config").fails(t, 2, "needs --endpoint")
	drctl(t, r, "vpn", "user", "add", "anne", "--generate").ok(t)

	drctl(t, r, "vpn", "openvpn", "set", "--protocol", "udp", "--port", "1195").ok(t).says(t, "udp port 1195", "every client needs a new file")
	drctl(t, r, "vpn", "openvpn", "set", "--port", "51820").fails(t, 1, `"WireGuard VPN" already uses UDP port 51820 on wan`)
	drctl(t, r, "vpn", "openvpn", "disable").ok(t).says(t, `disabled OpenVPN server "OpenVPN"`)
	drctl(t, r, "vpn", "radius", "off").fails(t, 1, `the OpenVPN server "OpenVPN" uses the RADIUS server`)
	drctl(t, r, "vpn", "openvpn", "delete").ok(t).says(t, `deleted OpenVPN server "OpenVPN"`, "users are kept")
	drctl(t, r, "vpn", "radius", "off").ok(t)
}
