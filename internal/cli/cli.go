// Package cli implements the drctl command line.
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/liketed/dreamrouter-go/unifi"
)

// Version is set at build time with -ldflags "-X github.com/liketed/drctl/internal/cli.Version=1.2.3".
var Version = "dev"

// Env is everything a command touches outside the process, so tests can run
// commands in-process.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
	// ReadPassword prompts for a password; nil means no terminal is available.
	ReadPassword func(prompt string) (string, error)
	// Insecure skips TLS verification (the router's certificate is self-signed).
	Insecure bool
	// SessionDir keeps login sessions between runs; "" keeps none.
	SessionDir string
	// newClient is replaced in tests to shorten login retry waits.
	newClient func(unifi.Config) (*unifi.Client, error)
	// lines reads stdin line by line, shared so a password and a
	// confirmation can both come from it.
	lines *bufio.Reader
}

// readLine reads one line from stdin (without the line ending).
func (e *Env) readLine() (string, error) {
	if e.lines == nil {
		e.lines = bufio.NewReader(e.stdin())
	}
	line, err := e.lines.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// SystemEnv is the environment of a real drctl process.
func SystemEnv() Env {
	env := Env{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv, Insecure: true}
	if dir, err := os.UserCacheDir(); err == nil {
		env.SessionDir = filepath.Join(dir, "drctl")
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		env.ReadPassword = func(prompt string) (string, error) {
			fmt.Fprint(os.Stderr, prompt)
			b, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(os.Stderr)
			return string(b), err
		}
	}
	return env
}

// Exit codes.
const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

// usageError is a mistake in the command line; it exits with code 2.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error { return usageError{fmt.Sprintf(format, args...)} }

const mainUsage = `drctl manages a UniFi Dream Router 7's static DNS records, DHCP reservations, clients, Wi-Fi, internet connections, static routes, dynamic DNS, VPN servers (WireGuard, L2TP and OpenVPN), port forwards, backups and network settings.

Usage:
  drctl dns  list   [--type T] [--name N] [--static] [--format table|csv|json]
  drctl dns  add    NAME VALUE [--type A] [--ttl N] [--priority N] [--weight N] [--port N] [--disabled] [--append]
  drctl dns  delete NAME [--type T] [--value V] [--all]
  drctl dns  import FILE [--delete]

  drctl dhcp list   [--format table|csv|json]
  drctl dhcp add    MAC IP [--name NAME] [--network NET]
  drctl dhcp delete MAC [--forget]
  drctl dhcp import FILE [--delete]

  drctl host list   [--format table|csv|json]
  drctl host add    NAME IP --mac MAC [--network NET] [--device-name NAME]
  drctl host delete NAME [--keep-reservation]

  drctl leases list    [--network NET] [--format table|csv|json]
  drctl leases reserve IP|MAC [--name NAME] [--dns-name NAME]

  drctl clients list    [--offline | --all | --blocked] [--wired | --wifi] [--days N] [--format table|csv|json]
  drctl clients show    MAC|IP|NAME
  drctl clients name    MAC NAME
  drctl clients note    MAC TEXT
  drctl clients block   MAC
  drctl clients unblock MAC
  drctl clients forget  MAC

  drctl portforward list    [--format table|csv|json]
  drctl portforward add     NAME PORT IP[:PORT] [--proto tcp|udp|both] [--from CIDR] [--disabled] [--log]
  drctl portforward delete  NAME
  drctl portforward enable  NAME
  drctl portforward disable NAME

  drctl network list   [--format table|csv|json]
  drctl network show   [NETWORK] [--format table|csv|json]
  drctl network boot   [NETWORK] --server IP --file NAME [--tftp-server HOST | --no-tftp]
  drctl network boot   [NETWORK] --off [--no-tftp]
  drctl network dhcp   [NETWORK] [--dns IP,IP | --dns auto] [--lease 12h | --lease default] [--ntp IP | --ntp off] [--domain NAME]
  drctl network create NAME --vlan N --subnet ROUTER-IP/PREFIX [--dhcp-range START-STOP] [--dns IP,IP]
  drctl network delete NAME
  drctl network ipv6   [NETWORK] [--from wan2] [--prefix-id auto|HEX] [--slaac | --dhcpv6] | --static SUBNET | --off

  drctl wan list      [--format table|csv|json]
  drctl wan show      NAME
  drctl wan set       NAME [--pppoe --username U [--password-file F | --password-stdin] | --dhcp | --static --ip ADDR/PREFIX --gateway IP]
                           [--vlan N | --no-vlan] [--dns IP[,IP] | --dns auto] [--yes]
                           [--ipv6 dhcpv6|slaac|static|off] [--pd-size auto|48-64 | --no-delegation] [--ipv6-dns IP[,IP] | --ipv6-dns auto]
  drctl wan port      NAME PORT [--force] [--yes]
  drctl wan primary   NAME [--yes]
  drctl port list     [--format table|csv|json]

  drctl route list    [--format table|csv|json]
  drctl route add     NETWORK NEXT-HOP [--name NAME] [--distance N] [--disabled]
  drctl route delete  NETWORK|NAME
  drctl route enable  NETWORK|NAME
  drctl route disable NETWORK|NAME

  drctl ddns list     [--format table|csv|json]
  drctl ddns add      SERVICE HOST-NAME [--login L] [--secret-file FILE | --secret-stdin] [--interface wan] [--server S]
  drctl ddns set      HOST-NAME [--new-host-name NAME] [--new-interface wan2] [--login L] [--server S] [--secret-file FILE | --secret-stdin] [--interface wan]
  drctl ddns secret   HOST-NAME [--secret-file FILE | --secret-stdin] [--interface wan]
  drctl ddns delete   HOST-NAME [--interface wan]

  drctl vpn l2tp create   --subnet ADDR/PREFIX [--name NAME] [--interface wan] [--dns IP[,IP]] [--key-file FILE | --key-stdin] [--disabled] [--legacy-ciphers] [--require-mschapv2]
  drctl vpn l2tp show     [--show-key]
  drctl vpn l2tp enable | disable
  drctl vpn l2tp key      [--key-file FILE | --key-stdin]          a new pre-shared key (random by default)
  drctl vpn l2tp interface wan|wan2
  drctl vpn l2tp delete
  drctl vpn user list     [--format table|csv|json]
  drctl vpn user add      NAME [--password-file FILE | --password-stdin | --generate]
  drctl vpn user password NAME [--password-file FILE | --password-stdin | --generate]
  drctl vpn user delete   NAME
  drctl vpn profile       USER --server HOST --out FILE [--name NAME] [--split-tunnel]   a macOS/iOS profile
  drctl vpn radius        show|on|off [--secret-file FILE | --secret-stdin]

  drctl vpn wireguard create  --subnet ADDR/PREFIX [--name NAME] [--port N] [--interface wan] [--dns IP[,IP]] [--disabled]
  drctl vpn wireguard list    [--format table|csv|json]
  drctl vpn wireguard show    [--server NAME]
  drctl vpn wireguard enable | disable | delete  [--server NAME]
  drctl vpn wireguard set     [--server NAME] [--port N] [--interface wan2] [--dns IP[,IP] | --dns router]
  drctl vpn wireguard user list    [--server NAME] [--format table|csv|json]
  drctl vpn wireguard user add     NAME --endpoint HOST [--server NAME] [--ip ADDR] [--out FILE] [--split-tunnel] [--no-preshared-key]
  drctl vpn wireguard user rekey   NAME --endpoint HOST [--server NAME] [--out FILE] [--split-tunnel] [--no-preshared-key]
  drctl vpn wireguard user delete  NAME [--server NAME]

  drctl vpn openvpn create  --subnet ADDR/PREFIX [--name NAME] [--port N] [--protocol udp|tcp] [--interface wan] [--dns IP[,IP]] [--disabled]
  drctl vpn openvpn show | enable | disable | delete
  drctl vpn openvpn set     [--port N] [--protocol udp|tcp] [--interface wan2] [--dns IP[,IP] | --dns router]
  drctl vpn openvpn config  --endpoint HOST [--out FILE] [--split-tunnel]   the clients' .ovpn file (users: drctl vpn user)

  drctl cert list       [--format table|csv|json]          certificates for the router's web interface
  drctl cert add        NAME --cert FILE --key FILE [--activate]
  drctl cert activate   NAME
  drctl cert deactivate [NAME]                              back to the router's own self-signed certificate
  drctl cert delete     NAME

  drctl wifi list     [--format table|csv|json]
  drctl wifi create   NAME --network NET [--password-file FILE | --password-stdin] [--bands 2g,5g,6g] [--hidden] [--disabled]
  drctl wifi password NAME [--password-file FILE | --password-stdin]
  drctl wifi enable   NAME
  drctl wifi disable  NAME
  drctl wifi delete   NAME

  drctl backup list      [--format table|csv|json]
  drctl backup download  [FILE] [--auto NAME | --latest] [--history DAYS] [--force]
  drctl backup schedule  [--daily | --weekly | --monthly | --off] [--at HH:MM] [--history DAYS]
  drctl backup delete    NAME
  drctl backup restore   FILE [--yes] [--no-safety-backup]

  drctl ssh     [--format text|json]          show SSH to the router and to adopted devices
  drctl ssh router  on|off
  drctl ssh devices on|off

  drctl status  [--format text|json]   the router's versions, internet connection, load, clients and firmware

  drctl version       show the version, source commit and commit date
  drctl logout        end the saved login session

Options for every command:
  --host HOST          router address (default $DREAMROUTER_HOST, then 192.168.1.1)
  --user USER          local UniFi OS account (default $DREAMROUTER_USERNAME or $UNIFI_USER, then admin)
  --site SITE          UniFi Network site (default "default")
  --dry-run            show what would change without changing anything
  --login-retry DUR    keep retrying for DUR when the router's login limit is reached (default 2m, 0 to fail at once)
  --no-session         don't reuse or keep the login session (also DRCTL_SESSION=off)

The password is read from $DREAMROUTER_PASSWORD or $UNIFI_PASS, otherwise prompted for.
The login session is kept between runs (readable only by you) and reused until the router
ends it, so drctl seldom logs in; "drctl logout" ends it.

Run "drctl COMMAND SUBCOMMAND --help" for details, e.g. "drctl dhcp add --help".
`

// Run runs drctl with the given arguments (without the program name) and
// returns the exit code.
func Run(ctx context.Context, args []string, env Env) int {
	if env.newClient == nil {
		env.newClient = unifi.New
	}
	err := run(ctx, args, &env)
	var ue usageError
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, flag.ErrHelp):
		return exitOK
	case errors.As(err, &ue):
		fmt.Fprintf(env.Stderr, "drctl: %s\nRun \"drctl --help\" for usage.\n", ue.msg)
		return exitUsage
	default:
		fmt.Fprintf(env.Stderr, "drctl: %s\n", err)
		return exitError
	}
}

