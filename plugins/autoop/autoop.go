// Package autoop provides a Nubbe plugin that automatically grants channel
// operator (+o) or voice (+v) status to trusted users when they join a
// channel where you hold channel operator status.
//
// To protect against nickname spoofing without a challenge-response protocol,
// every rule must specify a full nick!user@host mask with a concrete
// non-wildcard host component; bare nicks and wildcard-only host masks are
// rejected.
package autoop

import (
	"context"
	"encoding/json"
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
	pluginName   = "autoop"
	KeyDelay     = "delay"
	rulesKey     = "rules"
	maxDelaySecs = 60
)

func init() {
	plugin.Register(New)
}

type netKey struct {
	user, network string
}

type chanKey struct {
	user, network, channel string // channel is RFC1459-folded
}

type rule struct {
	Mask     string   `json:"mask"`
	Channels []string `json:"channels"`
	Mode     string   `json:"mode"` // "o" or "v"
}

// Plugin automatically ops or voices users matching trusted nick!user@host masks.
type Plugin struct {
	editMu sync.Mutex

	mu          sync.Mutex
	ctx         context.Context
	host        plugin.Host
	nicks       map[netKey]string
	ops         map[chanKey]bool // channels where our nick currently holds op
	timerSeq    uint64
	timers      map[uint64]*time.Timer
	delayUnitFn func(int) time.Duration // defaults to seconds; overridable in tests
}

var (
	_ plugin.Plugin              = (*Plugin)(nil)
	_ plugin.Describer           = (*Plugin)(nil)
	_ plugin.SettingsProvider    = (*Plugin)(nil)
	_ plugin.Initializer         = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook = (*Plugin)(nil)
	_ plugin.ConnectionHook      = (*Plugin)(nil)
	_ plugin.CommandProvider     = (*Plugin)(nil)
	_ plugin.PanelProvider       = (*Plugin)(nil)
	_ plugin.ActionProvider      = (*Plugin)(nil)
)

// New returns a new autoop plugin instance.
func New() plugin.Plugin {
	return &Plugin{
		nicks:  make(map[netKey]string),
		ops:    make(map[chanKey]bool),
		timers: make(map[uint64]*time.Timer),
	}
}

func (p *Plugin) Name() string { return pluginName }

func (p *Plugin) Description() string {
	return "Automatically grants +o (op) or +v (voice) to trusted nick!user@host masks on channel join."
}

func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{
			Key:     KeyDelay,
			Label:   "Mode delay (seconds)",
			Help:    "Seconds to wait after a matching join before sending MODE (0-60; useful to let ChanServ act first).",
			Type:    plugin.SettingNumber,
			Scope:   plugin.ScopeNetwork,
			Default: "0",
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
	if p.ops == nil {
		p.ops = make(map[chanKey]bool)
	}
	if p.timers == nil {
		p.timers = make(map[uint64]*time.Timer)
	}
	p.mu.Unlock()

	go func() {
		<-ctx.Done()
		p.cancelAllTimers()
	}()
	return nil
}

func (p *Plugin) getHost() plugin.Host {
	p.mu.Lock()
	h := p.host
	p.mu.Unlock()
	return h
}

