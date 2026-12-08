// Package qauth authenticates with QuakeNet's Q (CServe) on every upstream
// (re)connect.
//
// Q does not support SASL, so the bouncer has to log in by messaging Q after
// registration. By default it uses CHALLENGEAUTH (HMAC-SHA-256 challenge and
// response: the password never crosses the network); the "plain" method sends
// AUTH <username> <password> instead. Channel joins are held until Q confirms
// the login and, with hidehost, until the +x host is applied, so the real host
// is never shown in channels. The exchange with Q is hidden from clients and
// chat history.
//
// It is a port of the qauth.lua plugin of the stugan web IRC client.
package qauth

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const pluginName = "qauth"

// qTarget is where Q expects authentication messages.
const qTarget = "Q@CServe.quakenet.org"

const (
	qNick = "Q"
	qHost = "CServe.quakenet.org"
)

// Defaults for the timeouts of the login flow.
const (
	defaultAuthTimeout = 15 * time.Second
	defaultHideTimeout = 3 * time.Second
	// reauthInterval rate-limits re-authentication requested by Q.
	reauthInterval = time.Minute
	echoTTL        = 30 * time.Second
	maxEchoes      = 32
)

var bouncerPrefix = &irc.Prefix{Name: "BouncerServ", User: "BouncerServ", Host: "BouncerServ"}

// Setting keys.
const (
	keyUsername = "username"
	keyPassword = "password"
	keyMethod   = "method"
	keyHidehost = "hidehost"
)

func init() {
	plugin.Register(New)
}

type phase int

const (
	phaseIdle phase = iota
	phaseChallenge
	phaseAuth
	phaseHide
	phaseDone
	phaseFailed
)

type echoEntry struct {
	hash    [32]byte
	expires time.Time
}

type session struct {
	host         plugin.Host
	nick         string
	phase        phase
	gen          uint64 // incremented on every phase change, to ignore stale timers
	release      func()
	timer        *time.Timer
	account      string // account Q confirmed
	lastError    string
	lastAuth     time.Time
	lastResultAt time.Time
	hidden       bool        // +x applied
	echoes       []echoEntry // hashed texts we sent to Q, to drop echo-message copies
}

// Plugin is the qauth plugin. A single instance serves every user.
type Plugin struct {
	mu       sync.Mutex
	host     plugin.Host
	sessions map[string]*session

	authTimeout time.Duration
	hideTimeout time.Duration
	now         func() time.Time
}

var (
	_ plugin.Plugin              = (*Plugin)(nil)
	_ plugin.Describer           = (*Plugin)(nil)
	_ plugin.SettingsProvider    = (*Plugin)(nil)
	_ plugin.Initializer         = (*Plugin)(nil)
	_ plugin.CommandProvider     = (*Plugin)(nil)
	_ plugin.ConnectionHook      = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook = (*Plugin)(nil)
	_ plugin.PanelProvider       = (*Plugin)(nil)
	_ plugin.ActionProvider      = (*Plugin)(nil)
)

// New returns a new qauth plugin.
func New() plugin.Plugin {
	return &Plugin{
		sessions:    make(map[string]*session),
		authTimeout: defaultAuthTimeout,
		hideTimeout: defaultHideTimeout,
		now:         time.Now,
	}
}

// Name returns "qauth".
func (p *Plugin) Name() string { return pluginName }

// Init implements plugin.Initializer.
func (p *Plugin) Init(_ context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.host = host
	p.mu.Unlock()
	return nil
}

func (p *Plugin) getHost() plugin.Host {
	p.mu.Lock()
	h := p.host
	p.mu.Unlock()
	return h
}

// Description implements plugin.Describer.
func (p *Plugin) Description() string {
	return "Log in to QuakeNet's Q on connect (CHALLENGEAUTH) and hide your host before joining channels"
}

