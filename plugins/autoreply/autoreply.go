// Package autoreply implements a Nubbe plugin that sends a one-time NOTICE
// auto-reply to incoming private PRIVMSGs while the user is detached (or
// always, if configured).
//
// Nubbe already manages IRC AWAY status automatically when no client is
// connected; this plugin handles only the auto-reply behaviour, resetting the
// per-sender "already replied" set whenever a client connects to that network.
package autoreply

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const (
	pluginName        = "autoreply"
	defaultRateLimit  = 5
	defaultRateWindow = time.Minute
	maxRepliedPerNet  = 1024
)

var ignoredSenders = map[string]struct{}{
	"nickserv":      {},
	"chanserv":      {},
	"memoserv":      {},
	"hostserv":      {},
	"operserv":      {},
	"botserv":       {},
	"global":        {},
	"globalnoticer": {},
	"authserv":      {},
	"statserv":      {},
	"infoserv":      {},
	"helpserv":      {},
	"saslserv":      {},
	"bouncerserv":   {},
	"alis":          {},
	"gameserv":      {},
	"groupserv":     {},
	"projectserv":   {},
	"rootserv":      {},
	"seenserv":      {},
	"userserv":      {},
	"q":             {},
	"x":             {},
	"s":             {},
	"l":             {},
	"c":             {},
	"o":             {},
	"w":             {},
}

func init() {
	plugin.Register(New)
}

type userNet struct {
	user    string
	network string
}

type repliedEntry struct {
	nick string
	at   time.Time
}

// Plugin sends one-time NOTICE auto-replies to private PRIVMSGs.
type Plugin struct {
	// Tunables (overridable in package tests).
	rateLimit  int
	rateWindow time.Duration
	maxReplied int
	nowFn      func() time.Time

	mu      sync.Mutex
	nicks   map[userNet]string
	replied map[userNet]map[string]repliedEntry
	sentAt  map[userNet][]time.Time
}

var (
	_ plugin.Plugin              = (*Plugin)(nil)
	_ plugin.Describer           = (*Plugin)(nil)
	_ plugin.SettingsProvider    = (*Plugin)(nil)
	_ plugin.ConnectionHook      = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook = (*Plugin)(nil)
	_ plugin.PanelProvider       = (*Plugin)(nil)
	_ plugin.ActionProvider      = (*Plugin)(nil)
)

// New returns a new autoreply plugin instance.
func New() plugin.Plugin {
	return &Plugin{
		rateLimit:  defaultRateLimit,
		rateWindow: defaultRateWindow,
		maxReplied: maxRepliedPerNet,
		nowFn:      time.Now,
		nicks:      make(map[userNet]string),
		replied:    make(map[userNet]map[string]repliedEntry),
		sentAt:     make(map[userNet][]time.Time),
	}
}

// Name returns "autoreply".
func (p *Plugin) Name() string { return pluginName }

// Description returns a one-line description for UIs.
func (p *Plugin) Description() string {
	return "Send a one-time NOTICE auto-reply to private messages while detached."
}

// Settings declares the per-network and user-wide auto-reply settings.
func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{
			Key:   "message",
			Label: "Auto-reply message (network)",
			Help:  "NOTICE text sent once per sender on private messages for this network (overrides default-message).",
			Type:  plugin.SettingText,
			Scope: plugin.ScopeNetwork,
		},
		{
			Key:   "default-message",
			Label: "Default auto-reply message",
			Help:  "Fallback NOTICE text used on networks where 'message' is empty (leave empty to disable).",
			Type:  plugin.SettingText,
			Scope: plugin.ScopeUser,
		},
		{
			Key:     "only-detached",
			Label:   "Only when detached",
			Help:    "Only send auto-replies while no client is connected to the network.",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeUser,
			Default: "true",
		},
	}
}

// OnUpstreamConnected records the user's current nick on the network.
func (p *Plugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil || ev.User == "" || ev.Network == "" {
		return
	}
	p.mu.Lock()
	if ev.Nick != "" {
		p.nicks[userNet{ev.User, ev.Network}] = ev.Nick
	}
	p.mu.Unlock()
}

