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
	"github.com/klppl/nubbe/plugin/ircutil"
	"github.com/klppl/nubbe/plugins/internal/services"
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
	KeyPassword = "password"
	KeyAccount  = "account"
	KeyService  = "service"
	KeyGhost    = "ghost"
	KeyKeepNick = "keep-nick"
	KeyNick     = "nick"
)

// storeNick is the Store key of the learned desired nick.
const storeNick = "nick"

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
	host         plugin.Host
	nick         string // current nick
	desired      string
	pendingNick  string // client-requested /nick awaiting upstream confirmation
	phase        phase
	gen          uint64
	ghostGen     uint64
	ghostPending bool
	release      func()
	timer        *time.Timer
	ghostTimer   *time.Timer
	lastError    string
	lastResultAt time.Time
	lastReclaim  time.Time
	echoes       services.Echoes
}

// Plugin is the nickserv plugin. A single instance serves every user.
type Plugin struct {
	plugin.NoopConnectionHook
	mu       sync.Mutex
	host     plugin.HostRef
	sessions map[plugin.UserNetwork]*session

	identifyTimeout time.Duration
	ghostDelay      time.Duration
	nowFn           func() time.Time
}

var (
	_ plugin.Plugin                = (*Plugin)(nil)
	_ plugin.Describer             = (*Plugin)(nil)
	_ plugin.SettingsProvider      = (*Plugin)(nil)
	_ plugin.Initializer           = (*Plugin)(nil)
	_ plugin.CommandProvider       = (*Plugin)(nil)
	_ plugin.ConnectionHook        = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook   = (*Plugin)(nil)
	_ plugin.DownstreamMessageHook = (*Plugin)(nil)
	_ plugin.PanelProvider         = (*Plugin)(nil)
	_ plugin.ActionProvider        = (*Plugin)(nil)
)

// New returns a new nickserv plugin.
func New() plugin.Plugin {
	return &Plugin{
		sessions:        make(map[plugin.UserNetwork]*session),
		identifyTimeout: defaultIdentifyTimeout,
		ghostDelay:      defaultGhostDelay,
		nowFn:           time.Now,
	}
}

// Name returns "nickserv".
func (p *Plugin) Name() string { return pluginName }

// Init implements plugin.Initializer.
func (p *Plugin) Init(_ context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.host.Set(host)
	p.mu.Unlock()
	return nil
}

// Description implements plugin.Describer.
func (p *Plugin) Description() string {
	return "Identify to NickServ on connect (when SASL isn't available) and keep your nick"
}

// Settings implements plugin.SettingsProvider.
func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{Key: KeyPassword, Label: "Password", Help: "NickServ password. Prefer SASL if the network supports it", Type: plugin.SettingSecret, Scope: plugin.ScopeNetwork},
		{Key: KeyAccount, Label: "Account", Help: "Services account (default: your desired nick)", Type: plugin.SettingText, Scope: plugin.ScopeNetwork},
		{Key: KeyService, Label: "Service nick", Help: "Nick of the services bot", Type: plugin.SettingText, Scope: plugin.ScopeNetwork, Default: "NickServ"},
		{Key: KeyGhost, Label: "Ghost", Help: "On connect, GHOST your desired nick if someone holds it and switch to it", Type: plugin.SettingBool, Scope: plugin.ScopeNetwork, Default: "true"},
		{Key: KeyKeepNick, LegacyKey: "keepnick", Label: "Keep nick", Help: "Reclaim your desired nick as soon as its holder quits or changes nick", Type: plugin.SettingBool, Scope: plugin.ScopeNetwork, Default: "true"},
		{Key: KeyNick, Label: "Desired nick", Help: "Default: learned from your first connection and from /nick", Type: plugin.SettingText, Scope: plugin.ScopeNetwork},
	}
}

func nickEqual(a, b string) bool { return ircutil.Fold(a) == ircutil.Fold(b) }

// validServiceNick ensures the NickServ target is a single IRC nick and cannot
// send credentials to a channel or multiple comma-separated targets.
func validServiceNick(service string) bool {
	if service == "" || strings.ContainsAny(service, " ,\t\r\n\x00:") {
		return false
	}
	switch service[0] {
	case '#', '&', '+', '!':
		return false
	}
	return true
}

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
	if n := h.Setting(user, network, KeyNick); n != "" {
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
	if a := s.host.Setting(user, network, KeyAccount); a != "" {
		return a
	}
	return s.desired
}