// Settings implements plugin.SettingsProvider.
func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{Key: keyUsername, Label: "Q account", Help: "Your Q account name", Type: plugin.SettingText, Scope: plugin.ScopeNetwork},
		{Key: keyPassword, Label: "Q password", Help: "Your Q password", Type: plugin.SettingSecret, Scope: plugin.ScopeNetwork},
		{
			Key: keyMethod, Label: "Method", Type: plugin.SettingSelect, Scope: plugin.ScopeNetwork,
			Options: []string{"challenge", "plain"}, Default: "challenge",
			Help: "challenge (CHALLENGEAUTH) never sends your password; plain sends AUTH <user> <password>",
		},
		{
			Key: keyHidehost, Label: "Hide host", Type: plugin.SettingBool, Scope: plugin.ScopeNetwork, Default: "true",
			Help: "Set user mode +x after login, before joining channels",
		},
	}
}

func sessionKey(user, network string) string { return user + "\x00" + network }

func credentials(h plugin.Host, user, network string) (username, password string, ok bool) {
	username = h.Setting(user, network, keyUsername)
	password = h.Setting(user, network, keyPassword)
	return username, password, username != "" && password != ""
}

// OnUpstreamConnected starts the login if credentials are configured,
// holding channel joins until it completes. A session resumed by
// nubbe-engine is only tracked.
func (p *Plugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	s := &session{host: ev.Host, nick: ev.Nick}
	p.mu.Lock()
	if old := p.sessions[sessionKey(ev.User, ev.Network)]; old != nil {
		old.stop()
	}
	p.sessions[sessionKey(ev.User, ev.Network)] = s
	p.mu.Unlock()

	if ev.Resumed {
		// nubbe-engine kept the connection: it is logged in already
		return
	}
	if _, _, ok := credentials(ev.Host, ev.User, ev.Network); !ok {
		return
	}
	release := ev.HoldJoins()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startLocked(ev.User, ev.Network, s, release)
}

// OnUpstreamDisconnected forgets the connection state.
func (p *Plugin) OnUpstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := sessionKey(ev.User, ev.Network)
	if s := p.sessions[key]; s != nil {
		s.stop()
		delete(p.sessions, key)
	}
}