// OnUpstreamDisconnected clears ephemeral per-connection state for the network.
func (p *Plugin) OnUpstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil || ev.User == "" || ev.Network == "" {
		return
	}
	key := userNet{ev.User, ev.Network}
	p.mu.Lock()
	delete(p.nicks, key)
	delete(p.replied, key)
	delete(p.sentAt, key)
	p.mu.Unlock()
}

// OnDownstreamConnected resets the "already replied" sender set for that
// network so the next away period starts fresh.
func (p *Plugin) OnDownstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil || ev.User == "" || ev.Network == "" {
		return
	}
	p.resetReplied(ev.User, ev.Network)
}

func (p *Plugin) resetReplied(user, network string) {
	p.mu.Lock()
	delete(p.replied, userNet{user, network})
	p.mu.Unlock()
}

func (p *Plugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

// OnUpstreamMessage tracks nick changes and sends a one-time NOTICE reply to
// qualifying private PRIVMSG messages.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev == nil || ev.Msg == nil || ev.Host == nil {
		return plugin.Continue
	}

	cmd := strings.ToUpper(ev.Msg.Command)
	switch cmd {
	case "NICK":
		p.handleNickChange(ev)
		return plugin.Continue
	case "001":
		if len(ev.Msg.Params) >= 1 && ev.Msg.Params[0] != "" {
			key := userNet{ev.User, ev.Network}
			p.mu.Lock()
			if p.nicks[key] == "" {
				p.nicks[key] = ev.Msg.Params[0]
			}
			p.mu.Unlock()
		}
		return plugin.Continue
	case "PRIVMSG":
	default:
		// Never reply to NOTICE or other commands to avoid auto-reply loops.
		return plugin.Continue
	}

	if len(ev.Msg.Params) < 2 || ev.Msg.Prefix == nil || ev.Msg.Prefix.Name == "" {
		return plugin.Continue
	}

	sender := ev.Msg.Prefix.Name
	target := ev.Msg.Params[0]
	text := ev.Msg.Params[1]

	// Ignore CTCP messages (including VERSION, PING, ACTION, DCC, etc.).
	if strings.HasPrefix(text, "\x01") {
		return plugin.Continue
	}

	// Ignore servers, bouncer/ZNC pseudo-nicks, and well-known service nicks.
	if isIgnoredSender(sender) {
		return plugin.Continue
	}

	key := userNet{ev.User, ev.Network}
	curNick := ev.Nick
	if curNick == "" {
		p.mu.Lock()
		curNick = p.nicks[key]
		p.mu.Unlock()
	}
	if curNick == "" {
		curNick, _ = ev.Host.UpstreamNick(ev.User, ev.Network)
	}

	if curNick == "" {
		return plugin.Continue
	}
	// Only reply to private messages addressed to our own nick, never channels.
	if !strings.EqualFold(target, curNick) {
		return plugin.Continue
	}
	// Ignore own messages (self-echo).
	if strings.EqualFold(sender, curNick) {
		return plugin.Continue
	}

	// Check detached requirement.
	if ev.Host.Setting(ev.User, ev.Network, "only-detached") != "false" {
		if ev.Host.ClientCount(ev.User, ev.Network) > 0 {
			return plugin.Continue
		}
	}

	// Resolve effective reply message: network setting, else user fallback.
	replyText := strings.TrimSpace(ev.Host.Setting(ev.User, ev.Network, "message"))
	if replyText == "" {
		replyText = strings.TrimSpace(ev.Host.Setting(ev.User, ev.Network, "default-message"))
	}
	if replyText == "" {
		return plugin.Continue
	}
	replyText = strings.NewReplacer("\r", " ", "\n", " ").Replace(replyText)

	senderKey := strings.ToLower(sender)
	now := p.now()

	p.mu.Lock()
	seen := p.replied[key]
	if _, already := seen[senderKey]; already {
		p.mu.Unlock()
		return plugin.Continue
	}
	if !p.allowRateLocked(key, now) {
		p.mu.Unlock()
		return plugin.Continue
	}
	if seen == nil {
		seen = make(map[string]repliedEntry)
		p.replied[key] = seen
	}
	capLimit := p.maxReplied
	if capLimit <= 0 {
		capLimit = maxRepliedPerNet
	}
	if len(seen) >= capLimit {
		var oldestKey string
		var oldestAt time.Time
		for k, e := range seen {
			if oldestKey == "" || e.at.Before(oldestAt) || (e.at.Equal(oldestAt) && k < oldestKey) {
				oldestKey = k
				oldestAt = e.at
			}
		}
		if oldestKey != "" {
			delete(seen, oldestKey)
		}
	}
	seen[senderKey] = repliedEntry{nick: sender, at: now.UTC()}
	p.sentAt[key] = append(p.sentAt[key], now)
	p.mu.Unlock()

	notice := &irc.Message{
		Command: "NOTICE",
		Params:  []string{sender, replyText},
	}
	if err := ev.Host.SendToUpstream(ev.User, ev.Network, notice); err != nil {
		if logger := ev.Host.Logger(); logger != nil {
			logger.Warn("autoreply: failed to send NOTICE",
				"user", ev.User,
				"network", ev.Network,
				"err", err,
			)
		}
	}

	return plugin.Continue
}

