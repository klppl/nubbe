// Package flooddetach provides an opt-in Nubbe plugin that detects channel
// message floods and temporarily stops forwarding messages from the flooding
// channel to downstream clients while keeping the bouncer joined upstream.
//
// When the flood subsides (or when the user manually runs "flooddetach
// reattach"), forwarding resumes and BouncerServ reports how many messages
// were suppressed.
package flooddetach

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
	pluginName = "flooddetach"

	KeyLines    = "lines"
	KeyWindow   = "window"
	KeyDuration = "duration"
	KeyExclude  = "exclude"

	defaultLines    = 20
	minLines        = 5
	maxLines        = 500
	defaultWindow   = 5
	minWindow       = 1
	maxWindow       = 60
	defaultDuration = 60
	minDuration     = 5
	maxDuration     = 3600

	maxTrackedChannels = 1024
	stdChannelTypes    = "#&!+"
)

var bouncerPrefix = &irc.Prefix{
	Name: "BouncerServ",
	User: "BouncerServ",
	Host: "BouncerServ",
}

func init() {
	plugin.Register(New)
}

type chanKey struct {
	user, network, channel string // folded channel
}

type chanState struct {
	channel    string
	timestamps []time.Time
	paused     bool
	until      time.Time
	suppressed int
	timer      *time.Timer
	timerGen   uint64
}

// Plugin suppresses downstream delivery for flooding channels until they calm down.
type Plugin struct {
	nowFn    func() time.Time
	unitFn   func(int) time.Duration // converts setting seconds to time.Duration; overridable in tests
	mu       sync.Mutex
	ctx      context.Context
	host     plugin.Host
	channels map[chanKey]*chanState
	paused   sync.Map // chanKey -> struct{}; mutation requires mu
}

var (
	_ plugin.Plugin              = (*Plugin)(nil)
	_ plugin.Describer           = (*Plugin)(nil)
	_ plugin.OptIn               = (*Plugin)(nil)
	_ plugin.SettingsProvider    = (*Plugin)(nil)
	_ plugin.Initializer         = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook = (*Plugin)(nil)
	_ plugin.DownstreamSendHook  = (*Plugin)(nil)
	_ plugin.ConnectionHook      = (*Plugin)(nil)
	_ plugin.CommandProvider     = (*Plugin)(nil)
	_ plugin.PanelProvider       = (*Plugin)(nil)
	_ plugin.ActionProvider      = (*Plugin)(nil)
)

// New returns a new flooddetach plugin instance.
func New() plugin.Plugin {
	return &Plugin{
		nowFn:    time.Now,
		channels: make(map[chanKey]*chanState),
	}
}

func (p *Plugin) Name() string { return pluginName }
func (p *Plugin) OptIn() bool  { return true }

func (p *Plugin) Description() string {
	return "Temporarily pauses forwarding messages from flooding channels to your clients until traffic calms down."
}

func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{
			Key:     KeyLines,
			Label:   "Flood threshold (messages)",
			Help:    "Number of channel messages within the window that triggers flood protection (5-500).",
			Type:    plugin.SettingNumber,
			Scope:   plugin.ScopeNetwork,
			Default: strconv.Itoa(defaultLines),
		},
		{
			Key:     KeyWindow,
			Label:   "Window (seconds)",
			Help:    "Sliding time window in seconds over which messages are counted (1-60).",
			Type:    plugin.SettingNumber,
			Scope:   plugin.ScopeNetwork,
			Default: strconv.Itoa(defaultWindow),
		},
		{
			Key:     KeyDuration,
			Label:   "Pause duration (seconds)",
			Help:    "Seconds to hold back a flooding channel's messages (extends automatically if the flood continues; 5-3600).",
			Type:    plugin.SettingNumber,
			Scope:   plugin.ScopeNetwork,
			Default: strconv.Itoa(defaultDuration),
		},
		{
			Key:   KeyExclude,
			Label: "Excluded channels",
			Help:  "Channels exempt from flood protection (one per line, * and ? wildcards).",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeNetwork,
		},
	}
}

