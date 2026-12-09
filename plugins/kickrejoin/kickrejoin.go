// Package kickrejoin provides an opt-in Nubbe plugin that automatically
// rejoins a channel after you are kicked, using a configurable delay and
// maximum consecutive attempt limit.
package kickrejoin

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const (
	pluginName = "kickrejoin"

	KeyDelay       = "delay"
	KeyMaxAttempts = "max-attempts"
	KeyChannels    = "channels"

	defaultDelaySecs   = 5
	minDelaySecs       = 1
	maxDelaySecs       = 300
	defaultMaxAttempts = 3
	maxMaxAttempts     = 20
)

var bouncerPrefix = &irc.Prefix{
	Name: "BouncerServ",
	User: "BouncerServ",
	Host: "BouncerServ",
}

func init() {
	plugin.Register(New)
}

type netKey struct {
	user, network string
}

type chanKey struct {
	user, network, channel string // folded channel
}

type rejoinState struct {
	channel  string
	attempts int
	state    string // "pending", "rejoined", "gave up", "blocked"
	lastKick time.Time
	timer    *time.Timer
	timerGen uint64
}

// Plugin automatically rejoins channels after the user is kicked.
type Plugin struct {
	nowFn       func() time.Time
	delayUnitFn func(int) time.Duration

	mu     sync.Mutex
	ctx    context.Context
	host   plugin.Host
	nicks  map[netKey]string
	states map[chanKey]*rejoinState
}

var (
	_ plugin.Plugin              = (*Plugin)(nil)
	_ plugin.Describer           = (*Plugin)(nil)
	_ plugin.OptIn               = (*Plugin)(nil)
	_ plugin.SettingsProvider    = (*Plugin)(nil)
	_ plugin.Initializer         = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook = (*Plugin)(nil)
	_ plugin.ConnectionHook      = (*Plugin)(nil)
	_ plugin.PanelProvider       = (*Plugin)(nil)
)

// New returns a new kickrejoin plugin instance.
func New() plugin.Plugin {
	return &Plugin{
		nowFn:  time.Now,
		nicks:  make(map[netKey]string),
		states: make(map[chanKey]*rejoinState),
	}
}

func (p *Plugin) Name() string { return pluginName }
func (p *Plugin) OptIn() bool  { return true }

func (p *Plugin) Description() string {
	return "Automatically rejoins channels after you are kicked, with a configurable delay and attempt limit."
}

func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{
			Key:     KeyDelay,
			Label:   "Rejoin delay (seconds)",
			Help:    "Seconds to wait after being kicked before attempting to rejoin (1-300).",
			Type:    plugin.SettingNumber,
			Scope:   plugin.ScopeNetwork,
			Default: strconv.Itoa(defaultDelaySecs),
		},
		{
			Key:     KeyMaxAttempts,
			Label:   "Maximum consecutive attempts",
			Help:    "Stop trying to rejoin the same channel after this many consecutive kicks (1-20; resets on successful join).",
			Type:    plugin.SettingNumber,
			Scope:   plugin.ScopeNetwork,
			Default: strconv.Itoa(defaultMaxAttempts),
		},
		{
			Key:   KeyChannels,
			Label: "Channels (optional)",
			Help:  "Only auto-rejoin these channels (one per line, * and ? wildcards; empty means all channels on this network).",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeNetwork,
		},
	}
}

func (p *Plugin) Init(ctx context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.ctx = ctx
	p.host = host
	if p.nicks == nil {
		p.nicks = make(map[netKey]string)
	}
	if p.states == nil {
		p.states = make(map[chanKey]*rejoinState)
	}
	p.mu.Unlock()

	go func() {
		<-ctx.Done()
		p.mu.Lock()
		for k, st := range p.states {
			if st.timer != nil {
				st.timer.Stop()
				st.timer = nil
			}
			delete(p.states, k)
		}
		p.mu.Unlock()
	}()
	return nil
}

func (p *Plugin) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func (p *Plugin) delayDuration(secs int) time.Duration {
	if p.delayUnitFn != nil {
		return p.delayUnitFn(secs)
	}
	return time.Duration(secs) * time.Second
}

