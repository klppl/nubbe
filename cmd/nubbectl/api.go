package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/logging"
)

type apiOptions struct {
	output         string
	socket         string
	stdout         io.Writer
	stderr         io.Writer
	stdin          io.Reader
	isTTY          func() bool
	readPassword   func() ([]byte, error)
	discoverSocket func() (string, error)
	client         adminapi.Service // optional override for tests
}

func discoverAdminAPISocket(cfg *config.Server) (string, error) {
	for _, listen := range cfg.Listen {
		u, err := url.Parse(listen)
		if err != nil {
			continue
		}
		if u.Scheme != "unix+adminapi" {
			continue
		}
		path := u.Host + u.Path
		if path == "" {
			path = config.DefaultUnixAdminAPIPath
		}
		return path, nil
	}
	return "", fmt.Errorf("no listen unix+adminapi directive found in config")
}

func (o *apiOptions) validateOutput() error {
	switch o.output {
	case "", "text":
		o.output = "text"
		return nil
	case "json":
		return nil
	default:
		return fmt.Errorf("invalid output format %q (expected text or json)", o.output)
	}
}

func (o *apiOptions) getClient() (adminapi.Service, func(), error) {
	if o.client != nil {
		return o.client, func() {}, nil
	}
	sock := o.socket
	if sock == "" {
		if o.discoverSocket == nil {
			return nil, nil, fmt.Errorf("no admin API socket configured")
		}
		var err error
		sock, err = o.discoverSocket()
		if err != nil {
			return nil, nil, err
		}
	}
	c := httpapi.NewClient(sock)
	return c, c.CloseIdleConnections, nil
}

func (o *apiOptions) addCommonFlags(fs *flag.FlagSet) {
	fs.StringVar(&o.output, "o", o.output, "output format: text or json")
	fs.StringVar(&o.socket, "socket", o.socket, "path to unix+adminapi socket")
}

func newSubFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

// parseMixedArgs parses flags that may appear before or after positional
// arguments, and accepts space-separated "true"/"false" after boolean flags
// (e.g. "-enabled false" as well as "-enabled=false").
func parseMixedArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	normalized := normalizeBoolArgs(fs, args)
	var pos []string
	rest := normalized
	for len(rest) > 0 {
		if err := fs.Parse(rest); err != nil {
			return nil, err
		}
		rem := fs.Args()
		if len(rem) == 0 {
			break
		}
		// If fs.Parse stopped at "--", remaining tokens are all positional.
		if stoppedAtDoubleDash(rest, rem) {
			pos = append(pos, rem...)
			break
		}
		pos = append(pos, rem[0])
		rest = rem[1:]
	}
	return pos, nil
}

func stoppedAtDoubleDash(input, rem []string) bool {
	idx := len(input) - len(rem) - 1
	return idx >= 0 && input[idx] == "--"
}

type boolFlagChecker interface {
	IsBoolFlag() bool
}

func isBoolFlag(fs *flag.FlagSet, name string) bool {
	f := fs.Lookup(name)
	if f == nil {
		return false
	}
	bf, ok := f.Value.(boolFlagChecker)
	return ok && bf.IsBoolFlag()
}

func normalizeBoolArgs(fs *flag.FlagSet, args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=") && i+1 < len(args) {
			name := strings.TrimLeft(arg, "-")
			if name != "" && isBoolFlag(fs, name) && (args[i+1] == "true" || args[i+1] == "false") {
				out = append(out, arg+"="+args[i+1])
				i++
				continue
			}
		}
		out = append(out, arg)
	}
	return out
}

type optionalString struct {
	set bool
	val string
}

func (s *optionalString) String() string { return s.val }
func (s *optionalString) Set(v string) error {
	s.val = v
	s.set = true
	return nil
}
func (s *optionalString) ptr() *string {
	if !s.set {
		return nil
	}
	v := s.val
	return &v
}

type optionalBool struct {
	set bool
	val bool
}

func (b *optionalBool) String() string { return strconv.FormatBool(b.val) }
func (b *optionalBool) IsBoolFlag() bool {
	return true
}
func (b *optionalBool) Set(v string) error {
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return err
	}
	b.val = parsed
	b.set = true
	return nil
}
func (b *optionalBool) ptr() *bool {
	if !b.set {
		return nil
	}
	v := b.val
	return &v
}

type optionalInt struct {
	set bool
	val int
}

