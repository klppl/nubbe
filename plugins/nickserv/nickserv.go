// Package nickserv identifies to NickServ on every upstream (re)connect and
// keeps the user's desired nick.
//
// SASL (configured per network with the BouncerServ "sasl" command) is the
// better option where the network supports it: it authenticates during
// registration, before anything else happens. This plugin is the fallback for
// networks without SASL. On connect it holds channel joins, sends
// IDENTIFY <account> <password> to the services bot and releases the joins once
// services confirm (RPL_LOGGEDIN or an "identified" notice) or after a timeout.
// If the bouncer ended up on a fallback nick, it ghosts the desired nick and
// switches back. With keepnick it reclaims the desired nick as soon as the
// holder quits or changes nick, like ZNC's keepnick module.
//
// It is a port of the nickserv.lua plugin of the stugan web IRC client.
package nickserv

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const pluginName = "nickserv"

const (
	defaultIdentifyTimeout = 10 * time.Second
	defaultGhostDelay      = 2 * time.Second
	reclaimInterval        = 5 * time.Second
	storeTimeout           = 10 * time.Second
)

// Setting keys.
const (
	keyPassword = "password"
	keyAccount  = "account"
	keyService  = "service"
	keyGhost    = "ghost"
	keyKeepnick = "keepnick"
	keyNick     = "nick"
)

// storeNick is the Store key of the learned desired nick.
const storeNick = "nick"

var bouncerPrefix = &irc.Prefix{Name: "BouncerServ", User: "BouncerServ", Host: "BouncerServ"}

func init() {
	plugin.Register(New)
}

type phase int

const (
	phaseIdle phase = iota
	phaseIdentifying
	phaseIdentified
	phaseFailed
)

type session struct {
	host        plugin.Host
	nick        string // current nick
	desired     string
	phase       phase
	gen         uint64
	release     func()
	timer       *time.Timer
	ghostTimer  *time.Timer
	lastError   string
	lastReclaim time.Time
	echoes      map[string]int
}

// Plugin is the nickserv plugin. A single instance serves every user.
type Plugin struct {
	mu       sync.Mutex
	sessions map[string]*session

	identifyTimeout time.Duration
	ghostDelay      time.Duration
	now             func() time.Time
}

var (
	_ plugin.Plugin                = (*Plugin)(nil)
	_ plugin.Describer             = (*Plugin)(nil)
	_ plugin.SettingsProvider      = (*Plugin)(nil)
	_ plugin.CommandProvider       = (*Plugin)(nil)
	_ plugin.ConnectionHook        = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook   = (*Plugin)(nil)
	_ plugin.DownstreamMessageHook = (*Plugin)(nil)
)

// New returns a new nickserv plugin.
func New() plugin.Plugin {
	return &Plugin{
		sessions:        make(map[string]*session),
		identifyTimeout: defaultIdentifyTimeout,
		ghostDelay:      defaultGhostDelay,
		now:             time.Now,
	}
}

// Name returns "nickserv".
func (p *Plugin) Name() string { return pluginName }

// Description implements plugin.Describer.
func (p *Plugin) Description() string {
	return "Identify to NickServ on connect (when SASL isn't available) and keep your nick"
}

// Settings implements plugin.SettingsProvider.
func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{Key: keyPassword, Label: "Password", Help: "NickServ password. Prefer SASL if the network supports it", Type: plugin.SettingSecret, Scope: plugin.ScopeNetwork},
		{Key: keyAccount, Label: "Account", Help: "Services account (default: your desired nick)", Type: plugin.SettingText, Scope: plugin.ScopeNetwork},
		{Key: keyService, Label: "Service nick", Help: "Nick of the services bot", Type: plugin.SettingText, Scope: plugin.ScopeNetwork, Default: "NickServ"},
		{Key: keyGhost, Label: "Ghost", Help: "On connect, GHOST your desired nick if someone holds it and switch to it", Type: plugin.SettingBool, Scope: plugin.ScopeNetwork, Default: "true"},
		{Key: keyKeepnick, Label: "Keep nick", Help: "Reclaim your desired nick as soon as its holder quits or changes nick", Type: plugin.SettingBool, Scope: plugin.ScopeNetwork, Default: "true"},
		{Key: keyNick, Label: "Desired nick", Help: "Default: learned from your first connection and from /nick", Type: plugin.SettingText, Scope: plugin.ScopeNetwork},
	}
}

func sessionKey(user, network string) string { return user + "\x00" + network }