func (p *Plugin) Init(ctx context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.ctx = ctx
	p.host = host
	if p.channels == nil {
		p.channels = make(map[chanKey]*chanState)
	}
	p.mu.Unlock()

	go func() {
		<-ctx.Done()
		p.mu.Lock()
		for k, st := range p.channels {
			if st.timer != nil {
				st.timer.Stop()
				st.timer = nil
			}
			p.deleteChannelLocked(k)
		}
		p.mu.Unlock()
	}()
	return nil
}

func (p *Plugin) getHost() plugin.Host {
	p.mu.Lock()
	h := p.host
	p.mu.Unlock()
	return h
}

func (p *Plugin) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}

func (p *Plugin) secsToDuration(secs int) time.Duration {
	if p.unitFn != nil {
		return p.unitFn(secs)
	}
	return time.Duration(secs) * time.Second
}

func (p *Plugin) OnUpstreamConnected(context.Context, *plugin.ConnEvent)      {}
func (p *Plugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *Plugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

func (p *Plugin) OnUpstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil {
		return
	}
	p.mu.Lock()
	for k, st := range p.channels {
		if k.user == ev.User && k.network == ev.Network {
			if st.timer != nil {
				st.timer.Stop()
				st.timer = nil
			}
			p.deleteChannelLocked(k)
		}
	}
	p.mu.Unlock()
}

// OnUpstreamMessage tracks incoming channel message rates and engages flood
// protection when a channel exceeds the configured threshold.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev == nil || ev.Msg == nil || ev.Host == nil || ev.Network == "" {
		return plugin.Continue
	}
	msg := ev.Msg
	switch msg.Command {
	case "PRIVMSG", "NOTICE", "TAGMSG":
	default:
		return plugin.Continue
	}
	if len(msg.Params) < 1 {
		return plugin.Continue
	}
	// Never count our own echoed messages.
	if ev.Nick != "" && msg.Prefix != nil && foldEqual(ev.Nick, msg.Prefix.Name) {
		return plugin.Continue
	}
	ch, ok := extractChannel(msg.Params[0], ev.ChannelTypes, ev.StatusMsg)
	if !ok {
		return plugin.Continue
	}
	if channelExcluded(ch, ev.Host.Setting(ev.User, ev.Network, KeyExclude)) {
		return plugin.Continue
	}

	lines := parseIntClamped(ev.Host.Setting(ev.User, ev.Network, KeyLines), defaultLines, minLines, maxLines)
	windowSecs := parseIntClamped(ev.Host.Setting(ev.User, ev.Network, KeyWindow), defaultWindow, minWindow, maxWindow)
	durSecs := parseIntClamped(ev.Host.Setting(ev.User, ev.Network, KeyDuration), defaultDuration, minDuration, maxDuration)

	window := p.secsToDuration(windowSecs)
	pauseDur := p.secsToDuration(durSecs)
	now := p.now()
	cutoff := now.Add(-window)

	ck := chanKey{ev.User, ev.Network, fold(ch)}
	var notifyText string

	p.mu.Lock()
	st := p.channels[ck]
	if st == nil {
		if len(p.channels) >= maxTrackedChannels {
			p.pruneNonPausedLocked(cutoff)
		}
		st = &chanState{channel: ch}
		p.channels[ck] = st
	}
	st.channel = ch
	st.timestamps = pruneTimestamps(st.timestamps, cutoff)
	st.timestamps = append(st.timestamps, now)

	if !st.paused && len(st.timestamps) >= lines {
		st.paused = true
		p.paused.Store(ck, struct{}{})
		st.until = now.Add(pauseDur)
		st.suppressed = 0
		p.armResumeTimerLocked(ck, st, ev.Host, pauseDur)
		notifyText = fmt.Sprintf(
			"flooddetach: %s is flooding (%d messages in %ds); pausing delivery for %ds (use \"flooddetach reattach %s\" to resume early)",
			ch, len(st.timestamps), windowSecs, durSecs, ch,
		)
	}
	p.mu.Unlock()

	if notifyText != "" {
		_ = ev.Host.SendToDownstreams(ev.User, ev.Network, &irc.Message{
			Prefix:  bouncerPrefix.Copy(),
			Command: "NOTICE",
			Params:  []string{"*", notifyText},
		})
	}
	return plugin.Continue
}