func (n *optionalInt) String() string { return strconv.Itoa(n.val) }
func (n *optionalInt) Set(v string) error {
	parsed, err := strconv.Atoi(v)
	if err != nil {
		return err
	}
	n.val = parsed
	n.set = true
	return nil
}
func (n *optionalInt) ptr() *int {
	if !n.set {
		return nil
	}
	v := n.val
	return &v
}

type optionalStringSlice struct {
	set  bool
	vals []string
}

func (s *optionalStringSlice) String() string { return strings.Join(s.vals, ",") }
func (s *optionalStringSlice) Set(v string) error {
	s.set = true
	if v == "" {
		// Clearing connect commands with -connect-command ""
		s.vals = []string{}
		return nil
	}
	s.vals = append(s.vals, v)
	return nil
}
func (s *optionalStringSlice) ptr() *[]string {
	if !s.set {
		return nil
	}
	cp := make([]string, len(s.vals))
	copy(cp, s.vals)
	return &cp
}

func runAPI(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api", opts.stderr)
	opts.addCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprint(opts.stderr, usage)
		return fmt.Errorf("missing api subcommand")
	}

	switch rest[0] {
	case "status":
		return runAPIStatus(ctx, opts, rest[1:])
	case "users":
		return runAPIUsers(ctx, opts, rest[1:])
	case "user":
		return runAPIUser(ctx, opts, rest[1:])
	case "networks":
		return runAPINetworks(ctx, opts, rest[1:])
	case "network":
		return runAPINetwork(ctx, opts, rest[1:])
	case "sasl", "cert", "device-cert":
		return runAPINetAuth(ctx, opts, rest[0], rest[1:])
	case "channel":
		return runAPIChannel(ctx, opts, rest[1:])
	case "history":
		return runAPIHistory(ctx, opts, rest[1:])
	case "traffic":
		return runAPITraffic(ctx, opts, rest[1:])
	case "plugin":
		return runAPIPlugin(ctx, opts, rest[1:])
	case "logs":
		return runAPILogs(ctx, opts, rest[1:])
	case "server":
		return runAPIServer(ctx, opts, rest[1:])
	case "help":
		fmt.Fprint(opts.stdout, usage)
		return nil
	default:
		return fmt.Errorf("unknown api subcommand %q", rest[0])
	}
}

func runAPIStatus(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api status", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return fmt.Errorf("usage: nubbectl api status")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	st, err := client.ServerStatus(ctx)
	if err != nil {
		return err
	}
	return formatServerStatus(opts.stdout, opts.output, st)
}

func runAPIUsers(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api users", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return fmt.Errorf("usage: nubbectl api users")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	users, err := client.ListUsers(ctx)
	if err != nil {
		return err
	}
	return formatUsers(opts.stdout, opts.output, users)
}

func runAPIUser(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api user", opts.stderr)
	opts.addCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("usage: nubbectl api user <show|create|update|delete|sessions|revoke-session|uploads|delete-upload|history-usage|reset-totp|app-passwords|create-app-password|revoke-app-password|export-config|import-config> ...")
	}
	switch rest[0] {
	case "export-config", "import-config":
		return runAPIAccountConfig(ctx, opts, rest[0], rest[1:])
	case "app-passwords", "create-app-password", "revoke-app-password":
		return runAPIAppPasswords(ctx, opts, rest[0], rest[1:])
	case "reset-totp":
		return runAPIResetTOTP(ctx, opts, rest[1:])
	case "history-usage":
		return runAPIHistoryUsage(ctx, opts, true, rest[1:])
	case "uploads", "delete-upload":
		return runAPIUploads(ctx, opts, "user "+rest[0], rest[1:])
	case "sessions", "revoke-session":
		return runAPIUserSessions(ctx, opts, rest[0], rest[1:])
	case "show":
		return runAPIUserShow(ctx, opts, rest[1:])
	case "create":
		return runAPIUserCreate(ctx, opts, rest[1:])
	case "update":
		return runAPIUserUpdate(ctx, opts, rest[1:])
	case "delete":
		return runAPIUserDelete(ctx, opts, rest[1:])
	default:
		return fmt.Errorf("unknown user subcommand %q (expected show, create, update, delete, sessions, revoke-session, uploads, delete-upload, history-usage, reset-totp, app-passwords, create-app-password, revoke-app-password, export-config or import-config)", rest[0])
	}
}

func runAPIUserShow(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api user show", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api user show <name>")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	st, err := client.GetUser(ctx, pos[0])
	if err != nil {
		return err
	}
	return formatUserShow(opts.stdout, opts.output, st)
}