func (p *Plugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil || ev.Nick == "" {
		return
	}
	p.mu.Lock()
	p.nicks[netKey{ev.User, ev.Network}] = ev.Nick
	p.mu.Unlock()
}

func (p *Plugin) OnUpstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil {
		return
	}
	p.mu.Lock()
	delete(p.nicks, netKey{ev.User, ev.Network})
	for k, st := range p.states {
		if k.user == ev.User && k.network == ev.Network {
			if st.timer != nil {
				st.timer.Stop()
				st.timer = nil
			}
			delete(p.states, k)
		}
	}
	p.mu.Unlock()
}

func (p *Plugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *Plugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

func (p *Plugin) ownNick(ev *plugin.MessageEvent) string {
	if ev.Nick != "" {
		return ev.Nick
	}
	p.mu.Lock()
	n := p.nicks[netKey{ev.User, ev.Network}]
	p.mu.Unlock()
	if n == "" && ev.Host != nil {
		n, _ = ev.Host.UpstreamNick(ev.User, ev.Network)
	}
	return n
}

func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev == nil || ev.Msg == nil || ev.Host == nil || ev.Network == "" {
		return plugin.Continue
	}
	msg := ev.Msg
	switch msg.Command {
	case "NICK":
		if msg.Prefix != nil && len(msg.Params) >= 1 && msg.Params[0] != "" {
			own := p.ownNick(ev)
			if own != "" && foldEqual(own, msg.Prefix.Name) {
				p.mu.Lock()
				p.nicks[netKey{ev.User, ev.Network}] = msg.Params[0]
				p.mu.Unlock()
			}
		}
	case "JOIN":
		if msg.Prefix != nil && len(msg.Params) >= 1 && msg.Params[0] != "" {
			own := p.ownNick(ev)
			if own != "" && foldEqual(own, msg.Prefix.Name) {
				ck := chanKey{ev.User, ev.Network, fold(msg.Params[0])}
				p.mu.Lock()
				if st := p.states[ck]; st != nil {
					if st.timer != nil {
						st.timer.Stop()
						st.timer = nil
					}
					delete(p.states, ck)
				}
				p.mu.Unlock()
			}
		}
	case "471", "473", "474", "475":
		// ERR_CHANNELISFULL, ERR_INVITEONLYCHAN, ERR_BANNEDFROMCHAN, ERR_BADCHANNELKEY
		if len(msg.Params) >= 2 && msg.Params[1] != "" {
			ck := chanKey{ev.User, ev.Network, fold(msg.Params[1])}
			p.mu.Lock()
			if st := p.states[ck]; st != nil {
				if st.timer != nil {
					st.timer.Stop()
					st.timer = nil
				}
				st.state = "blocked"
			}
			p.mu.Unlock()
		}
	case "KICK":
		p.handleKick(ev)
	}
	return plugin.Continue
}

