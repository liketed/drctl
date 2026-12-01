package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/liketed/dreamrouter-go/unifi"
)

// Login sessions are kept between runs, so scripts that run drctl many
// times don't reach the router's login limit (5 per minute by default).
// Each router, site and user has a file in Env.SessionDir, readable only by
// its owner: it is as good as the password until the router ends the
// session. --no-session or DRCTL_SESSION=off keeps none; drctl logout ends
// it.

// sessionFile is where the session for this router, site and user is kept,
// or "" if sessions are off.
func (c *command) sessionFile(host, user string) string {
	if c.env.SessionDir == "" || c.noSession || c.env.Getenv("DRCTL_SESSION") == "off" {
		return ""
	}
	sum := sha256.Sum256([]byte(host + "\x00" + c.site + "\x00" + user))
	return filepath.Join(c.env.SessionDir, "session-"+hex.EncodeToString(sum[:8])+".json")
}

func loadSession(path string) *unifi.Session {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var s unifi.Session
	if json.Unmarshal(b, &s) != nil || len(s.Cookies) == 0 {
		return nil
	}
	return &s
}

// saveSession keeps the command's session for the next run.
func (c *command) saveSession() {
	if c.api == nil || c.sessionPath == "" {
		return
	}
	s, ok := c.api.Session()
	if !ok {
		_ = os.Remove(c.sessionPath)
		return
	}
	b, err := json.Marshal(s)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(c.sessionPath), 0o700); err != nil {
		return
	}
	tmp := c.sessionPath + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, c.sessionPath)
	}
}

// sessionEnded explains ErrSessionEnded: the saved session ended and there
// was no password to log in again with. The stale file is removed, so the
// next run asks for the password.
func (c *command) sessionEnded(err error) error {
	if !errors.Is(err, unifi.ErrSessionEnded) {
		return err
	}
	if c.sessionPath != "" {
		_ = os.Remove(c.sessionPath)
	}
	return errors.New("the saved login has ended; run the command again to log in (or set DREAMROUTER_PASSWORD)")
}

// logout ends the saved session on the router and removes it.
func logout(ctx context.Context, c *command) error {
	c.flags("")
	if _, err := c.parse(0, 0); err != nil {
		return err
	}
	host, user := c.target()
	path := c.sessionFile(host, user)
	s := loadSession(path)
	if s == nil {
		c.out("no saved login for %s@%s", user, host)
		return nil
	}
	ca, err := c.caCert()
	if err != nil {
		return err
	}
	insecure, err := c.insecure()
	if err != nil {
		return err
	}
	api, err := c.env.newClient(unifi.Config{Host: host, Site: c.site, Username: user, Session: s, InsecureSkipVerify: insecure, CACertPEM: ca})
	if err == nil {
		err = api.Logout(ctx)
	}
	_ = os.Remove(path)
	if err != nil {
		// The router may have ended it already; the file is gone either way.
		c.warn("the router didn't confirm the logout: %v", err)
	}
	c.out("logged out %s@%s and removed the saved login", user, host)
	return nil
}