// ircLower lowercases s with RFC 1459 casemapping, the most permissive of
// the common casemappings, for comparing nicks.
func ircLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'A' && c <= 'Z':
			b[i] = c + ('a' - 'A')
		case c == '[':
			b[i] = '{'
		case c == ']':
			b[i] = '}'
		case c == '\\':
			b[i] = '|'
		case c == '~':
			b[i] = '^'
		}
	}
	return string(b)
}

func nickEqual(a, b string) bool { return ircLower(a) == ircLower(b) }

func storeAsync(h plugin.Host, user, network, key, value string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		defer cancel()
		if err := h.Store().Set(ctx, user, network, key, value); err != nil {
			h.Logger().Warn("nickserv: failed to store desired nick", "user", user, "network", network, "err", err)
		}
	}()
}

// desiredNick returns the nick the user wants on the network: the "nick"
// setting, else the learned one. If none was learned yet, current is learned.
func desiredNick(h plugin.Host, user, network, current string) string {
	if n := h.Setting(user, network, keyNick); n != "" {
		return n
	}
	if n, ok := h.Store().Get(user, network, storeNick); ok && n != "" {
		return n
	}
	if current != "" {
		storeAsync(h, user, network, storeNick, current)
	}
	return current
}

func (s *session) account(user, network string) string {
	if a := s.host.Setting(user, network, keyAccount); a != "" {
		return a
	}
	return s.desired
}

// OnUpstreamConnected identifies (holding joins) and regains the nick.
func (p *Plugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	s := &session{
		host:    ev.Host,
		nick:    ev.Nick,
		desired: desiredNick(ev.Host, ev.User, ev.Network, ev.Nick),
		echoes:  make(map[string]int),
	}
	hasPassword := ev.Host.Setting(ev.User, ev.Network, keyPassword) != ""
	var release func()
	if hasPassword {
		release = ev.HoldJoins()
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	key := sessionKey(ev.User, ev.Network)
	if old := p.sessions[key]; old != nil {
		old.stop()
	}
	p.sessions[key] = s
	if !hasPassword {
		return
	}
	s.release = release
	p.identifyLocked(ev.User, ev.Network, s)
	if s.desired != "" && !nickEqual(s.nick, s.desired) && s.host.Setting(ev.User, ev.Network, keyGhost) == "true" {
		p.ghostLocked(ev.User, ev.Network, s)
	}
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

func (s *session) stop() {
	s.gen++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.ghostTimer != nil {
		s.ghostTimer.Stop()
		s.ghostTimer = nil
	}
	if s.release != nil {
		s.release()
		s.release = nil
	}
}

func (p *Plugin) toService(user, network string, s *session, text string) {
	s.echoes[text]++
	service := s.host.Setting(user, network, keyService)
	msg := &irc.Message{Command: "PRIVMSG", Params: []string{service, text}}
	if err := s.host.SendToUpstream(user, network, msg); err != nil {
		s.host.Logger().Warn("nickserv: failed to message services", "user", user, "network", network, "err", err)
	}
}

func (p *Plugin) identifyLocked(user, network string, s *session) {
	password := s.host.Setting(user, network, keyPassword)
	if password == "" {
		return
	}
	text := "IDENTIFY " + password
	if account := s.account(user, network); account != "" {
		text = "IDENTIFY " + account + " " + password
	}
	p.toService(user, network, s, text)
	s.phase = phaseIdentifying
	s.lastError = ""
	s.gen++
	if s.timer != nil {
		s.timer.Stop()
	}
	gen := s.gen
	s.timer = time.AfterFunc(p.identifyTimeout, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if s.gen == gen && s.phase == phaseIdentifying {
			p.failLocked(user, network, s, "no reply from services")
		}
	})
}

func (p *Plugin) endIdentifyLocked(s *session, ph phase) {
	s.phase = ph
	s.gen++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if s.release != nil {
		s.release()
		s.release = nil
	}
}

func (p *Plugin) failLocked(user, network string, s *session, reason string) {
	p.endIdentifyLocked(s, phaseFailed)
	s.lastError = reason
	notice := &irc.Message{
		Prefix:  bouncerPrefix.Copy(),
		Command: "NOTICE",
		Params:  []string{"*", "nickserv: identifying on " + network + " failed: " + reason},
	}
	if err := s.host.SendToDownstreams(user, network, notice); err != nil {
		s.host.Logger().Warn("nickserv: failed to notify clients", "user", user, "network", network, "err", err)
	}
}

// ghostLocked asks services to disconnect whoever holds the desired nick,
// then switches to it once services confirm or after ghostDelay.
func (p *Plugin) ghostLocked(user, network string, s *session) {
	password := s.host.Setting(user, network, keyPassword)
	p.toService(user, network, s, "GHOST "+s.desired+" "+password)
	if s.ghostTimer != nil {
		s.ghostTimer.Stop()
	}
	desired := s.desired
	s.ghostTimer = time.AfterFunc(p.ghostDelay, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.sessions[sessionKey(user, network)] == s && s.ghostTimer != nil {
			s.ghostTimer = nil
			if s.desired == desired {
				p.reclaimLocked(user, network, s, true)
			}
		}
	})
}