func (p *Plugin) cancelAllTimers() {
	p.mu.Lock()
	for id, t := range p.timers {
		t.Stop()
		delete(p.timers, id)
	}
	p.mu.Unlock()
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
	nk := netKey{ev.User, ev.Network}
	p.mu.Lock()
	delete(p.nicks, nk)
	for ck := range p.ops {
		if ck.user == ev.User && ck.network == ev.Network {
			delete(p.ops, ck)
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

func (p *Plugin) isOp(user, network, channel string) bool {
	p.mu.Lock()
	ok := p.ops[chanKey{user, network, fold(channel)}]
	p.mu.Unlock()
	return ok
}

func (p *Plugin) setOp(user, network, channel string, isOp bool) {
	ck := chanKey{user, network, fold(channel)}
	p.mu.Lock()
	if isOp {
		p.ops[ck] = true
	} else {
		delete(p.ops, ck)
	}
	p.mu.Unlock()
}

// OnUpstreamMessage tracks our own channel op status and grants +o/+v when a
// trusted mask joins a channel where we hold op.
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
	case "353": // RPL_NAMREPLY: <me> <sym> <channel> :<names>
		if len(msg.Params) >= 4 {
			p.handleNamReply(ev, msg.Params[2], msg.Params[3])
		}
	case "MODE":
		if len(msg.Params) >= 2 {
			p.handleMode(ev, msg.Params[0], msg.Params[1], msg.Params[2:])
		}
	case "PART":
		if msg.Prefix != nil && len(msg.Params) >= 1 {
			if own := p.ownNick(ev); own != "" && foldEqual(own, msg.Prefix.Name) {
				p.setOp(ev.User, ev.Network, msg.Params[0], false)
			}
		}
	case "KICK":
		if len(msg.Params) >= 2 {
			if own := p.ownNick(ev); own != "" && foldEqual(own, msg.Params[1]) {
				p.setOp(ev.User, ev.Network, msg.Params[0], false)
			}
		}
	case "JOIN":
		p.handleJoin(ev)
	}
	return plugin.Continue
}

func (p *Plugin) handleNamReply(ev *plugin.MessageEvent, channel, names string) {
	own := p.ownNick(ev)
	if own == "" || channel == "" {
		return
	}
	for _, entry := range strings.Fields(names) {
		isOp := false
		nick := entry
		for len(nick) > 0 && strings.ContainsRune("~&@%+", rune(nick[0])) {
			if nick[0] == '@' || nick[0] == '&' || nick[0] == '~' {
				isOp = true
			}
			nick = nick[1:]
		}
		// Handle userhost-in-names if present.
		if n, _, ok := strings.Cut(nick, "!"); ok {
			nick = n
		}
		if foldEqual(nick, own) {
			p.setOp(ev.User, ev.Network, channel, isOp)
			return
		}
	}
}

func (p *Plugin) handleMode(ev *plugin.MessageEvent, target, modeStr string, args []string) {
	chanTypes := ev.ChannelTypes
	if chanTypes == "" {
		chanTypes = "#&!+"
	}
	if target == "" || !strings.ContainsRune(chanTypes, rune(target[0])) {
		return
	}
	own := p.ownNick(ev)
	if own == "" {
		return
	}
	adding := true
	argIdx := 0
	for i := 0; i < len(modeStr); i++ {
		c := modeStr[i]
		switch c {
		case '+':
			adding = true
			continue
		case '-':
			adding = false
			continue
		}
		needsArg := false
		switch c {
		case 'o', 'v', 'h', 'a', 'q', 'b', 'e', 'I', 'k':
			needsArg = true
		case 'l':
			needsArg = adding
		}
		if !needsArg {
			continue
		}
		if argIdx >= len(args) {
			break
		}
		arg := args[argIdx]
		argIdx++
		if (c == 'o' || c == 'a' || c == 'q') && foldEqual(arg, own) {
			p.setOp(ev.User, ev.Network, target, adding)
		}
	}
}

func (p *Plugin) handleJoin(ev *plugin.MessageEvent) {
	msg := ev.Msg
	if msg.Prefix == nil || msg.Prefix.Name == "" || len(msg.Params) < 1 || msg.Params[0] == "" {
		return
	}
	// Anti-spoofing: require real user and host on the JOIN prefix.
	if msg.Prefix.User == "" || msg.Prefix.Host == "" {
		return
	}
	joinNick := msg.Prefix.Name
	channel := msg.Params[0]
	own := p.ownNick(ev)
	if own != "" && foldEqual(own, joinNick) {
		return
	}
	if !p.isOp(ev.User, ev.Network, channel) {
		return
	}

	rules := loadRules(ev.Host, ev.User, ev.Network)
	if len(rules) == 0 {
		return
	}

	full := fold(joinNick + "!" + msg.Prefix.User + "@" + msg.Prefix.Host)
	foldedChan := fold(channel)
	grantOp := false
	grantVoice := false
	for _, r := range rules {
		if !channelMatchesAny(r.Channels, foldedChan) {
			continue
		}
		if globMatch(fold(r.Mask), full) {
			if r.Mode == "o" {
				grantOp = true
			} else if r.Mode == "v" {
				grantVoice = true
			}
		}
	}
	mode := ""
	if grantOp {
		mode = "+o"
	} else if grantVoice {
		mode = "+v"
	}
	if mode == "" {
		return
	}

	host, user, network := ev.Host, ev.User, ev.Network
	delaySecs := parseDelay(host.Setting(user, network, KeyDelay))
	sendMode := func() {
		if !p.isOp(user, network, channel) {
			return
		}
		if !host.Enabled(user, network) {
			return
		}
		_ = host.SendToUpstream(user, network, &irc.Message{
			Command: "MODE",
			Params:  []string{channel, mode, joinNick},
		})
	}
	if delaySecs <= 0 {
		sendMode()
		return
	}

	p.mu.Lock()
	if p.ctx != nil && p.ctx.Err() != nil {
		p.mu.Unlock()
		return
	}
	p.timerSeq++
	id := p.timerSeq
	p.timers[id] = time.AfterFunc(p.delayDuration(delaySecs), func() {
		p.mu.Lock()
		delete(p.timers, id)
		curCtx := p.ctx
		p.mu.Unlock()
		if curCtx != nil && curCtx.Err() != nil {
			return
		}
		sendMode()
	})
	p.mu.Unlock()
}

func parseDelay(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	if n > maxDelaySecs {
		return maxDelaySecs
	}
	return n
}

// validateHostMask enforces a full nick!user@host mask with a concrete
// non-wildcard host portion so rules cannot be satisfied by nick spoofing.
func validateHostMask(raw string) (string, error) {
	m := strings.TrimSpace(raw)
	if m == "" || strings.ContainsAny(m, " \t\r\n,") {
		return "", fmt.Errorf("invalid mask %q", raw)
	}
	if strings.Count(m, "!") != 1 || strings.Count(m, "@") != 1 {
		return "", fmt.Errorf("mask %q must be a full nick!user@host mask (bare nicks are rejected to prevent spoofing)", raw)
	}
	nick, rest, _ := strings.Cut(m, "!")
	user, host, ok := strings.Cut(rest, "@")
	if !ok || nick == "" || user == "" || host == "" {
		return "", fmt.Errorf("mask %q must have non-empty nick, user, and host parts", raw)
	}
	// Reject wildcard-only hosts such as "*", "*.*", "?*": require at least
	// two concrete host characters (alphanumeric) so a spoofed nick from an
	// unrelated host cannot match.
	concrete := 0
	for i := 0; i < len(host); i++ {
		c := host[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			concrete++
		}
	}
	if concrete < 2 {
		return "", fmt.Errorf("mask %q has an overly broad host %q: require a specific host or domain pattern (for example *!user@*.example.net)", raw, host)
	}
	return m, nil
}

func parseChannels(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("at least one channel (or *) is required")
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	var out []string
	for _, ch := range parts {
		if ch == "" {
			continue
		}
		if ch != "*" && !strings.ContainsRune("#&!+", rune(ch[0])) {
			return nil, fmt.Errorf("invalid channel %q (expected #channel or *)", ch)
		}
		if !slices.ContainsFunc(out, func(existing string) bool { return foldEqual(existing, ch) }) {
			out = append(out, ch)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one channel (or *) is required")
	}
	return out, nil
}

func parseMode(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "op", "o", "+o":
		return "o", nil
	case "voice", "v", "+v":
		return "v", nil
	default:
		return "", fmt.Errorf("invalid mode %q (expected op or voice)", raw)
	}
}

func modeLabel(mode string) string {
	if mode == "v" {
		return "voice (+v)"
	}
	return "op (+o)"
}

func loadRules(host plugin.Host, user, network string) []rule {
	if host == nil || user == "" || network == "" {
		return nil
	}
	raw, ok := host.Store().Get(user, network, rulesKey)
	if !ok || raw == "" {
		return nil
	}
	var rules []rule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		return nil
	}
	return rules
}