// OnUpstreamConnected identifies (holding joins) and regains the nick. A
// resumed session is only tracked: it is identified already.
func (p *Plugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	s := &session{
		host:    ev.Host,
		nick:    ev.Nick,
		desired: desiredNick(ev.Host, ev.User, ev.Network, ev.Nick),
	}
	// A session resumed by nubbe-engine is still identified: only track it
	hasPassword := !ev.Resumed && ev.Host.Setting(ev.User, ev.Network, KeyPassword) != ""
	var release func()
	if hasPassword {
		release = ev.HoldJoins()
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	key := plugin.UserNetwork{User: ev.User, Network: ev.Network}
	if old := p.sessions[key]; old != nil {
		old.stop()
	}
	p.sessions[key] = s
	if !hasPassword {
		return
	}
	s.release = release
	p.identifyLocked(ev.User, ev.Network, s)
	if s.phase != phaseFailed && s.desired != "" && !nickEqual(s.nick, s.desired) && s.host.SettingBool(ev.User, ev.Network, KeyGhost) {
		p.ghostLocked(ev.User, ev.Network, s)
	}
}

// OnUpstreamDisconnected forgets the connection state.
func (p *Plugin) OnUpstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := plugin.UserNetwork{User: ev.User, Network: ev.Network}
	if s := p.sessions[key]; s != nil {
		s.stop()
		delete(p.sessions, key)
	}
}

func (s *session) stop() {
	s.gen++
	s.ghostGen++
	s.ghostPending = false
	s.echoes = nil
	services.StopTimer(&s.timer)
	services.StopTimer(&s.ghostTimer)
	services.ReleaseJoins(&s.release)
}

func (p *Plugin) toService(user, network string, s *session, text string) bool {
	service := s.host.Setting(user, network, KeyService)
	if !validServiceNick(service) {
		s.host.Logger().Warn("nickserv: refusing to send credentials to invalid service nick", "user", user, "network", network, "service", service)
		return false
	}
	if err := s.echoes.Send(s.host, user, network, service, text, p.nowFn()); err != nil {
		s.host.Logger().Warn("nickserv: failed to message services", "user", user, "network", network, "err", err)
	}
	return true
}

func (p *Plugin) identifyLocked(user, network string, s *session) {
	password := s.host.Setting(user, network, KeyPassword)
	if password == "" {
		return
	}
	service := s.host.Setting(user, network, KeyService)
	if !validServiceNick(service) {
		p.failLocked(user, network, s, fmt.Sprintf("invalid service nick %q", service))
		return
	}
	text := "IDENTIFY " + password
	if account := s.account(user, network); account != "" {
		text = "IDENTIFY " + account + " " + password
	}
	if !p.toService(user, network, s, text) {
		p.failLocked(user, network, s, fmt.Sprintf("invalid service nick %q", service))
		return
	}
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

func (p *Plugin) releaseIfReadyLocked(s *session) {
	if s.release == nil {
		return
	}
	if s.phase == phaseIdentifying || s.ghostPending {
		return
	}
	s.release()
	s.release = nil
}

func (p *Plugin) endIdentifyLocked(s *session, ph phase) {
	s.phase = ph
	s.lastResultAt = p.nowFn()
	s.gen++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if ph == phaseFailed {
		if s.ghostTimer != nil {
			s.ghostTimer.Stop()
			s.ghostTimer = nil
		}
		s.ghostPending = false
		s.ghostGen++
	}
	p.releaseIfReadyLocked(s)
}

func (p *Plugin) failLocked(user, network string, s *session, reason string) {
	// Tell clients why before endIdentifyLocked releases the held joins.
	notice := &irc.Message{
		Prefix:  plugin.BouncerServPrefix(),
		Command: "NOTICE",
		Params:  []string{"*", "nickserv: identifying on " + network + " failed: " + reason},
	}
	if err := s.host.SendToDownstreams(user, network, notice); err != nil {
		s.host.Logger().Warn("nickserv: failed to notify clients", "user", user, "network", network, "err", err)
	}
	p.endIdentifyLocked(s, phaseFailed)
	s.lastError = reason
}

// ghostLocked asks services to disconnect whoever holds the desired nick,
// then switches to it once services confirm or after ghostDelay.
func (p *Plugin) ghostLocked(user, network string, s *session) {
	password := s.host.Setting(user, network, KeyPassword)
	if !p.toService(user, network, s, "GHOST "+s.desired+" "+password) {
		return
	}
	if s.ghostTimer != nil {
		s.ghostTimer.Stop()
	}
	s.ghostPending = true
	s.ghostGen++
	ghostGen := s.ghostGen
	desired := s.desired
	s.ghostTimer = time.AfterFunc(p.ghostDelay, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.sessions[plugin.UserNetwork{User: user, Network: network}] == s && s.ghostGen == ghostGen {
			s.ghostTimer = nil
			if s.desired == desired {
				p.reclaimLocked(user, network, s, true)
			}
			s.ghostPending = false
			p.releaseIfReadyLocked(s)
		}
	})
}