// reclaimLocked switches to the desired nick if we don't have it.
func (p *Plugin) reclaimLocked(user, network string, s *session, force bool) {
	if s.desired == "" || nickEqual(s.nick, s.desired) {
		return
	}
	now := p.now()
	if !force && !s.lastReclaim.IsZero() && now.Sub(s.lastReclaim) < reclaimInterval {
		return
	}
	s.lastReclaim = now
	msg := &irc.Message{Command: "NICK", Params: []string{s.desired}}
	if err := s.host.SendToUpstream(user, network, msg); err != nil {
		s.host.Logger().Warn("nickserv: failed to reclaim nick", "user", user, "network", network, "err", err)
	}
}

var successMarkers = []string{
	"you are now identified",
	"you are now logged in",
	"password accepted",
	"you have identified",
	"you're now logged in",
}

var failureMarkers = []string{
	"invalid password",
	"password incorrect",
	"incorrect password",
	"is not registered",
	"isn't registered",
	"not a registered",
	"authentication failed",
	"invalid parameters",
	"has been suspended",
}

var ghostMarkers = []string{"ghost", "has been killed", "has been disconnected", "has been released", "regain", "recovered"}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// OnUpstreamMessage tracks the identification, the nick and its holder.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[sessionKey(ev.User, ev.Network)]
	if s == nil {
		return plugin.Continue
	}
	keepnick := func() bool { return s.host.Setting(ev.User, ev.Network, keyKeepnick) == "true" }

	switch msg.Command {
	case "NICK":
		if msg.Prefix == nil || len(msg.Params) == 0 {
			return plugin.Continue
		}
		if nickEqual(msg.Prefix.Name, s.nick) {
			s.nick = msg.Params[0]
			if nickEqual(s.nick, s.desired) && s.ghostTimer != nil {
				s.ghostTimer.Stop()
				s.ghostTimer = nil
			}
		} else if nickEqual(msg.Prefix.Name, s.desired) && keepnick() {
			p.reclaimLocked(ev.User, ev.Network, s, false)
		}
		return plugin.Continue
	case "QUIT":
		if msg.Prefix != nil && nickEqual(msg.Prefix.Name, s.desired) && keepnick() {
			p.reclaimLocked(ev.User, ev.Network, s, false)
		}
		return plugin.Continue
	case "900": // RPL_LOGGEDIN
		if s.phase == phaseIdentifying {
			p.endIdentifyLocked(s, phaseIdentified)
		} else if s.phase != phaseIdentified {
			s.phase = phaseIdentified
		}
		return plugin.Continue
	case "PRIVMSG", "NOTICE":
	default:
		return plugin.Continue
	}
	if len(msg.Params) < 2 || msg.Prefix == nil {
		return plugin.Continue
	}
	text := msg.Params[1]

	// echo-message copy of something we sent: it contains the password.
	if nickEqual(msg.Prefix.Name, s.nick) && s.echoes[text] > 0 {
		if s.echoes[text]--; s.echoes[text] == 0 {
			delete(s.echoes, text)
		}
		return plugin.Drop
	}

	if !nickEqual(msg.Prefix.Name, s.host.Setting(ev.User, ev.Network, keyService)) {
		return plugin.Continue
	}
	lower := strings.ToLower(text)
	switch {
	case containsAny(lower, successMarkers):
		if s.phase == phaseIdentifying {
			p.endIdentifyLocked(s, phaseIdentified)
		} else {
			s.phase = phaseIdentified
		}
	case s.phase == phaseIdentifying && containsAny(lower, failureMarkers):
		p.failLocked(ev.User, ev.Network, s, strings.TrimSpace(text))
	case s.ghostTimer != nil && containsAny(lower, ghostMarkers) && strings.Contains(ircLower(text), ircLower(s.desired)):
		s.ghostTimer.Stop()
		s.ghostTimer = nil
		p.reclaimLocked(ev.User, ev.Network, s, true)
	}
	return plugin.Continue
}

