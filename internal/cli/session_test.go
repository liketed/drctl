package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liketed/dreamrouter-go/fakerouter"
	"github.com/liketed/dreamrouter-go/unifi"
)

// drctlSession runs drctl with sessions kept in dir, and extra environment.
func drctlSession(t *testing.T, r *fakerouter.Router, dir string, vars map[string]string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	env := Env{
		Stdout: &out, Stderr: &errOut, Insecure: true, SessionDir: dir,
		Getenv: func(k string) string {
			if v, ok := vars[k]; ok {
				return v
			}
			switch k {
			case "DREAMROUTER_HOST":
				return r.Host()
			case "UNIFI_PASS":
				return fakerouter.Password
			}
			return ""
		},
		newClient: func(cfg unifi.Config) (*unifi.Client, error) {
			cfg.RetryIntervals = []time.Duration{20 * time.Millisecond}
			return unifi.New(cfg)
		},
	}
	code := Run(context.Background(), args, env)
	return result{code, out.String(), errOut.String()}
}

func TestSessionReused(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	dir := t.TempDir()
	for i := 0; i < 4; i++ {
		drctlSession(t, r, dir, nil, "route", "list").ok(t)
	}
	drctlSession(t, r, dir, nil, "route", "add", "192.168.2.0/24", "192.168.1.4").ok(t) // writes too
	if n := r.Logins(); n != 1 {
		t.Fatalf("%d logins for 5 runs, want 1", n)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "session-*.json"))
	if len(files) != 1 {
		t.Fatalf("session files: %v", files)
	}
	if st, _ := os.Stat(files[0]); st.Mode().Perm() != 0o600 {
		t.Fatalf("session file mode %v", st.Mode())
	}

	// Switched off: a login every run, and nothing kept.
	drctlSession(t, r, dir, nil, "route", "list", "--no-session").ok(t)
	drctlSession(t, r, dir, map[string]string{"DRCTL_SESSION": "off"}, "route", "list").ok(t)
	if n := r.Logins(); n != 3 {
		t.Fatalf("logins %d, want 3", n)
	}

	// The router ends the session: drctl logs in again and keeps the new one.
	r.EndSessions()
	drctlSession(t, r, dir, nil, "route", "list").ok(t)
	drctlSession(t, r, dir, nil, "route", "list").ok(t)
	if n := r.Logins(); n != 4 {
		t.Fatalf("logins %d, want 4", n)
	}

	// Another router (here the same one by another name) has its own session.
	other := strings.Replace(r.Host(), "127.0.0.1", "localhost", 1)
	drctlSession(t, r, dir, map[string]string{"DREAMROUTER_HOST": other}, "route", "list").ok(t)
	if files, _ := filepath.Glob(filepath.Join(dir, "session-*.json")); len(files) != 2 {
		t.Fatalf("session files: %v", files)
	}
}

func TestSessionWithoutPassword(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	dir := t.TempDir()
	noPass := map[string]string{"UNIFI_PASS": ""}
	// No password and no session: refused (no terminal to ask on).
	drctlSession(t, r, dir, noPass, "route", "list").fails(t, 1, "no password")
	drctlSession(t, r, dir, nil, "route", "list").ok(t)
	// With a saved session, no password is needed.
	drctlSession(t, r, dir, noPass, "route", "list").ok(t)
	// Ended: a clear message, and the stale file is gone.
	r.EndSessions()
	drctlSession(t, r, dir, noPass, "route", "list").fails(t, 1, "the saved login has ended; run the command again to log in")
	if files, _ := filepath.Glob(filepath.Join(dir, "session-*.json")); len(files) != 0 {
		t.Fatalf("stale session kept: %v", files)
	}
}

func TestLogout(t *testing.T) {
	r := fakerouter.New()
	defer r.Close()
	dir := t.TempDir()
	drctlSession(t, r, dir, nil, "logout").ok(t).says(t, "no saved login for admin@")
	drctlSession(t, r, dir, nil, "route", "list").ok(t)
	before := r.Logins()
	res := drctlSession(t, r, dir, nil, "logout").ok(t).says(t, "logged out admin@", "removed the saved login")
	if res.stderr != "" {
		t.Fatalf("logout warned: %q", res.stderr)
	}
	if files, _ := filepath.Glob(filepath.Join(dir, "session-*.json")); len(files) != 0 {
		t.Fatalf("session kept: %v", files)
	}
	// The router ended it too: the next run logs in.
	drctlSession(t, r, dir, nil, "route", "list").ok(t)
	if r.Logins() != before+1 {
		t.Fatalf("logins %d, want %d", r.Logins(), before+1)
	}
	if !strings.Contains(drctlSession(t, r, dir, nil, "--help").stdout, "drctl logout") {
		t.Fatal("logout not in the help")
	}
}