func (p *Plugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *Plugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

// stop cancels the timer and releases joins.
func (s *session) stop() {
	s.gen++
	s.echoes = nil
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.release != nil {
		s.release()
		s.release = nil
	}
}

func (s *session) pruneEchoes(now time.Time) {
	if len(s.echoes) == 0 {
		return
	}
	kept := s.echoes[:0]
	for _, e := range s.echoes {
		if now.Before(e.expires) {
			kept = append(kept, e)
		}
	}
	s.echoes = kept
}

func (s *session) recordEcho(text string, now time.Time) {
	s.pruneEchoes(now)
	if len(s.echoes) >= maxEchoes {
		s.echoes = s.echoes[1:]
	}
	s.echoes = append(s.echoes, echoEntry{
		hash:    sha256.Sum256([]byte(text)),
		expires: now.Add(echoTTL),
	})
}

func (s *session) consumeEcho(text string, now time.Time) bool {
	s.pruneEchoes(now)
	sum := sha256.Sum256([]byte(text))
	for i, e := range s.echoes {
		if e.hash == sum {
			s.echoes = append(s.echoes[:i], s.echoes[i+1:]...)
			return true
		}
	}
	return false
}

// setPhase moves to a new phase and (re)arms the timeout, if any.
func (p *Plugin) setPhaseLocked(user, network string, s *session, ph phase, timeout time.Duration) {
	s.phase = ph
	s.gen++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if timeout <= 0 {
		return
	}
	gen := s.gen
	s.timer = time.AfterFunc(timeout, func() { p.timeout(user, network, s, gen) })
}

func (p *Plugin) timeout(user, network string, s *session, gen uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if s.gen != gen {
		return
	}
	switch s.phase {
	case phaseChallenge, phaseAuth:
		p.failLocked(user, network, s, "no reply from Q")
	case phaseHide:
		// The server didn't confirm +x in time; join anyway.
		p.finishLocked(user, network, s)
	}
}

// startLocked begins a login. release may be nil (no join hold).
func (p *Plugin) startLocked(user, network string, s *session, release func()) {
	username, password, ok := credentials(s.host, user, network)
	if !ok {
		if release != nil {
			release()
		}
		return
	}
	if s.release != nil && release != nil {
		s.release()
	}
	if release != nil {
		s.release = release
	}
	s.lastAuth = p.now()
	s.lastError = ""
	if s.host.Setting(user, network, keyMethod) == "plain" {
		p.toQ(user, network, s, "AUTH "+username+" "+password)
		p.setPhaseLocked(user, network, s, phaseAuth, p.authTimeout)
	} else {
		p.toQ(user, network, s, "CHALLENGE")
		p.setPhaseLocked(user, network, s, phaseChallenge, p.authTimeout)
	}
}

func (p *Plugin) toQ(user, network string, s *session, text string) {
	s.recordEcho(text, p.now())
	msg := &irc.Message{Command: "PRIVMSG", Params: []string{qTarget, text}}
	if err := s.host.SendToUpstream(user, network, msg); err != nil {
		s.host.Logger().Warn("qauth: failed to message Q", "user", user, "network", network, "err", err)
	}
}

func (p *Plugin) loggedInLocked(user, network string, s *session, account string) {
	s.account = account
	s.lastResultAt = p.now()
	if s.host.Setting(user, network, keyHidehost) == "true" && !s.hidden && s.nick != "" {
		msg := &irc.Message{Command: "MODE", Params: []string{s.nick, "+x"}}
		if err := s.host.SendToUpstream(user, network, msg); err == nil {
			p.setPhaseLocked(user, network, s, phaseHide, p.hideTimeout)
			return
		}
	}
	p.finishLocked(user, network, s)
}

func (p *Plugin) finishLocked(user, network string, s *session) {
	p.setPhaseLocked(user, network, s, phaseDone, 0)
	if s.release != nil {
		s.release()
		s.release = nil
	}
}

func (p *Plugin) failLocked(user, network string, s *session, reason string) {
	p.setPhaseLocked(user, network, s, phaseFailed, 0)
	s.lastError = reason
	s.lastResultAt = p.now()
	if s.release != nil {
		s.release()
		s.release = nil
	}
	notice := &irc.Message{
		Prefix:  bouncerPrefix.Copy(),
		Command: "NOTICE",
		Params:  []string{"*", "qauth: login to Q failed on " + network + ": " + reason},
	}
	if err := s.host.SendToDownstreams(user, network, notice); err != nil {
		s.host.Logger().Warn("qauth: failed to notify clients", "user", user, "network", network, "err", err)
	}
}

var loggedInRe = regexp.MustCompile(`(?i)^you are now logged in as (\S+?)\.?$`)

// failureMarkers are substrings (lowercase) of Q replies that end a login.
var failureMarkers = []string{
	"username or password incorrect",
	"incorrect",
	"too many",
	"suspended",
	"not a valid",
	"unknown algorithm",
	"cannot auth",
	"challenge has expired",
}

func isQ(prefix *irc.Prefix) bool {
	if prefix == nil || !strings.EqualFold(prefix.Name, qNick) {
		return false
	}
	return prefix.Host == "" || strings.EqualFold(prefix.Host, qHost)
}

func (p *Plugin) ensureSessionLocked(h plugin.Host, user, network, nick string) *session {
	key := sessionKey(user, network)
	if s := p.sessions[key]; s != nil {
		if s.nick == "" && nick != "" {
			s.nick = nick
		}
		return s
	}
	if h == nil {
		return nil
	}
	if nick == "" {
		var ok bool
		nick, ok = h.UpstreamNick(user, network)
		if !ok {
			return nil
		}
	}
	s := &session{host: h, nick: nick}
	p.sessions[key] = s
	return s
}

// parseUserModeX parses an IRC user MODE string (such as "-i+x" or "+ix-x")
// and reports whether user mode x was toggled and its resulting state.
func parseUserModeX(modes string) (changed, set bool) {
	sign := byte(0)
	for i := 0; i < len(modes); i++ {
		switch modes[i] {
		case '+', '-':
			sign = modes[i]
		case 'x':
			if sign == '+' {
				changed, set = true, true
			} else if sign == '-' {
				changed, set = true, false
			}
		}
	}
	return changed, set
}

// OnUpstreamMessage drives the login and hides it from clients and history.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.ensureSessionLocked(ev.Host, ev.User, ev.Network, ev.Nick)
	if s == nil {
		return plugin.Continue
	}

	switch msg.Command {
	case "NICK":
		if msg.Prefix != nil && len(msg.Params) > 0 && strings.EqualFold(msg.Prefix.Name, s.nick) {
			s.nick = msg.Params[0]
		}
		return plugin.Continue
	case "396": // RPL_HOSTHIDDEN
		s.hidden = true
		if s.phase == phaseHide {
			p.finishLocked(ev.User, ev.Network, s)
		}
		return plugin.Continue
	case "MODE":
		if len(msg.Params) >= 2 && strings.EqualFold(msg.Params[0], s.nick) {
			if changed, set := parseUserModeX(msg.Params[1]); changed {
				s.hidden = set
				if set && s.phase == phaseHide {
					p.finishLocked(ev.User, ev.Network, s)
				}
			}
		}
		return plugin.Continue
	case "PRIVMSG", "NOTICE":
	default:
		return plugin.Continue
	}
	if len(msg.Params) < 2 {
		return plugin.Continue
	}
	text := msg.Params[1]

	// echo-message copy of something we sent to Q: never let it reach
	// clients or history (it may contain the password).
	if msg.Prefix != nil && strings.EqualFold(msg.Prefix.Name, s.nick) && s.consumeEcho(text, p.now()) {
		return plugin.Drop
	}

	if !isQ(msg.Prefix) {
		return plugin.Continue
	}
	active := s.phase == phaseChallenge || s.phase == phaseAuth
	lower := strings.ToLower(text)

	if s.phase == phaseChallenge {
		if fields := strings.Fields(text); len(fields) >= 2 && strings.EqualFold(fields[0], "CHALLENGE") {
			algo := pickAlgorithm(fields[2:])
			username, password, ok := credentials(s.host, ev.User, ev.Network)
			switch {
			case !ok:
				p.failLocked(ev.User, ev.Network, s, "credentials were removed")
			case algo == "":
				p.failLocked(ev.User, ev.Network, s, "Q offered no supported algorithm")
			default:
				resp := challengeResponse(algo, username, password, fields[1])
				p.toQ(ev.User, ev.Network, s, "CHALLENGEAUTH "+username+" "+resp+" "+algo)
				p.setPhaseLocked(ev.User, ev.Network, s, phaseAuth, p.authTimeout)
			}
			return plugin.Drop
		}
	}

	if m := loggedInRe.FindStringSubmatch(strings.TrimSpace(text)); m != nil {
		if active {
			p.loggedInLocked(ev.User, ev.Network, s, m[1])
			return plugin.Drop
		}
		// Logged in some other way (e.g. by hand): just record it.
		s.account = m[1]
		s.lastResultAt = p.now()
		p.setPhaseLocked(ev.User, ev.Network, s, phaseDone, 0)
		return plugin.Continue
	}

	if active {
		for _, marker := range failureMarkers {
			if strings.Contains(lower, marker) {
				p.failLocked(ev.User, ev.Network, s, strings.TrimSpace(text))
				return plugin.Drop
			}
		}
		// Anything else Q says during the flow (e.g. its "Remember: NO-ONE
		// from QuakeNet will ever ask for your password" reminder).
		return plugin.Drop
	}

	// Q asks us to authenticate (e.g. after a services restart).
	asked := strings.Contains(lower, "not authed") ||
		strings.Contains(lower, "must be authed") ||
		strings.Contains(lower, "need to be authed") ||
		strings.Contains(lower, "please authenticate")
	if asked {
		if s.lastAuth.IsZero() || p.now().Sub(s.lastAuth) >= reauthInterval {
			if _, _, ok := credentials(s.host, ev.User, ev.Network); ok {
				p.startLocked(ev.User, ev.Network, s, nil)
			}
		}
	}
	return plugin.Continue
}