type optionalAwayDelay struct {
	set          bool
	val          int
	allowInherit bool
}

func (o *optionalAwayDelay) String() string {
	if !o.set {
		return ""
	}
	return strconv.Itoa(o.val)
}

func (o *optionalAwayDelay) Set(s string) error {
	v, err := adminapi.ParseAwayDelay(s, o.allowInherit)
	if err != nil {
		return err
	}
	o.val = v
	o.set = true
	return nil
}

func (o *optionalAwayDelay) ptr() *int {
	if !o.set {
		return nil
	}
	v := o.val
	return &v
}

type optionalTriStateBool struct {
	set   bool
	val   *bool
	clear bool
}

func (o *optionalTriStateBool) String() string {
	if !o.set {
		return ""
	}
	if o.clear {
		return "inherit"
	}
	if o.val != nil {
		return strconv.FormatBool(*o.val)
	}
	return ""
}

func (o *optionalTriStateBool) Set(s string) error {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "inherit") || strings.EqualFold(s, "default") {
		o.set = true
		o.val = nil
		o.clear = true
		return nil
	}
	b, err := strconv.ParseBool(s)
	if err != nil {
		return fmt.Errorf("invalid value %q (expected true, false or inherit)", s)
	}
	o.set = true
	o.val = &b
	o.clear = false
	return nil
}

func runAPIUserCreate(ctx context.Context, opts *apiOptions, args []string) error {
	var (
		passwordStdin bool
		admin         optionalBool
		enabled       optionalBool
		nick          optionalString
		realname      optionalString
		maxNetworks   optionalInt
		awayMessage   optionalString
		awayDelay     optionalAwayDelay
		awayNick      optionalString
		buffextras    optionalBool
	)
	fs := newSubFlagSet("nubbectl api user create", opts.stderr)
	opts.addCommonFlags(fs)
	fs.BoolVar(&passwordStdin, "password-stdin", false, "read user password from stdin")
	fs.Var(&admin, "admin", "grant administrator privileges")
	fs.Var(&enabled, "enabled", "enable or disable user (true|false)")
	fs.Var(&nick, "nick", "default nickname")
	fs.Var(&realname, "realname", "default realname")
	fs.Var(&maxNetworks, "max-networks", "maximum number of enabled networks (-1 for server default)")
	fs.Var(&awayMessage, "away-message", "default auto-away message")
	fs.Var(&awayDelay, "away-delay", "delay before auto-away after last client detaches (seconds or duration like 2m)")
	fs.Var(&awayNick, "away-nick", "default nick when auto-away (supports %nick%, e.g. %nick%_away)")
	fs.Var(&buffextras, "buffextras", "replay channel events as *buffextras notices for clients without event-playback (true|false)")

	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api user create <name> [-password-stdin] [-admin] [-nick X] [-realname X] [-away-message X] [-away-delay D] [-away-nick X] [-max-networks N]")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}

	pw, err := readUserPassword(opts, passwordStdin)
	if err != nil {
		return err
	}

	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	u, err := client.CreateUser(ctx, pos[0], adminapi.UserParams{
		Password:    &pw,
		Admin:       admin.ptr(),
		Enabled:     enabled.ptr(),
		Nick:        nick.ptr(),
		Realname:    realname.ptr(),
		MaxNetworks: maxNetworks.ptr(),
		AwayMessage: awayMessage.ptr(),
		AwayDelay:   awayDelay.ptr(),
		AwayNick:    awayNick.ptr(),
		Buffextras:  buffextras.ptr(),
	})
	if err != nil {
		return err
	}
	return formatUserCreated(opts.stdout, opts.output, u)
}