// OnDownstreamMessage learns the desired nick when a client changes nick.
func (p *Plugin) OnDownstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	if msg.Command != "NICK" || len(msg.Params) == 0 || ev.Network == "" || msg.Params[0] == "" {
		return plugin.Continue
	}
	if ev.Host.Setting(ev.User, ev.Network, keyNick) != "" {
		return plugin.Continue
	}
	nick := msg.Params[0]
	if cur, _ := ev.Host.Store().Get(ev.User, ev.Network, storeNick); cur != nick {
		storeAsync(ev.Host, ev.User, ev.Network, storeNick, nick)
	}
	p.mu.Lock()
	if s := p.sessions[sessionKey(ev.User, ev.Network)]; s != nil {
		s.desired = nick
	}
	p.mu.Unlock()
	return plugin.Continue
}

// Commands implements plugin.CommandProvider.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{Name: "nickserv status", Usage: "[-network <name>]", Desc: "show the NickServ settings and state for the network", Handler: p.cmdStatus},
		{Name: "nickserv identify", Usage: "[-network <name>]", Desc: "identify to NickServ now", Handler: p.cmdIdentify},
		{Name: "nickserv set", Usage: "[-network <name>] <password>", Desc: "save the NickServ password for the network", Handler: p.cmdSet},
		{Name: "nickserv clear", Usage: "[-network <name>]", Desc: "forget the NickServ password for the network", Handler: p.cmdClear},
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
		return fmt.Errorf("usage: nickserv status [-network <name>]")
	}
	h := cc.Host
	pw := "not set"
	if h.Setting(cc.User, network, keyPassword) != "" {
		pw = "set"
	}

	p.mu.Lock()
	s := p.sessions[sessionKey(cc.User, network)]
	desired := h.Setting(cc.User, network, keyNick)
	if desired == "" && s != nil {
		desired = s.desired
	}
	if desired == "" {
		desired, _ = h.Store().Get(cc.User, network, storeNick)
	}
	account := h.Setting(cc.User, network, keyAccount)
	if account == "" {
		account = desired
	}
	var state string
	switch {
	case s == nil:
		state = "not connected"
	case s.phase == phaseIdentifying:
		state = "identifying"
	case s.phase == phaseIdentified:
		state = "identified"
	case s.phase == phaseFailed:
		state = "identification failed: " + s.lastError
	default:
		state = "not identified"
	}
	if s != nil {
		state += ", nick " + s.nick
	}
	p.mu.Unlock()

	if desired == "" {
		desired = "(unknown)"
	}
	if account == "" {
		account = "(unknown)"
	}
	cc.Reply(fmt.Sprintf("nickserv on %s: password %s, account %s, service %s, desired nick %s, ghost %s, keepnick %s",
		network, pw, account, h.Setting(cc.User, network, keyService), desired,
		h.Setting(cc.User, network, keyGhost), h.Setting(cc.User, network, keyKeepnick)))
	cc.Reply("state: " + state)
	return nil
}

func (p *Plugin) cmdIdentify(_ context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: nickserv identify [-network <name>]")
	}
	if cc.Host.Setting(cc.User, network, keyPassword) == "" {
		return fmt.Errorf("no password saved for %s: use \"nickserv set <password>\"", network)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.sessions[sessionKey(cc.User, network)]
	if s == nil {
		return fmt.Errorf("%s is not connected", network)
	}
	p.identifyLocked(cc.User, network, s)
	cc.Reply("nickserv: identifying on " + network)
	return nil
}

func (p *Plugin) cmdSet(ctx context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return fmt.Errorf("usage: nickserv set [-network <name>] <password>")
	}
	if err := cc.Host.SetSetting(ctx, cc.User, network, keyPassword, args[0]); err != nil {
		return err
	}
	cc.Reply("nickserv: saved the password for " + network + "; it is used on the next connect (or run \"nickserv identify\")")
	return nil
}

func (p *Plugin) cmdClear(ctx context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: nickserv clear [-network <name>]")
	}
	if err := cc.Host.SetSetting(ctx, cc.User, network, keyPassword, ""); err != nil {
		return err
	}
	cc.Reply("nickserv: cleared the password for " + network)
	return nil
}