func run(ctx context.Context, args []string, env *Env) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(env.Stdout, mainUsage)
		return nil
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Fprintln(env.Stdout, versionString())
		return nil
	}
	if args[0] == "status" || args[0] == "logout" {
		fn := map[string]func(context.Context, *command) error{"status": statusCmd, "logout": logout}[args[0]]
		return runCommand(ctx, fn, &command{env: env, name: args[0], args: args[1:]})
	}
	commands := map[string]map[string]func(context.Context, *command) error{
		"dns":  {"list": dnsList, "add": dnsAdd, "delete": dnsDelete, "import": dnsImport},
		"dhcp": {"list": dhcpList, "add": dhcpAdd, "delete": dhcpDelete, "import": dhcpImport},
		"host": {"list": hostList, "add": hostAdd, "delete": hostDelete},
		"network": {"list": networkList, "show": networkShow, "boot": networkBoot, "dhcp": networkDHCP,
			"create": networkCreate, "delete": networkDelete, "ipv6": networkIPv6},
		"wan":   {"list": wanList, "show": wanShow, "set": wanSet, "port": wanPort, "primary": wanPrimary},
		"port":  {"list": portList},
		"route": {"list": routeList, "add": routeAdd, "delete": routeDelete, "enable": routeEnable, "disable": routeDisable},
		"ddns":  {"list": ddnsList, "add": ddnsAdd, "set": ddnsSet, "secret": ddnsSecret, "delete": ddnsDelete},
		"vpn":   {"radius": vpnRADIUS, "profile": vpnProfile},
		"vpn l2tp": {"show": l2tpShow, "create": l2tpCreate, "enable": l2tpEnable, "disable": l2tpDisable,
			"key": l2tpKey, "interface": l2tpInterface, "delete": l2tpDelete},
		"vpn user": {"list": vpnUserList, "add": vpnUserAdd, "password": vpnUserPassword, "delete": vpnUserDelete},
		"vpn wireguard": {"create": wgCreate, "list": wgList, "show": wgShow, "enable": wgEnable, "disable": wgDisable,
			"set": wgSet, "delete": wgDelete},
		"vpn wireguard user": {"list": wgUserList, "add": wgUserAdd, "rekey": wgUserRekey, "delete": wgUserDelete},
		"vpn openvpn": {"create": ovpnCreate, "show": ovpnShow, "enable": ovpnEnable, "disable": ovpnDisable, "set": ovpnSet,
			"delete": ovpnDelete, "config": ovpnConfig},
		"wifi": {"list": wifiList, "create": wifiCreate, "delete": wifiDelete, "enable": wifiEnable,
			"disable": wifiDisable, "password": wifiPassword},
		"leases": {"list": leasesList, "reserve": leasesReserve},
		"clients": {"list": clientsList, "show": clientsShow, "name": clientsName, "note": clientsNote,
			"block": clientsBlock, "unblock": clientsUnblock, "forget": clientsForget},
		"ssh": {"show": sshShow, "router": sshRouter, "devices": sshDevices},
		"cert": {"list": certList, "add": certAdd, "activate": certActivate, "deactivate": certDeactivate,
			"delete": certDelete},
		"backup": {"list": backupList, "download": backupDownload, "delete": backupDelete,
			"schedule": backupSchedule, "restore": backupRestore},
		"portforward": {"list": portforwardList, "add": portforwardAdd, "delete": portforwardDelete,
			"enable": portforwardEnable, "disable": portforwardDisable},
	}
	if args[0] == "vpn" && len(args) > 2 && args[1] == "wireguard" && args[2] == "user" {
		args = append([]string{"vpn wireguard user"}, args[3:]...)
	} else if args[0] == "vpn" && len(args) > 1 && (args[1] == "l2tp" || args[1] == "user" || args[1] == "wireguard" || args[1] == "openvpn") {
		args = append([]string{"vpn " + args[1]}, args[2:]...) // "drctl vpn l2tp create" is group "vpn l2tp"
	}
	group, ok := commands[args[0]]
	if !ok {
		return usagef("unknown command %q", args[0])
	}
	if args[0] == "ssh" && (len(args) == 1 || len(args[1]) > 0 && args[1][0] == '-') {
		args = append([]string{"ssh", "show"}, args[1:]...) // "drctl ssh" shows both settings
	}
	if len(args) < 2 {
		return usagef("%q needs a subcommand", args[0])
	}
	fn, ok := group[args[1]]
	if !ok {
		return usagef("unknown subcommand %q for %s", args[1], args[0])
	}
	return runCommand(ctx, fn, &command{env: env, name: args[0] + " " + args[1], args: args[2:]})
}