func runAPIUserUpdate(ctx context.Context, opts *apiOptions, args []string) error {
	var (
		passwordStdin     bool
		passwordPrompt    bool
		noPassword        bool
		revokeAllSessions bool
		admin             optionalBool
		enabled           optionalBool
		nick              optionalString
		realname          optionalString
		maxNetworks       optionalInt
		awayMessage       optionalString
		awayDelay         optionalAwayDelay
		awayNick          optionalString
		buffextras        optionalBool
	)
	fs := newSubFlagSet("nubbectl api user update", opts.stderr)
	opts.addCommonFlags(fs)
	fs.BoolVar(&passwordStdin, "password-stdin", false, "read new user password from stdin")
	fs.BoolVar(&passwordPrompt, "password-prompt", false, "prompt interactively for a new password")
	fs.BoolVar(&revokeAllSessions, "revoke-all-sessions", false, "revoke all active sessions after changing the password")
	fs.BoolVar(&noPassword, "disable-password", false, "clear the password (password-less login only, e.g. client certificates)")
	fs.Var(&admin, "admin", "grant or revoke administrator privileges (true|false)")
	fs.Var(&enabled, "enabled", "enable or disable user (true|false)")
	fs.Var(&nick, "nick", "default nickname")
	fs.Var(&realname, "realname", "default realname")
	fs.Var(&maxNetworks, "max-networks", "maximum number of enabled networks (-1 for server default)")
	fs.Var(&awayMessage, "away-message", "default auto-away message (empty string resets)")
	fs.Var(&awayDelay, "away-delay", "delay before auto-away after last client detaches (seconds or duration like 2m)")
	fs.Var(&awayNick, "away-nick", "default nick when auto-away (supports %nick%; empty string clears)")
	fs.Var(&buffextras, "buffextras", "replay channel events as *buffextras notices for clients without event-playback (true|false)")

	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api user update <name> [-password-stdin|-password-prompt|-disable-password] [-revoke-all-sessions] [-admin true|false] [-enabled true|false] [-nick X] [-realname X] [-away-message X] [-away-delay D] [-away-nick X] [-buffextras true|false] [-max-networks N]")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	if passwordStdin && passwordPrompt {
		return fmt.Errorf("cannot specify both -password-stdin and -password-prompt")
	}
	if noPassword && (passwordStdin || passwordPrompt) {
		return fmt.Errorf("cannot combine -disable-password with a new password")
	}

	var pwPtr *string
	if passwordStdin || passwordPrompt {
		pw, err := readUserPassword(opts, passwordStdin)
		if err != nil {
			return err
		}
		pwPtr = &pw
	}

	params := adminapi.UserParams{
		Password:    pwPtr,
		Admin:       admin.ptr(),
		Enabled:     enabled.ptr(),
		Nick:        nick.ptr(),
		Realname:    realname.ptr(),
		MaxNetworks: maxNetworks.ptr(),
		AwayMessage: awayMessage.ptr(),
		AwayDelay:   awayDelay.ptr(),
		AwayNick:    awayNick.ptr(),
		Buffextras:  buffextras.ptr(),

		DisablePassword:   noPassword,
		RevokeAllSessions: revokeAllSessions,
	}
	if params.Password == nil && !params.DisablePassword && params.Admin == nil && params.Enabled == nil &&
		params.Nick == nil && params.Realname == nil && params.MaxNetworks == nil &&
		params.AwayMessage == nil && params.AwayDelay == nil && params.AwayNick == nil &&
		params.Buffextras == nil {
		return fmt.Errorf("no fields specified to update")
	}

	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if err := client.UpdateUser(ctx, pos[0], params); err != nil {
		return err
	}
	return formatActionResult(opts.stdout, opts.output,
		fmt.Sprintf("updated user %s", pos[0]),
		map[string]any{"username": pos[0], "updated": true},
	)
}

func runAPIUserDelete(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api user delete", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api user delete <name>")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if err := client.DeleteUser(ctx, pos[0]); err != nil {
		return err
	}
	return formatActionResult(opts.stdout, opts.output,
		fmt.Sprintf("deleted user %s", pos[0]),
		map[string]any{"username": pos[0], "deleted": true},
	)
}

func runAPINetworks(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api networks", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api networks <user>")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	nets, err := client.ListNetworks(ctx, pos[0])
	if err != nil {
		return err
	}
	return formatNetworks(opts.stdout, opts.output, nets)
}

func runAPINetwork(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api network", opts.stderr)
	opts.addCommonFlags(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("usage: nubbectl api network <show|create|update|delete|reconnect|perform> ...")
	}
	switch rest[0] {
	case "show":
		return runAPINetworkShow(ctx, opts, rest[1:])
	case "create":
		return runAPINetworkCreate(ctx, opts, rest[1:])
	case "update":
		return runAPINetworkUpdate(ctx, opts, rest[1:])
	case "delete":
		return runAPINetworkDelete(ctx, opts, rest[1:])
	case "reconnect":
		return runAPINetAuthAction(ctx, opts, "network", "reconnect", rest[1:])
	case "perform":
		return runAPINetworkPerform(ctx, opts, rest[1:])
	default:
		return fmt.Errorf("unknown network subcommand %q (expected show, create, update, delete, reconnect or perform)", rest[0])
	}
}