// OnDownstreamSend drops live channel messages bound for downstream clients
// while the channel is flood-paused (chathistory batches are preserved).
func (p *Plugin) OnDownstreamSend(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	if ev == nil || ev.Msg == nil || ev.Network == "" {
		return plugin.Continue
	}
	msg := ev.Msg
	switch msg.Command {
	case "PRIVMSG", "NOTICE", "TAGMSG":
	default:
		return plugin.Continue
	}
	if len(msg.Params) < 1 {
		return plugin.Continue
	}
	// Do not interfere with explicit chathistory/playback batches.
	if msg.Tags != nil {
		if _, inBatch := msg.Tags["batch"]; inBatch {
			return plugin.Continue
		}
	}
	// Never suppress BouncerServ notices.
	if msg.Prefix != nil && strings.EqualFold(msg.Prefix.Name, "BouncerServ") {
		return plugin.Continue
	}
	ch, ok := extractChannel(msg.Params[0], ev.ChannelTypes, ev.StatusMsg)
	if !ok {
		return plugin.Continue
	}

	ck := chanKey{ev.User, ev.Network, fold(ch)}
	if _, paused := p.paused.Load(ck); !paused {
		return plugin.Continue
	}
	p.mu.Lock()
	st := p.channels[ck]
	if st == nil || !st.paused {
		p.mu.Unlock()
		return plugin.Continue
	}
	st.suppressed++
	p.mu.Unlock()
	return plugin.Drop
}

func (p *Plugin) armResumeTimerLocked(ck chanKey, st *chanState, host plugin.Host, d time.Duration) {
	if st.timer != nil {
		st.timer.Stop()
	}
	st.timerGen++
	gen := st.timerGen
	st.timer = time.AfterFunc(d, func() {
		p.checkResume(ck, gen, host)
	})
}

func (p *Plugin) checkResume(ck chanKey, gen uint64, host plugin.Host) {
	var notifyText string
	now := p.now()

	p.mu.Lock()
	if p.ctx != nil && p.ctx.Err() != nil {
		p.mu.Unlock()
		return
	}
	st := p.channels[ck]
	if st == nil || !st.paused || st.timerGen != gen {
		p.mu.Unlock()
		return
	}
	lines := parseIntClamped(host.Setting(ck.user, ck.network, KeyLines), defaultLines, minLines, maxLines)
	windowSecs := parseIntClamped(host.Setting(ck.user, ck.network, KeyWindow), defaultWindow, minWindow, maxWindow)
	durSecs := parseIntClamped(host.Setting(ck.user, ck.network, KeyDuration), defaultDuration, minDuration, maxDuration)

	window := p.secsToDuration(windowSecs)
	st.timestamps = pruneTimestamps(st.timestamps, now.Add(-window))
	if len(st.timestamps) >= lines && host.Enabled(ck.user, ck.network) {
		// Channel is still actively flooding; extend the pause.
		pauseDur := p.secsToDuration(durSecs)
		st.until = now.Add(pauseDur)
		p.armResumeTimerLocked(ck, st, host, pauseDur)
		p.mu.Unlock()
		return
	}

	ch := st.channel
	suppressed := st.suppressed
	st.timer = nil
	st.suppressed = 0
	p.deleteChannelLocked(ck)
	p.mu.Unlock()

	if host.Enabled(ck.user, ck.network) {
		notifyText = fmt.Sprintf("flooddetach: resumed %s (suppressed %d messages)", ch, suppressed)
		_ = host.SendToDownstreams(ck.user, ck.network, &irc.Message{
			Prefix:  bouncerPrefix.Copy(),
			Command: "NOTICE",
			Params:  []string{"*", notifyText},
		})
	}
}