func saveRules(ctx context.Context, host plugin.Host, user, network string, rules []rule) error {
	if len(rules) == 0 {
		return host.Store().Delete(ctx, user, network, rulesKey)
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		return err
	}
	return host.Store().Set(ctx, user, network, rulesKey, string(raw))
}

func (p *Plugin) addRule(ctx context.Context, host plugin.Host, user, network, rawMask, rawChannels, rawMode string) (string, error) {
	mask, err := validateHostMask(rawMask)
	if err != nil {
		return "", err
	}
	channels, err := parseChannels(rawChannels)
	if err != nil {
		return "", err
	}
	mode, err := parseMode(rawMode)
	if err != nil {
		return "", err
	}

	p.editMu.Lock()
	defer p.editMu.Unlock()

	rules := loadRules(host, user, network)
	idx := slices.IndexFunc(rules, func(r rule) bool { return foldEqual(r.Mask, mask) })
	entry := rule{Mask: mask, Channels: channels, Mode: mode}
	actionWord := "Added"
	if idx >= 0 {
		rules[idx] = entry
		actionWord = "Updated"
	} else {
		rules = append(rules, entry)
	}
	if err := saveRules(ctx, host, user, network, rules); err != nil {
		return "", fmt.Errorf("failed to save autoop rules: %w", err)
	}
	return fmt.Sprintf("%s %s rule for %s in %s on %s", actionWord, modeLabel(mode), mask, strings.Join(channels, ", "), network), nil
}