func runAPINetworkShow(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api network show", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("usage: nubbectl api network show <user> <id>")
	}
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network id %q", pos[1])
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	net, err := client.GetNetwork(ctx, pos[0], id)
	if err != nil {
		return err
	}
	return formatNetworkShow(opts.stdout, opts.output, net)
}

type networkFlagValues struct {
	addr                  optionalString
	name                  optionalString
	nick                  optionalString
	username              optionalString
	realname              optionalString
	pass                  optionalString
	connectCommands       optionalStringSlice
	certfp                optionalString
	tlsInsecureSkipVerify optionalBool
	proxy                 optionalString
	autoAway              optionalBool
	awayMessage           optionalString
	awayDelay             optionalAwayDelay
	awayNick              optionalString
	buffextras            optionalTriStateBool
	enabled               optionalBool
	ignoreLimit           bool
}

func (f *networkFlagValues) register(fs *flag.FlagSet) {
	f.awayDelay.allowInherit = true
	fs.Var(&f.addr, "addr", "upstream IRC server URL")
	fs.Var(&f.name, "name", "short network name")
	fs.Var(&f.nick, "nick", "nickname for this network")
	fs.Var(&f.username, "username", "IRC username")
	fs.Var(&f.realname, "realname", "IRC realname")
	fs.Var(&f.pass, "pass", "upstream server password")
	fs.Var(&f.connectCommands, "connect-command", "raw IRC command to send on connect (repeatable; empty string clears)")
	fs.Var(&f.certfp, "certfp", "pinned SHA-256 or SHA-512 TLS certificate fingerprint (empty string clears)")
	fs.Var(&f.tlsInsecureSkipVerify, "tls-insecure-skip-verify", "disable TLS certificate verification (true|false)")
	fs.Var(&f.proxy, "proxy", "SOCKS5 proxy URL, socks5://[user:pass@]host:port (empty string clears)")
	fs.Var(&f.autoAway, "auto-away", "automatically mark away when detached (true|false)")
	fs.Var(&f.awayMessage, "away-message", "auto-away message override (empty string inherits user)")
	fs.Var(&f.awayDelay, "away-delay", "auto-away delay override (seconds, duration like 2m, or inherit/-1)")
	fs.Var(&f.awayNick, "away-nick", "away nick override (supports %nick%; empty string inherits user)")
	fs.Var(&f.buffextras, "buffextras", "buffextras override (true|false|inherit)")
	fs.Var(&f.enabled, "enabled", "enable or disable network (true|false)")
	fs.BoolVar(&f.ignoreLimit, "ignore-limit", false, "skip the user's maximum enabled networks check")
}

func (f *networkFlagValues) toParams() adminapi.NetworkParams {
	return adminapi.NetworkParams{
		Addr:                  f.addr.ptr(),
		Name:                  f.name.ptr(),
		Nick:                  f.nick.ptr(),
		Username:              f.username.ptr(),
		Realname:              f.realname.ptr(),
		Pass:                  f.pass.ptr(),
		ConnectCommands:       f.connectCommands.ptr(),
		CertFP:                f.certfp.ptr(),
		TLSInsecureSkipVerify: f.tlsInsecureSkipVerify.ptr(),
		Proxy:                 f.proxy.ptr(),
		AutoAway:              f.autoAway.ptr(),
		AwayMessage:           f.awayMessage.ptr(),
		AwayDelay:             f.awayDelay.ptr(),
		AwayNick:              f.awayNick.ptr(),
		Buffextras:            f.buffextras.val,
		ClearBuffextras:       f.buffextras.clear,
		Enabled:               f.enabled.ptr(),
		IgnoreLimit:           f.ignoreLimit,
	}
}

func (f *networkFlagValues) anySet() bool {
	return f.addr.set || f.name.set || f.nick.set || f.username.set ||
		f.realname.set || f.pass.set || f.connectCommands.set ||
		f.certfp.set || f.tlsInsecureSkipVerify.set || f.proxy.set || f.autoAway.set ||
		f.awayMessage.set || f.awayDelay.set || f.awayNick.set ||
		f.buffextras.set || f.enabled.set
}