// runCommand runs a command and keeps its login session for the next run.
func runCommand(ctx context.Context, fn func(context.Context, *command) error, c *command) error {
	err := fn(ctx, c)
	c.saveSession()
	return c.sessionEnded(err)
}

// command is one invocation: its flags, positional arguments and connection.
type command struct {
	env  *Env
	name string
	args []string

	fs         *flag.FlagSet
	usage      string
	host, user string
	site       string
	dryRun     bool
	loginRetry time.Duration
	noSession  bool
	caCertFile string

	sessionPath string // where this command's session is kept, "" for none

	api *unifi.Client
}

// flags creates the flag set with the global options added.
func (c *command) flags(usage string) *flag.FlagSet {
	c.usage = usage
	c.fs = flag.NewFlagSet("drctl "+c.name, flag.ContinueOnError)
	c.fs.SetOutput(c.env.Stderr)
	c.fs.Usage = func() {
		fmt.Fprintf(c.env.Stderr, "Usage: drctl %s %s\n\nOptions:\n", c.name, usage)
		c.fs.PrintDefaults()
	}
	c.fs.StringVar(&c.host, "host", "", "router address (default $DREAMROUTER_HOST, then 192.168.1.1)")
	c.fs.StringVar(&c.user, "user", "", "local UniFi OS account (default $DREAMROUTER_USERNAME or $UNIFI_USER, then admin)")
	c.fs.StringVar(&c.site, "site", "default", "UniFi Network site")
	c.fs.BoolVar(&c.dryRun, "dry-run", false, "show what would change without changing anything")
	c.fs.DurationVar(&c.loginRetry, "login-retry", 2*time.Minute, "keep retrying this long when the router's login limit is reached")
	c.fs.BoolVar(&c.noSession, "no-session", false, "don't reuse or keep the login session (also DRCTL_SESSION=off)")
	c.fs.StringVar(&c.caCertFile, "ca-cert", "", "verify the router's certificate against this CA certificate (PEM) instead of skipping the check (default $DREAMROUTER_CA_CERT)")
	return c.fs
}