func (p *Plugin) removeRule(ctx context.Context, host plugin.Host, user, network, rawMask string) (string, error) {
	mask := strings.TrimSpace(rawMask)
	if mask == "" {
		return "", fmt.Errorf("mask is required")
	}
	p.editMu.Lock()
	defer p.editMu.Unlock()

	rules := loadRules(host, user, network)
	idx := slices.IndexFunc(rules, func(r rule) bool { return foldEqual(r.Mask, mask) })
	if idx < 0 {
		return "", fmt.Errorf("no autoop rule found for %s on %s", mask, network)
	}
	removed := rules[idx].Mask
	rules = slices.Delete(rules, idx, idx+1)
	if err := saveRules(ctx, host, user, network, rules); err != nil {
		return "", fmt.Errorf("failed to update autoop rules: %w", err)
	}
	return fmt.Sprintf("Removed autoop rule for %s on %s", removed, network), nil
}

// Commands implements plugin.CommandProvider.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{
			Name:    "autoop list",
			Usage:   "[-network name]",
			Desc:    "list auto-op / auto-voice rules on the current network",
			Handler: p.handleList,
		},
		{
			Name:    "autoop add",
			Usage:   "<nick!user@host> <#chan1,#chan2|*> [op|voice] [-network name]",
			Desc:    "add or update an auto-op or auto-voice rule (requires a non-wildcard host mask)",
			Handler: p.handleAdd,
		},
		{
			Name:    "autoop del",
			Usage:   "<nick!user@host> [-network name]",
			Desc:    "remove an auto-op / auto-voice rule",
			Handler: p.handleDel,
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
	rules := loadRules(cmdCtx.Host, cmdCtx.User, network)
	if len(rules) == 0 {
		cmdCtx.Reply(fmt.Sprintf("no autoop rules configured on %s", network))
		return nil
	}
	for _, r := range rules {
		cmdCtx.Reply(fmt.Sprintf("%s -> %s in %s", r.Mask, modeLabel(r.Mode), strings.Join(r.Channels, ", ")))
	}
	return nil
}