// Commands implements plugin.CommandProvider.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{
			Name:    "qauth status",
			Usage:   "[-network <name>]",
			Desc:    "show the Q login settings and state for the network",
			Handler: p.cmdStatus,
		},
		{
			Name:    "qauth auth",
			Usage:   "[-network <name>]",
			Desc:    "log in to Q now",
			Handler: p.cmdAuth,
		},
		{
			Name:    "qauth set",
			Usage:   "[-network <name>] <username> <password>",
			Desc:    "save the Q account for the network",
			Handler: p.cmdSet,
		},
		{
			Name:    "qauth clear",
			Usage:   "[-network <name>]",
			Desc:    "forget the Q account for the network",
			Handler: p.cmdClear,
		},
	}
}

// networkArg resolves the target network: an explicit "-network <name>"
// flag, else the network the client is bound to.
func networkArg(cc *plugin.CommandContext, args []string) (string, []string, error) {
	network := cc.Network
	if len(args) >= 1 && (args[0] == "-network" || args[0] == "-n") {
		if len(args) < 2 {
			return "", nil, fmt.Errorf("flag -network requires a value")
		}
		network = args[1]
		args = args[2:]
		known := false
		for _, n := range cc.Host.Networks(cc.User) {
			if n == network {
				known = true
			}
		}
		if !known {
			return "", nil, fmt.Errorf("unknown network %q", network)
		}
	}
	if network == "" {
		return "", nil, fmt.Errorf("no network: connect to a network or pass -network <name>")
	}
	return network, args, nil
}