func (p *Plugin) deleteChannelLocked(key chanKey) {
	if st := p.channels[key]; st != nil && st.paused {
		p.paused.Delete(key)
	}
	delete(p.channels, key)
}

func (p *Plugin) pruneNonPausedLocked(cutoff time.Time) {
	for k, st := range p.channels {
		if st.paused {
			continue
		}
		st.timestamps = pruneTimestamps(st.timestamps, cutoff)
		if len(st.timestamps) == 0 {
			p.deleteChannelLocked(k)
		}
	}
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return ts
	}
	return ts[i:]
}

func (p *Plugin) reattach(host plugin.Host, user, network, target string) (string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", fmt.Errorf("channel name or 'all' is required")
	}

	type resumed struct {
		channel    string
		suppressed int
	}
	var done []resumed

	p.mu.Lock()
	if strings.EqualFold(target, "all") {
		for ck, st := range p.channels {
			if ck.user == user && ck.network == network && st.paused {
				if st.timer != nil {
					st.timer.Stop()
					st.timer = nil
				}
				done = append(done, resumed{channel: st.channel, suppressed: st.suppressed})
				p.deleteChannelLocked(ck)
			}
		}
	} else {
		ck := chanKey{user, network, fold(target)}
		if st := p.channels[ck]; st != nil && st.paused {
			if st.timer != nil {
				st.timer.Stop()
				st.timer = nil
			}
			done = append(done, resumed{channel: st.channel, suppressed: st.suppressed})
			p.deleteChannelLocked(ck)
		}
	}
	p.mu.Unlock()

	if len(done) == 0 {
		if strings.EqualFold(target, "all") {
			return "", fmt.Errorf("no channels are currently flood-paused on %s", network)
		}
		return "", fmt.Errorf("%s is not currently flood-paused on %s", target, network)
	}
	slices.SortFunc(done, func(a, b resumed) int {
		return strings.Compare(fold(a.channel), fold(b.channel))
	})
	var parts []string
	for _, d := range done {
		parts = append(parts, fmt.Sprintf("%s (suppressed %d messages)", d.channel, d.suppressed))
	}
	msg := "Resumed " + strings.Join(parts, ", ")
	if host != nil {
		_ = host.SendToDownstreams(user, network, &irc.Message{
			Prefix:  bouncerPrefix.Copy(),
			Command: "NOTICE",
			Params:  []string{"*", "flooddetach: " + strings.ToLower(msg[:1]) + msg[1:]},
		})
	}
	return msg, nil
}

// Commands implements plugin.CommandProvider.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{
			Name:    "flooddetach list",
			Usage:   "[-network name]",
			Desc:    "list channels currently paused by flood protection",
			Handler: p.handleList,
		},
		{
			Name:    "flooddetach reattach",
			Usage:   "<#channel|all> [-network name]",
			Desc:    "resume forwarding messages for a flood-paused channel immediately",
			Handler: p.handleReattach,
		},
	}
}

func parseNetArgs(cmdCtx *plugin.CommandContext, args []string) (network string, rest []string, err error) {
	var netFlag string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			rest = append(rest, a)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "network", "n":
			if !hasVal {
				if i+1 >= len(args) {
					return "", nil, fmt.Errorf("flag needs an argument: -network")
				}
				i++
				val = args[i]
			}
			netFlag = val
		default:
			return "", nil, fmt.Errorf("unknown flag %q", a)
		}
	}
	network = cmdCtx.Network
	if netFlag != "" {
		if cmdCtx.Host != nil && !slices.Contains(cmdCtx.Host.Networks(cmdCtx.User), netFlag) {
			return "", nil, fmt.Errorf("unknown network %q", netFlag)
		}
		network = netFlag
	}
	if network == "" {
		return "", nil, fmt.Errorf("no network selected: use -network name")
	}
	return network, rest, nil
}