// reclaimLocked switches to the desired nick if we don't have it.
func (p *Plugin) reclaimLocked(user, network string, s *session, force bool) {
	if s.desired == "" || nickEqual(s.nick, s.desired) {
		return
	}
	now := p.nowFn()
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

func (p *Plugin) ensureSessionLocked(h plugin.Host, user, network, nick string) *session {
	key := plugin.UserNetwork{User: user, Network: network}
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
	s := &session{
		host:    h,
		nick:    nick,
		desired: desiredNick(h, user, network, nick),
	}
	p.sessions[key] = s
	return s
}

// OnUpstreamMessage tracks the identification, the nick and its holder.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.ensureSessionLocked(ev.Host, ev.User, ev.Network, ev.Nick)
	if s == nil {
		return plugin.Continue
	}
	keepnick := func() bool { return s.host.SettingBool(ev.User, ev.Network, KeyKeepNick) }

	switch msg.Command {
	case "NICK":
		if msg.Prefix == nil || len(msg.Params) == 0 {
			return plugin.Continue
		}
		if nickEqual(msg.Prefix.Name, s.nick) {
			s.nick = msg.Params[0]
			if s.pendingNick != "" && nickEqual(s.nick, s.pendingNick) {
				s.pendingNick = ""
				if s.host.Setting(ev.User, ev.Network, KeyNick) == "" {
					s.desired = s.nick
					if cur, _ := s.host.Store().Get(ev.User, ev.Network, storeNick); cur != s.nick {
						storeAsync(s.host, ev.User, ev.Network, storeNick, s.nick)
					}
				}
			}
			if nickEqual(s.nick, s.desired) && s.ghostPending {
				if s.ghostTimer != nil {
					s.ghostTimer.Stop()
					s.ghostTimer = nil
				}
				s.ghostPending = false
				s.ghostGen++
				p.releaseIfReadyLocked(s)
			}
		} else if nickEqual(msg.Prefix.Name, s.desired) && keepnick() {
			p.reclaimLocked(ev.User, ev.Network, s, false)
		}
		return plugin.Continue
	case "432", "433", "436", "437", "438": // nick error numerics
		if s.pendingNick != "" && len(msg.Params) >= 2 && nickEqual(msg.Params[1], s.pendingNick) {
			s.pendingNick = ""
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
			s.lastResultAt = p.nowFn()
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
	if nickEqual(msg.Prefix.Name, s.nick) && s.echoes.Consume(text, p.nowFn()) {
		return plugin.Drop
	}

	if !nickEqual(msg.Prefix.Name, s.host.Setting(ev.User, ev.Network, KeyService)) {
		return plugin.Continue
	}
	lower := strings.ToLower(text)
	switch {
	case containsAny(lower, successMarkers):
		if s.phase == phaseIdentifying {
			p.endIdentifyLocked(s, phaseIdentified)
		} else {
			s.phase = phaseIdentified
			s.lastResultAt = p.nowFn()
		}
	case s.phase == phaseIdentifying && containsAny(lower, failureMarkers):
		p.failLocked(ev.User, ev.Network, s, strings.TrimSpace(text))
	case s.ghostPending && containsAny(lower, ghostMarkers) && strings.Contains(ircutil.Fold(text), ircutil.Fold(s.desired)):
		if s.ghostTimer != nil {
			s.ghostTimer.Stop()
		}
		p.reclaimLocked(ev.User, ev.Network, s, true)
		s.ghostGen++
		ghostGen := s.ghostGen
		key := plugin.UserNetwork{User: ev.User, Network: ev.Network}
		s.ghostTimer = time.AfterFunc(p.ghostDelay, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.sessions[key] == s && s.ghostGen == ghostGen {
				s.ghostTimer = nil
				s.ghostPending = false
				p.releaseIfReadyLocked(s)
			}
		})
	}
	return plugin.Continue
}

// OnDownstreamMessage records a client-requested /nick so it is learned once
// the upstream server accepts it.
func (p *Plugin) OnDownstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	if msg.Command != "NICK" || len(msg.Params) == 0 || ev.Network == "" || msg.Params[0] == "" {
		return plugin.Continue
	}
	if ev.Host.Setting(ev.User, ev.Network, KeyNick) != "" {
		return plugin.Continue
	}
	nick := msg.Params[0]
	p.mu.Lock()
	if s := p.ensureSessionLocked(ev.Host, ev.User, ev.Network, ""); s != nil {
		s.pendingNick = nick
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

func (p *Plugin) cmdStatus(_ context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := plugin.NetworkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: nickserv status [-network <name>]")
	}
	h := cc.Host
	pw := "not set"
	if h.Setting(cc.User, network, KeyPassword) != "" {
		pw = "set"
	}

	p.mu.Lock()
	s := p.sessions[plugin.UserNetwork{User: cc.User, Network: network}]
	liveNick := ""
	connected := s != nil
	if !connected {
		liveNick, connected = h.UpstreamNick(cc.User, network)
	} else {
		liveNick = s.nick
	}
	desired := h.Setting(cc.User, network, KeyNick)
	if desired == "" && s != nil {
		desired = s.desired
	}
	if desired == "" {
		desired, _ = h.Store().Get(cc.User, network, storeNick)
	}
	if desired == "" {
		desired = liveNick
	}
	account := h.Setting(cc.User, network, KeyAccount)
	if account == "" {
		account = desired
	}
	var state string
	switch {
	case !connected:
		state = "not connected"
	case s != nil && s.phase == phaseIdentifying:
		state = "identifying"
	case s != nil && s.phase == phaseIdentified:
		state = "identified"
	case s != nil && s.phase == phaseFailed:
		state = "identification failed: " + s.lastError
	default:
		state = "not identified"
	}
	if connected {
		state += ", nick " + liveNick
	}
	p.mu.Unlock()

	if desired == "" {
		desired = "(unknown)"
	}
	if account == "" {
		account = "(unknown)"
	}
	cc.Reply(fmt.Sprintf("nickserv on %s: password %s, account %s, service %s, desired nick %s, ghost %s, keep-nick %s",
		network, pw, account, h.Setting(cc.User, network, KeyService), desired,
		h.Setting(cc.User, network, KeyGhost), h.Setting(cc.User, network, KeyKeepNick)))
	cc.Reply("state: " + state)
	return nil
}

func (p *Plugin) identifyNow(h plugin.Host, user, network string) (string, error) {
	if h.Setting(user, network, KeyPassword) == "" {
		return "", fmt.Errorf("no password saved for %s: set the password first", network)
	}
	if service := h.Setting(user, network, KeyService); !validServiceNick(service) {
		return "", fmt.Errorf("invalid service nick %q: must be a single nick without spaces, commas, or channel prefixes", service)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.ensureSessionLocked(h, user, network, "")
	if s == nil {
		return "", fmt.Errorf("%s is not connected", network)
	}
	p.identifyLocked(user, network, s)
	return "Identifying on " + network, nil
}

func (p *Plugin) regainNick(h plugin.Host, user, network string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.ensureSessionLocked(h, user, network, "")
	if s == nil {
		return "", fmt.Errorf("%s is not connected", network)
	}
	if n := h.Setting(user, network, KeyNick); n != "" {
		s.desired = n
	} else if s.desired == "" {
		if learned, ok := h.Store().Get(user, network, storeNick); ok && learned != "" {
			s.desired = learned
		}
	}
	if s.desired == "" {
		return "", fmt.Errorf("no desired nick configured or learned for %s", network)
	}
	if nickEqual(s.nick, s.desired) {
		return "Already using desired nick " + s.nick, nil
	}
	if h.SettingBool(user, network, KeyGhost) && h.Setting(user, network, KeyPassword) != "" {
		if service := h.Setting(user, network, KeyService); !validServiceNick(service) {
			return "", fmt.Errorf("invalid service nick %q: must be a single nick without spaces, commas, or channel prefixes", service)
		}
		p.ghostLocked(user, network, s)
		return "Requested GHOST and nick regain for " + s.desired, nil
	}
	p.reclaimLocked(user, network, s, true)
	return "Requested nick change to " + s.desired, nil
}

func (p *Plugin) cmdIdentify(_ context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := plugin.NetworkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: nickserv identify [-network <name>]")
	}
	msg, err := p.identifyNow(cc.Host, cc.User, network)
	if err != nil {
		return err
	}
	cc.Reply("nickserv: " + strings.ToLower(msg[:1]) + msg[1:])
	return nil
}

func (p *Plugin) cmdSet(ctx context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := plugin.NetworkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return fmt.Errorf("usage: nickserv set [-network <name>] <password>")
	}
	if err := cc.Host.SetSetting(ctx, cc.User, network, KeyPassword, args[0]); err != nil {
		return err
	}
	cc.Reply("nickserv: saved the password for " + network + "; it is used on the next connect (or run \"nickserv identify\")")
	return nil
}