// parse parses flags, which may appear before, between or after positional
// arguments, and returns the positional arguments.
func (c *command) parse(minArgs, maxArgs int) ([]string, error) {
	var positional []string
	args := c.args
	for {
		if err := c.fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, err
			}
			return nil, usageError{err.Error()}
		}
		if c.fs.NArg() == 0 {
			break
		}
		positional = append(positional, c.fs.Arg(0))
		args = c.fs.Args()[1:]
	}
	if len(positional) < minArgs || len(positional) > maxArgs {
		return nil, usagef("wrong number of arguments; usage: drctl %s %s", c.name, c.usage)
	}
	return positional, nil
}

// target is the router and user to log in to.
func (c *command) target() (host, user string) {
	env := c.env
	return firstNonEmpty(c.host, env.Getenv("DREAMROUTER_HOST"), "192.168.1.1"),
		firstNonEmpty(c.user, env.Getenv("DREAMROUTER_USERNAME"), env.Getenv("UNIFI_USER"), "admin")
}

// connect creates the API client (it logs in on first use).
func (c *command) connect() (*unifi.Client, error) {
	if c.api != nil {
		return c.api, nil
	}
	env := c.env
	host, user := c.target()
	password := firstNonEmpty(env.Getenv("DREAMROUTER_PASSWORD"), env.Getenv("UNIFI_PASS"))
	c.sessionPath = c.sessionFile(host, user)
	session := loadSession(c.sessionPath)
	if password == "" && session == nil {
		if env.ReadPassword == nil {
			return nil, errors.New("no password: set DREAMROUTER_PASSWORD or UNIFI_PASS")
		}
		p, err := env.ReadPassword(fmt.Sprintf("Password for %s@%s: ", user, host))
		if err != nil {
			return nil, fmt.Errorf("reading password: %w", err)
		}
		password = p
	}
	ca, err := c.caCert()
	if err != nil {
		return nil, err
	}
	insecure, err := c.insecure()
	if err != nil {
		return nil, err
	}
	api, err := env.newClient(unifi.Config{
		Host: host, Site: c.site, Username: user, Password: password, Session: session,
		InsecureSkipVerify: insecure, CACertPEM: ca,
		LoginRetryTimeout: c.loginRetry,
		Logf: func(_ context.Context, msg string) {
			fmt.Fprintf(env.Stderr, "drctl: %s\n", msg)
		},
	})
	if err != nil {
		return nil, err
	}
	c.api = api
	return api, nil
}