func (p *Plugin) handleList(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetArgs(cmdCtx, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument %q", rest[0])
	}
	items := p.snapshotPaused(cmdCtx.User, network)
	if len(items) == 0 {
		cmdCtx.Reply(fmt.Sprintf("no channels are currently flood-paused on %s", network))
		return nil
	}
	for _, it := range items {
		cmdCtx.Reply(fmt.Sprintf("%s: suppressed %d messages, resumes at %s", it.channel, it.suppressed, it.until.UTC().Format(time.RFC3339)))
	}
	return nil
}

func (p *Plugin) handleReattach(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetArgs(cmdCtx, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: flooddetach reattach <#channel|all> [-network name]")
	}
	msg, err := p.reattach(cmdCtx.Host, cmdCtx.User, network, rest[0])
	if err != nil {
		return err
	}
	cmdCtx.Reply(msg)
	return nil
}

type pausedSnapshot struct {
	channel    string
	suppressed int
	until      time.Time
}

func (p *Plugin) snapshotPaused(user, network string) []pausedSnapshot {
	p.mu.Lock()
	var out []pausedSnapshot
	for ck, st := range p.channels {
		if ck.user == user && ck.network == network && st.paused {
			out = append(out, pausedSnapshot{
				channel:    st.channel,
				suppressed: st.suppressed,
				until:      st.until,
			})
		}
	}
	p.mu.Unlock()
	slices.SortFunc(out, func(a, b pausedSnapshot) int {
		return strings.Compare(fold(a.channel), fold(b.channel))
	})
	return out
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeNetwork {
		return nil, nil
	}
	items := p.snapshotPaused(req.User, req.Network)
	rows := make([]plugin.PanelRow, 0, len(items))
	for _, it := range items {
		rows = append(rows, plugin.PanelRow{
			Cells: []string{
				it.channel,
				strconv.Itoa(it.suppressed),
				it.until.UTC().Format(time.RFC3339),
			},
			Actions: []plugin.RowAction{{
				Action: "reattach",
				Label:  "Reattach",
				Values: map[string]string{"channel": it.channel},
			}},
		})
	}
	return []plugin.Panel{{
		Key:     "paused",
		Title:   "Flood-paused channels",
		Help:    "Channels whose messages are temporarily held back from clients due to flooding.",
		Columns: []string{"Channel", "Suppressed", "Resumes at"},
		Rows:    rows,
		Empty:   "No channels are currently flood-paused on this network.",
	}}, nil
}

// Actions implements plugin.ActionProvider.
func (*Plugin) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "reattach",
			Label: "Reattach channel",
			Help:  "Resume forwarding messages for a flood-paused channel immediately (or 'all').",
			Scope: plugin.ScopeNetwork,
			Fields: []plugin.Setting{
				{Key: "channel", Label: "Channel", Help: "Channel name (for example #chat) or 'all'", Type: plugin.SettingText},
			},
		},
	}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(_ context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	if req.Scope != plugin.ScopeNetwork || key != "reattach" {
		return nil, plugin.ErrUnknownAction
	}
	msg, err := p.reattach(p.getHost(), req.User, req.Network, req.Values["channel"])
	if err != nil {
		return nil, err
	}
	return &plugin.ActionResult{Message: msg}, nil
}

func extractChannel(target, chanTypes, statusMsg string) (string, bool) {
	if target == "" {
		return "", false
	}
	s := target
	if statusMsg != "" {
		s = strings.TrimLeft(s, statusMsg)
	}
	if s == "" {
		return "", false
	}
	if chanTypes == "" {
		chanTypes = stdChannelTypes
	}
	if strings.ContainsRune(chanTypes, rune(s[0])) {
		return s, true
	}
	return "", false
}

func channelExcluded(ch, excludeRaw string) bool {
	if excludeRaw == "" {
		return false
	}
	folded := fold(ch)
	for _, l := range strings.Split(strings.ReplaceAll(excludeRaw, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" && globMatch(fold(l), folded) {
			return true
		}
	}
	return false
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