func (p *Plugin) cmdClear(ctx context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := plugin.NetworkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: nickserv clear [-network <name>]")
	}
	if err := cc.Host.SetSetting(ctx, cc.User, network, KeyPassword, ""); err != nil {
		return err
	}
	p.mu.Lock()
	if s := p.sessions[plugin.UserNetwork{User: cc.User, Network: network}]; s != nil {
		s.echoes = nil
	}
	p.mu.Unlock()
	cc.Reply("nickserv: cleared the password for " + network)
	return nil
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeNetwork {
		return nil, nil
	}
	h := p.host.Get()
	if h == nil {
		return nil, nil
	}

	p.mu.Lock()
	s := p.sessions[plugin.UserNetwork{User: req.User, Network: req.Network}]
	liveNick := ""
	connected := s != nil
	if !connected {
		liveNick, connected = h.UpstreamNick(req.User, req.Network)
	} else {
		liveNick = s.nick
	}
	desired := h.Setting(req.User, req.Network, KeyNick)
	if desired == "" && s != nil {
		desired = s.desired
	}
	if desired == "" {
		desired, _ = h.Store().Get(req.User, req.Network, storeNick)
	}
	if desired == "" {
		desired = liveNick
	}
	account := h.Setting(req.User, req.Network, KeyAccount)
	if account == "" {
		account = desired
	}
	currentNick := "—"
	identified := "No"
	var lastResult string
	formatAt := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return " (" + t.UTC().Format(time.RFC3339) + ")"
	}
	if !connected {
		lastResult = "Not connected"
	} else {
		if liveNick != "" {
			currentNick = liveNick
		}
		switch {
		case s != nil && s.phase == phaseIdentifying:
			identified = "In progress"
			lastResult = "Identifying"
		case s != nil && s.phase == phaseIdentified:
			identified = "Yes"
			lastResult = "Identified" + formatAt(s.lastResultAt)
		case s != nil && s.phase == phaseFailed:
			lastResult = "Failed: " + s.lastError + formatAt(s.lastResultAt)
		default:
			lastResult = "Not identified"
		}
	}
	p.mu.Unlock()

	if account == "" {
		account = "—"
	}
	if desired == "" {
		desired = "—"
	}

	return []plugin.Panel{{
		Key:     "status",
		Title:   "Status",
		Columns: []string{"Account", "Desired nick", "Current nick", "Identified", "Last result"},
		Rows: []plugin.PanelRow{{
			Cells: []string{account, desired, currentNick, identified, lastResult},
		}},
	}}, nil
}

// Actions implements plugin.ActionProvider.
func (p *Plugin) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "identify",
			Label: "Identify now",
			Help:  "Send IDENTIFY to NickServ on this network now.",
			Scope: plugin.ScopeNetwork,
		},
		{
			Key:   "regain",
			Label: "Regain nick",
			Help:  "Switch back to your desired nick (using GHOST first if enabled and a password is set).",
			Scope: plugin.ScopeNetwork,
		},
	}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(_ context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	h := p.host.Get()
	if h == nil {
		return nil, plugin.ErrNotInitialized
	}
	switch key {
	case "identify":
		msg, err := p.identifyNow(h, req.User, req.Network)
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "regain":
		msg, err := p.regainNick(h, req.User, req.Network)
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}