func runAPINetworkCreate(ctx context.Context, opts *apiOptions, args []string) error {
	var nf networkFlagValues
	fs := newSubFlagSet("nubbectl api network create", opts.stderr)
	opts.addCommonFlags(fs)
	nf.register(fs)

	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("usage: nubbectl api network create <user> -addr URL [flags...]")
	}
	if !nf.addr.set || strings.TrimSpace(nf.addr.val) == "" {
		return fmt.Errorf("-addr is required")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}

	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	net, err := client.CreateNetwork(ctx, pos[0], nf.toParams())
	if err != nil {
		return err
	}
	return formatNetworkCreated(opts.stdout, opts.output, net)
}

func runAPINetworkUpdate(ctx context.Context, opts *apiOptions, args []string) error {
	var nf networkFlagValues
	fs := newSubFlagSet("nubbectl api network update", opts.stderr)
	opts.addCommonFlags(fs)
	nf.register(fs)

	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("usage: nubbectl api network update <user> <id> [flags...]")
	}
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network id %q", pos[1])
	}
	if !nf.anySet() {
		return fmt.Errorf("no fields specified to update")
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}

	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if err := client.UpdateNetwork(ctx, pos[0], id, nf.toParams()); err != nil {
		return err
	}
	return formatActionResult(opts.stdout, opts.output,
		fmt.Sprintf("updated network %d", id),
		map[string]any{"user": pos[0], "id": id, "updated": true},
	)
}

func runAPINetworkDelete(ctx context.Context, opts *apiOptions, args []string) error {
	fs := newSubFlagSet("nubbectl api network delete", opts.stderr)
	opts.addCommonFlags(fs)
	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return fmt.Errorf("usage: nubbectl api network delete <user> <id>")
	}
	id, err := strconv.ParseInt(pos[1], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid network id %q", pos[1])
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}
	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	if err := client.DeleteNetwork(ctx, pos[0], id); err != nil {
		return err
	}
	return formatActionResult(opts.stdout, opts.output,
		fmt.Sprintf("deleted network %d", id),
		map[string]any{"user": pos[0], "id": id, "deleted": true},
	)
}

func runAPILogs(ctx context.Context, opts *apiOptions, args []string) error {
	var (
		limit    int
		levelStr string
	)
	fs := newSubFlagSet("nubbectl api logs", opts.stderr)
	opts.addCommonFlags(fs)
	fs.IntVar(&limit, "n", 100, "maximum number of log entries to return")
	fs.StringVar(&levelStr, "level", "info", "minimum log level (debug, info, warn, error)")

	pos, err := parseMixedArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		return fmt.Errorf("usage: nubbectl api logs [-n 100] [-level info]")
	}
	if limit < 0 {
		return fmt.Errorf("-n must be non-negative")
	}
	level, err := logging.ParseLevel(levelStr)
	if err != nil {
		return err
	}
	if err := opts.validateOutput(); err != nil {
		return err
	}

	client, cleanup, err := opts.getClient()
	if err != nil {
		return err
	}
	defer cleanup()

	recs, err := client.RecentLogs(ctx, limit, level)
	if err != nil {
		return err
	}
	return formatLogs(opts.stdout, opts.output, recs)
}

func readUserPassword(opts *apiOptions, fromStdin bool) (string, error) {
	if fromStdin {
		const maxPasswordLine = 4096
		br := bufio.NewReader(io.LimitReader(opts.stdin, maxPasswordLine+1))
		line, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read password from stdin: %w", err)
		}
		if len(line) > maxPasswordLine {
			return "", fmt.Errorf("password input exceeds %d bytes", maxPasswordLine)
		}
		pw := strings.TrimRight(line, "\r\n")
		if pw == "" {
			return "", fmt.Errorf("password from stdin is empty")
		}
		return pw, nil
	}

	if opts.isTTY == nil || !opts.isTTY() {
		return "", fmt.Errorf("password required: use -password-stdin when stdin is not a terminal")
	}
	fmt.Fprint(opts.stderr, "Password: ")
	first, err := opts.readPassword()
	fmt.Fprintln(opts.stderr)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	if len(first) == 0 {
		return "", fmt.Errorf("password cannot be empty")
	}

	fmt.Fprint(opts.stderr, "Confirm password: ")
	second, err := opts.readPassword()
	fmt.Fprintln(opts.stderr)
	if err != nil {
		return "", fmt.Errorf("read password confirmation: %w", err)
	}
	if string(first) != string(second) {
		return "", fmt.Errorf("passwords do not match")
	}
	return string(first), nil
}