// caCert reads the CA certificate given with --ca-cert or
// DREAMROUTER_CA_CERT, or returns nil: then the router's certificate isn't
// checked (out of the box it is self-signed).
func (c *command) caCert() ([]byte, error) {
	path := firstNonEmpty(c.caCertFile, c.env.Getenv("DREAMROUTER_CA_CERT"))
	if path == "" {
		return nil, nil
	}
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, rest)
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading the CA certificate: %w", err)
	}
	return b, nil
}

// insecure reports whether to skip checking the router's certificate: yes
// by default (out of the box it is self-signed), no with
// DREAMROUTER_INSECURE=false, which checks it against the system's trusted
// CAs. A CA given with --ca-cert or DREAMROUTER_CA_CERT is used instead
// either way.
func (c *command) insecure() (bool, error) {
	v := strings.TrimSpace(c.env.Getenv("DREAMROUTER_INSECURE"))
	if v == "" {
		return c.env.Insecure, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("DREAMROUTER_INSECURE is %q; use true or false", v)
	}
	return b, nil
}

// out prints a result line; with --dry-run, "created" becomes "would create".
func (c *command) out(format string, args ...any) {
	fmt.Fprintf(c.env.Stdout, format+"\n", args...)
}

func (c *command) warn(format string, args ...any) {
	fmt.Fprintf(c.env.Stderr, "drctl: warning: "+format+"\n", args...)
}

// verb returns the past tense normally and "would <present>" with --dry-run.
func (c *command) verb(past, present string) string {
	if c.dryRun {
		return "would " + present
	}
	return past
}

func (e *Env) stdin() io.Reader {
	if e.Stdin == nil {
		return strings.NewReader("")
	}
	return e.Stdin
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