func (p *Plugin) cmdStatus(_ context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: qauth status [-network <name>]")
	}
	h := cc.Host
	username := h.Setting(cc.User, network, keyUsername)
	pw := "not set"
	if h.Setting(cc.User, network, keyPassword) != "" {
		pw = "set"
	}
	if username == "" {
		username = "(none)"
	}
	cc.Reply(fmt.Sprintf("qauth on %s: account %s, password %s, method %s, hidehost %s",
		network, username, pw, h.Setting(cc.User, network, keyMethod), h.Setting(cc.User, network, keyHidehost)))

	p.mu.Lock()
	s := p.sessions[sessionKey(cc.User, network)]
	connected := s != nil
	if !connected {
		_, connected = h.UpstreamNick(cc.User, network)
	}
	var state string
	switch {
	case !connected:
		state = "not connected"
	case s != nil && (s.phase == phaseChallenge || s.phase == phaseAuth):
		state = "logging in"
	case s != nil && s.phase == phaseHide:
		state = "logged in as " + s.account + ", waiting for +x"
	case s != nil && s.phase == phaseDone && s.account != "":
		state = "logged in as " + s.account
		if s.hidden {
			state += " (host hidden)"
		}
	case s != nil && s.phase == phaseFailed:
		state = "login failed: " + s.lastError
	default:
		state = "not logged in"
	}
	p.mu.Unlock()
	cc.Reply("state: " + state)
	return nil
}

func (p *Plugin) authNow(h plugin.Host, user, network string) (string, error) {
	if _, _, ok := credentials(h, user, network); !ok {
		return "", fmt.Errorf("no Q account saved for %s: configure username and password first", network)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.ensureSessionLocked(h, user, network, "")
	if s == nil {
		return "", fmt.Errorf("%s is not connected", network)
	}
	p.startLocked(user, network, s, nil)
	return "Logging in to Q on " + network, nil
}

func (p *Plugin) cmdAuth(_ context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: qauth auth [-network <name>]")
	}
	msg, err := p.authNow(cc.Host, cc.User, network)
	if err != nil {
		return err
	}
	cc.Reply("qauth: " + strings.ToLower(msg[:1]) + msg[1:])
	return nil
}