func (p *Plugin) handleAdd(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetArgs(cmdCtx, args)
	if err != nil {
		return err
	}
	if len(rest) < 2 || len(rest) > 3 {
		return fmt.Errorf("usage: autoop add <nick!user@host> <#chan1,#chan2|*> [op|voice] [-network name]")
	}
	mode := "op"
	if len(rest) == 3 {
		mode = rest[2]
	}
	msg, err := p.addRule(ctx, cmdCtx.Host, cmdCtx.User, network, rest[0], rest[1], mode)
	if err != nil {
		return err
	}
	cmdCtx.Reply(msg)
	return nil
}

func (p *Plugin) handleDel(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	network, rest, err := parseNetArgs(cmdCtx, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return fmt.Errorf("usage: autoop del <nick!user@host> [-network name]")
	}
	msg, err := p.removeRule(ctx, cmdCtx.Host, cmdCtx.User, network, rest[0])
	if err != nil {
		return err
	}
	cmdCtx.Reply(msg)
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
	rules := loadRules(h, req.User, req.Network)
	rows := make([]plugin.PanelRow, 0, len(rules))
	for _, r := range rules {
		rows = append(rows, plugin.PanelRow{
			Cells: []string{r.Mask, modeLabel(r.Mode), strings.Join(r.Channels, ", ")},
			Actions: []plugin.RowAction{{
				Action: "remove-rule",
				Label:  "Remove",
				Values: map[string]string{"mask": r.Mask},
			}},
		})
	}
	return []plugin.Panel{{
		Key:     "rules",
		Title:   "Auto-op and auto-voice rules",
		Help:    "Full nick!user@host masks granted +o or +v when they join a channel where you are op.",
		Columns: []string{"Mask", "Mode", "Channels"},
		Rows:    rows,
		Empty:   "No auto-op or auto-voice rules configured on this network.",
	}}, nil
}

// Actions implements plugin.ActionProvider.
func (*Plugin) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "add-rule",
			Label: "Add rule",
			Help:  "Grant +o or +v to a trusted nick!user@host mask on join (requires a specific host pattern).",
			Scope: plugin.ScopeNetwork,
			Fields: []plugin.Setting{
				{Key: "mask", Label: "Host mask", Help: "Full nick!user@host pattern with concrete host (for example *!alice@alice.example.net)", Type: plugin.SettingText},
				{Key: "channels", Label: "Channels", Help: "Comma-separated channels (for example #ops,#dev) or * for all channels", Type: plugin.SettingText},
				{Key: "mode", Label: "Mode", Type: plugin.SettingSelect, Options: []string{"op", "voice"}, Default: "op"},
			},
		},
		{
			Key:    "remove-rule",
			Label:  "Remove rule",
			Help:   "Remove an auto-op or auto-voice rule.",
			Scope:  plugin.ScopeNetwork,
			Danger: true,
			Fields: []plugin.Setting{
				{Key: "mask", Label: "Host mask", Type: plugin.SettingText},
			},
		},
	}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	if req.Scope != plugin.ScopeNetwork {
		return nil, plugin.ErrUnknownAction
	}
	h := p.getHost()
	if h == nil {
		return nil, fmt.Errorf("plugin not initialized")
	}
	switch key {
	case "add-rule":
		msg, err := p.addRule(ctx, h, req.User, req.Network, req.Values["mask"], req.Values["channels"], req.Values["mode"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "remove-rule":
		msg, err := p.removeRule(ctx, h, req.User, req.Network, req.Values["mask"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

func channelMatchesAny(patterns []string, foldedChan string) bool {
	for _, pat := range patterns {
		if pat == "*" || globMatch(fold(pat), foldedChan) {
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
