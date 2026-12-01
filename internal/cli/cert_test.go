package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liketed/dreamrouter-go/fakerouter"
)

// certFiles writes a test certificate and key and returns their paths.
func certFiles(t *testing.T, notAfter time.Time, names ...string) (string, string) {
	t.Helper()
	crt, key := fakerouter.NewCertificate(notAfter, names...)
	dir := t.TempDir()
	cp, kp := filepath.Join(dir, "c.crt"), filepath.Join(dir, "c.key")
	if os.WriteFile(cp, []byte(crt), 0o644) != nil || os.WriteFile(kp, []byte(key), 0o600) != nil {
		t.Fatal("writing test certificate")
	}
	return cp, kp
}

func TestCert(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	year := time.Now().AddDate(1, 0, 0)
	// The fake router is reached at 127.0.0.1, so a certificate for it
	// draws no warning.
	gw, gwKey := certFiles(t, year, "gw.home.internal", "127.0.0.1")

	r.SetCustomRole(true)
	drctl(t, r, "cert", "list").fails(t, 1, "needs the Owner or a Super Administrator")
	r.SetCustomRole(false)
	drctl(t, r, "cert", "list").ok(t).says(t, "none active: the router serves its own self-signed certificate")
	drctl(t, r, "cert", "add", "gw", "--cert", gw, "--key", gwKey, "--dry-run").ok(t).says(t, `would upload certificate "gw"`)
	if out := drctl(t, r, "cert", "list").ok(t).stdout; strings.Contains(out, "gw.home.internal") {
		t.Fatal("--dry-run uploaded")
	}
	res := drctl(t, r, "cert", "add", "gw", "--cert", gw, "--key", gwKey).ok(t).says(t, `uploaded certificate "gw"`, "drctl cert activate gw")
	if res.stderr != "" {
		t.Fatalf("unexpected warnings: %s", res.stderr)
	}
	if r.ActiveCertificate() != "" {
		t.Fatal("add without --activate activated it")
	}
	drctl(t, r, "cert", "list").ok(t).says(t, "gw.home.internal, 127.0.0.1", "in 36", "uploaded")
	drctl(t, r, "cert", "activate", "gw").ok(t).says(t, `activated certificate "gw" (gw.home.internal, 127.0.0.1)`)
	if r.ActiveCertificate() != "gw" {
		t.Fatal("not active")
	}
	drctl(t, r, "cert", "activate", "gw").ok(t).says(t, `certificate "gw" is already active`)
	drctl(t, r, "cert", "list", "--format", "csv").ok(t).says(t, "gw,active,")

	// Upload and activate in one go; the old one is kept but no longer active.
	other, otherKey := certFiles(t, year, "router.home.internal")
	res = drctl(t, r, "cert", "add", "router", "--cert", other, "--key", otherKey, "--activate").ok(t).says(t, `uploaded certificate "router"`, "activated it")
	if !strings.Contains(res.stderr, "doesn't cover 127.0.0.1") {
		t.Fatalf("no warning about the router's address: %q", res.stderr)
	}
	if r.ActiveCertificate() != "router" {
		t.Fatalf("active = %q", r.ActiveCertificate())
	}
	drctl(t, r, "cert", "deactivate", "gw").fails(t, 1, `"gw" isn't the active certificate ("router" is)`)
	drctl(t, r, "cert", "deactivate").ok(t).says(t, `deactivated certificate "router": the router serves its own self-signed certificate again`)
	drctl(t, r, "cert", "deactivate").ok(t).says(t, "no certificate is active")

	// Refused before anything is sent.
	expired, expiredKey := certFiles(t, time.Now().Add(-time.Minute), "old.home.internal")
	drctl(t, r, "cert", "add", "old", "--cert", expired, "--key", expiredKey).fails(t, 1, "expired")
	drctl(t, r, "cert", "add", "bad", "--cert", gw, "--key", otherKey).fails(t, 1, "not the certificate's key")
	drctl(t, r, "cert", "add", "gw", "--cert", gw).fails(t, 2, "needs --cert FILE and --key FILE")
	// Refused by the router.
	drctl(t, r, "cert", "add", "gw", "--cert", other, "--key", otherKey).fails(t, 1, "USER_CERTIFICATE_DUPLICATE")

	drctl(t, r, "cert", "activate", "gw").ok(t)
	drctl(t, r, "cert", "delete", "gw").ok(t).says(t, `deleted certificate "gw"`, "it was active")
	if r.ActiveCertificate() != "" {
		t.Fatal("deleting the active certificate left it active")
	}
	drctl(t, r, "cert", "delete", "gw").fails(t, 1, `no certificate named "gw"`)
	drctl(t, r, "cert", "delete", "router").ok(t)
}
