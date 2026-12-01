package cli

import (
	"bytes"
	"context"
	"encoding/pem"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liketed/dreamrouter-go/fakerouter"
	"github.com/liketed/dreamrouter-go/unifi"
)

func TestCACert(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	r.Config.ErrorLog = log.New(io.Discard, "", 0)
	dir := t.TempDir()
	routerCA := filepath.Join(dir, "router-ca.crt")
	otherCA := filepath.Join(dir, "other-ca.crt")
	other, _ := fakerouter.NewCertificate(time.Now().AddDate(1, 0, 0), "ca.home.internal")
	if os.WriteFile(routerCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.Certificate().Raw}), 0o644) != nil ||
		os.WriteFile(otherCA, []byte(other), 0o644) != nil {
		t.Fatal("writing CA files")
	}

	drctl(t, r, "dns", "list", "--ca-cert", routerCA).ok(t)
	drctl(t, r, "dns", "list", "--ca-cert", otherCA).fails(t, 1, "isn't signed by the given CA certificate")
	drctl(t, r, "dns", "list", "--ca-cert", filepath.Join(dir, "missing.crt")).fails(t, 1, "reading the CA certificate")

	// DREAMROUTER_CA_CERT does the same; --ca-cert wins over it.
	run := func(args ...string) (int, string) {
		var out, errOut bytes.Buffer
		env := Env{Stdout: &out, Stderr: &errOut, Insecure: true,
			Getenv: func(k string) string {
				return map[string]string{"DREAMROUTER_HOST": r.Host(), "UNIFI_PASS": fakerouter.Password, "DREAMROUTER_CA_CERT": otherCA}[k]
			},
			newClient: unifi.New,
		}
		return Run(context.Background(), args, env), errOut.String()
	}
	if code, stderr := run("dns", "list"); code != 1 || !strings.Contains(stderr, "isn't signed by the given CA certificate") {
		t.Fatalf("DREAMROUTER_CA_CERT: exit %d, %q", code, stderr)
	}
	if code, stderr := run("dns", "list", "--ca-cert", routerCA); code != 0 {
		t.Fatalf("--ca-cert over DREAMROUTER_CA_CERT: exit %d, %q", code, stderr)
	}
}

func TestInsecureEnv(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	r.Config.ErrorLog = log.New(io.Discard, "", 0)
	run := func(env map[string]string, args ...string) (int, string) {
		var out, errOut bytes.Buffer
		env["DREAMROUTER_HOST"], env["UNIFI_PASS"] = r.Host(), fakerouter.Password
		e := Env{Stdout: &out, Stderr: &errOut, Insecure: true, Getenv: func(k string) string { return env[k] }, newClient: unifi.New}
		return Run(context.Background(), args, e), errOut.String()
	}
	// The fake router's certificate is self-signed, as a router's is out of
	// the box: checking it against the system's CAs fails.
	if code, stderr := run(map[string]string{"DREAMROUTER_INSECURE": "false"}, "dns", "list"); code != 1 || !strings.Contains(stderr, "certificate") {
		t.Fatalf("DREAMROUTER_INSECURE=false: exit %d, %q", code, stderr)
	}
	if code, stderr := run(map[string]string{"DREAMROUTER_INSECURE": "true"}, "dns", "list"); code != 0 {
		t.Fatalf("DREAMROUTER_INSECURE=true: exit %d, %q", code, stderr)
	}
	if code, stderr := run(map[string]string{"DREAMROUTER_INSECURE": "maybe"}, "dns", "list"); code != 1 || !strings.Contains(stderr, `DREAMROUTER_INSECURE is "maybe"; use true or false`) {
		t.Fatalf("DREAMROUTER_INSECURE=maybe: exit %d, %q", code, stderr)
	}
	// A CA file is used either way.
	ca := filepath.Join(t.TempDir(), "ca.crt")
	if os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.Certificate().Raw}), 0o644) != nil {
		t.Fatal("writing CA")
	}
	if code, stderr := run(map[string]string{"DREAMROUTER_INSECURE": "false", "DREAMROUTER_CA_CERT": ca}, "dns", "list"); code != 0 {
		t.Fatalf("with a CA: exit %d, %q", code, stderr)
	}
}