func (p *Plugin) handleKick(ev *plugin.MessageEvent) {
	msg := ev.Msg
	if len(msg.Params) < 2 || msg.Params[0] == "" || msg.Params[1] == "" {
		return
	}
	own := p.ownNick(ev)
	if own == "" || !foldEqual(own, msg.Params[1]) {
		return
	}
	channel := msg.Params[0]
	if !channelAllowed(channel, ev.Host.Setting(ev.User, ev.Network, KeyChannels)) {
		return
	}

	delaySecs := parseIntClamped(ev.Host.Setting(ev.User, ev.Network, KeyDelay), defaultDelaySecs, minDelaySecs, maxDelaySecs)
	maxAttempts := parseIntClamped(ev.Host.Setting(ev.User, ev.Network, KeyMaxAttempts), defaultMaxAttempts, 1, maxMaxAttempts)

	ck := chanKey{ev.User, ev.Network, fold(channel)}
	now := p.now().UTC()

	p.mu.Lock()
	if p.ctx != nil && p.ctx.Err() != nil {
		p.mu.Unlock()
		return
	}
	st := p.states[ck]
	if st == nil {
		st = &rejoinState{channel: channel}
		p.states[ck] = st
	}
	st.channel = channel
	st.lastKick = now
	if st.timer != nil {
		st.timer.Stop()
		st.timer = nil
	}
	st.attempts++
	attempts := st.attempts
	if attempts > maxAttempts {
		st.state = "gave up"
		p.mu.Unlock()
		_ = ev.Host.SendToDownstreams(ev.User, ev.Network, &irc.Message{
			Prefix:  bouncerPrefix.Copy(),
			Command: "NOTICE",
			Params:  []string{"*", fmt.Sprintf("kickrejoin: gave up rejoining %s after %d attempts", channel, maxAttempts)},
		})
		return
	}

	st.state = "rejoining"
	st.timerGen++
	gen := st.timerGen
	user, network := ev.User, ev.Network
	host := ev.Host
	st.timer = time.AfterFunc(p.delayDuration(delaySecs), func() {
		p.mu.Lock()
		cur := p.states[ck]
		ctxDone := p.ctx != nil && p.ctx.Err() != nil
		valid := cur != nil && cur.timerGen == gen
		if valid {
			cur.timer = nil
		}
		p.mu.Unlock()
		if ctxDone || !valid || !host.Enabled(user, network) {
			return
		}
		_ = host.SendToUpstream(user, network, &irc.Message{
			Command: "JOIN",
			Params:  []string{channel},
		})
	})
	p.mu.Unlock()
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeNetwork {
		return nil, nil
	}
	type rowData struct {
		channel  string
		attempts int
		state    string
		lastKick time.Time
	}
	p.mu.Lock()
	var items []rowData
	for ck, st := range p.states {
		if ck.user == req.User && ck.network == req.Network {
			items = append(items, rowData{
				channel:  st.channel,
				attempts: st.attempts,
				state:    st.state,
				lastKick: st.lastKick,
			})
		}
	}
	p.mu.Unlock()

	slices.SortFunc(items, func(a, b rowData) int {
		return strings.Compare(fold(a.channel), fold(b.channel))
	})

	rows := make([]plugin.PanelRow, 0, len(items))
	for _, it := range items {
		rows = append(rows, plugin.PanelRow{
			Cells: []string{
				it.channel,
				strconv.Itoa(it.attempts),
				it.state,
				it.lastKick.UTC().Format(time.RFC3339),
			},
		})
	}
	return []plugin.Panel{{
		Key:     "status",
		Title:   "Rejoin status",
		Help:    "Channels with active or recently exhausted kick-rejoin attempts (resets on successful join).",
		Columns: []string{"Channel", "Attempts", "State", "Last kick"},
		Rows:    rows,
		Empty:   "No recent kick-rejoin activity on this network.",
	}}, nil
}

func parseIntClamped(raw string, def, minVal, maxVal int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return def
	}
	if n < minVal {
		return minVal
	}
	if n > maxVal {
		return maxVal
	}
	return n
}

func channelAllowed(ch, filterRaw string) bool {
	var pats []string
	for _, l := range strings.Split(strings.ReplaceAll(filterRaw, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			pats = append(pats, l)
		}
	}
	if len(pats) == 0 {
		return true
	}
	folded := fold(ch)
	for _, pat := range pats {
		if globMatch(fold(pat), folded) {
			return true
		}
	}
	return false
}

func globMatch(pattern, s string) bool {
	px, sx := 0, 0
	starPx, starSx := -1, 0
	for sx < len(s) {
		switch {
		case px < len(pattern) && pattern[px] == '*':
			starPx, starSx = px, sx
			px++
		case px < len(pattern) && (pattern[px] == '?' || pattern[px] == s[sx]):
			px++
			sx++
		case starPx >= 0:
			starSx++
			px, sx = starPx+1, starSx
		default:
			return false
		}
	}
	for px < len(pattern) && pattern[px] == '*' {
		px++
	}
	return px == len(pattern)
}

func fold(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		case r == '[':
			return '{'
		case r == ']':
			return '}'
		case r == '\\':
			return '|'
		case r == '~':
			return '^'
		}
		return r
	}, s)
}

func foldEqual(a, b string) bool {
	return fold(a) == fold(b)
}