func (p *Plugin) cmdSet(ctx context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 2 {
		return fmt.Errorf("usage: qauth set [-network <name>] <username> <password>")
	}
	if err := cc.Host.SetSetting(ctx, cc.User, network, keyUsername, args[0]); err != nil {
		return err
	}
	if err := cc.Host.SetSetting(ctx, cc.User, network, keyPassword, args[1]); err != nil {
		return err
	}
	cc.Reply(fmt.Sprintf("qauth: saved Q account %s for %s; it is used on the next connect (or run \"qauth auth\")", args[0], network))
	return nil
}

func (p *Plugin) cmdClear(ctx context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: qauth clear [-network <name>]")
	}
	for _, key := range []string{keyUsername, keyPassword} {
		if err := cc.Host.SetSetting(ctx, cc.User, network, key, ""); err != nil {
			return err
		}
	}
	p.mu.Lock()
	if s := p.sessions[sessionKey(cc.User, network)]; s != nil {
		s.echoes = nil
	}
	p.mu.Unlock()
	cc.Reply("qauth: cleared the Q account for " + network)
	return nil
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeNetwork {
		return nil, nil
	}
	h := p.getHost()
	if h == nil {
		return nil, nil
	}
	configuredAccount := h.Setting(req.User, req.Network, keyUsername)
	method := h.Setting(req.User, req.Network, keyMethod)

	p.mu.Lock()
	s := p.sessions[sessionKey(req.User, req.Network)]
	connected := s != nil
	if !connected {
		_, connected = h.UpstreamNick(req.User, req.Network)
	}
	account := configuredAccount
	loggedIn := "No"
	var lastResult string
	formatAt := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return " (" + t.UTC().Format(time.RFC3339) + ")"
	}
	switch {
	case !connected:
		lastResult = "Not connected"
	case s != nil && (s.phase == phaseChallenge || s.phase == phaseAuth):
		loggedIn = "In progress"
		lastResult = "Logging in" + formatAt(s.lastAuth)
	case s != nil && s.phase == phaseHide:
		if s.account != "" {
			account = s.account
		}
		loggedIn = "Yes"
		lastResult = "Logged in, waiting for +x" + formatAt(s.lastResultAt)
	case s != nil && s.phase == phaseDone && s.account != "":
		account = s.account
		loggedIn = "Yes"
		if s.hidden {
			loggedIn = "Yes (+x)"
			lastResult = "Logged in, host hidden" + formatAt(s.lastResultAt)
		} else {
			lastResult = "Logged in" + formatAt(s.lastResultAt)
		}
	case s != nil && s.phase == phaseFailed:
		lastResult = "Failed: " + s.lastError + formatAt(s.lastResultAt)
	default:
		lastResult = "Not logged in"
	}
	p.mu.Unlock()

	if account == "" {
		account = "—"
	}

	return []plugin.Panel{{
		Key:     "status",
		Title:   "Status",
		Columns: []string{"Account", "Method", "Logged in", "Last result"},
		Rows: []plugin.PanelRow{{
			Cells: []string{account, method, loggedIn, lastResult},
		}},
	}}, nil
}

// Actions implements plugin.ActionProvider.
func (p *Plugin) Actions() []plugin.Action {
	return []plugin.Action{{
		Key:   "login",
		Label: "Log in now",
		Help:  "Authenticate with Q on this network now.",
		Scope: plugin.ScopeNetwork,
	}}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(_ context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	h := p.getHost()
	if h == nil {
		return nil, fmt.Errorf("plugin not initialized")
	}
	switch key {
	case "login":
		msg, err := p.authNow(h, req.User, req.Network)
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}