func (p *Plugin) handleNickChange(ev *plugin.MessageEvent) {
	if ev.Msg.Prefix == nil || len(ev.Msg.Params) < 1 || ev.Msg.Params[0] == "" {
		return
	}
	key := userNet{ev.User, ev.Network}
	p.mu.Lock()
	cur := p.nicks[key]
	if cur == "" {
		cur = ev.Nick
	}
	if cur != "" && strings.EqualFold(cur, ev.Msg.Prefix.Name) {
		p.nicks[key] = ev.Msg.Params[0]
	}
	p.mu.Unlock()
}

func (p *Plugin) allowRateLocked(key userNet, now time.Time) bool {
	if p.rateLimit <= 0 {
		return false
	}
	cutoff := now.Add(-p.rateWindow)
	ts := p.sentAt[key]
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	if i > 0 {
		ts = ts[i:]
		p.sentAt[key] = ts
	}
	return len(ts) < p.rateLimit
}

func (p *Plugin) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func isIgnoredSender(nick string) bool {
	if nick == "" || strings.HasPrefix(nick, "*") || strings.Contains(nick, ".") {
		return true
	}
	_, ok := ignoredSenders[strings.ToLower(nick)]
	return ok
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeNetwork {
		return nil, nil
	}
	p.mu.Lock()
	seen := p.replied[userNet{req.User, req.Network}]
	entries := make([]repliedEntry, 0, len(seen))
	for _, e := range seen {
		entries = append(entries, e)
	}
	p.mu.Unlock()

	slices.SortFunc(entries, func(a, b repliedEntry) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return cmp.Compare(strings.ToLower(a.nick), strings.ToLower(b.nick))
	})

	rows := make([]plugin.PanelRow, 0, len(entries))
	for _, e := range entries {
		rows = append(rows, plugin.PanelRow{
			Cells: []string{e.nick, e.at.UTC().Format(time.RFC3339)},
		})
	}
	return []plugin.Panel{{
		Key:     "replied",
		Title:   "Replied this away period",
		Columns: []string{"Nick", "Time"},
		Rows:    rows,
		Empty:   "No auto-replies sent in this away period.",
	}}, nil
}

// Actions implements plugin.ActionProvider.
func (p *Plugin) Actions() []plugin.Action {
	return []plugin.Action{{
		Key:   "reset",
		Label: "Reset",
		Help:  "Clear the list of nicks already replied to during this away period.",
		Scope: plugin.ScopeNetwork,
	}}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(_ context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	switch key {
	case "reset":
		p.resetReplied(req.User, req.Network)
		return &plugin.ActionResult{Message: "Cleared auto-reply history for " + req.Network}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}
