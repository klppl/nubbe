// Package ignore provides a bouncer-side ignore list, ported from stugan's
// ignore.lua.
//
// IRC has no native ignore, so the plugin drops PRIVMSG, NOTICE (including
// CTCP and ACTION), INVITE and TAGMSG messages from ignored senders in the
// upstream hook, before the bouncer core handles them: ignored messages never
// reach clients, chat history, highlights or detached-channel relaying.
//
// Ignore masks are nicknames or nick!user@host globs ("*" and "?"), stored
// in the per-network list setting "masks"; the user-wide list setting
// "global-masks" applies to every network. Messages without a user prefix
// (servers) and the user's own messages are never dropped.
//
// Masks are compared using RFC 1459 case folding (ASCII letters plus
// "[]\~" ≡ "{}|^"), whatever casemapping the network advertises: on networks
// using ascii casemapping, a mask may also match nicks that only differ in
// those four characters.
package ignore

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const (
	pluginName = "ignore"
	// KeyMasks is the per-network ignore list setting.
	KeyMasks = "masks"
	// KeyGlobalMasks is the user-wide ignore list setting.
	KeyGlobalMasks = "global-masks"

	// maxCompiled bounds the cache of compiled mask lists.
	maxCompiled = 256
)

func init() {
	plugin.Register(New)
}

type nickKey struct {
	user, network string
}

// Plugin implements the ignore list. A single instance serves every user.
type Plugin struct {
	nowFn          func() time.Time
	expiryInterval time.Duration

	editMu sync.Mutex // serializes ignore-list read-modify-write edits
	mu     sync.Mutex
	host   plugin.Host
	// nicks tracks the user's current nick on each connected network, so
	// that the user's own messages (echo-message) are never dropped.
	nicks map[nickKey]string
	// compiled caches parsed mask lists by their raw setting value.
	compiled map[string][]mask
	// silence tracks RPL_ISUPPORT SILENCE capability and synced masks per connection.
	silence map[nickKey]*silenceState
	// expiring tracks (user, network) scopes that currently have timed rules.
	expiring map[nickKey]struct{}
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

// New returns a new ignore plugin.
func New() plugin.Plugin {
	return &Plugin{
		nowFn:          time.Now,
		expiryInterval: defaultExpiryInterval,
		nicks:          make(map[nickKey]string),
		compiled:       make(map[string][]mask),
		silence:        make(map[nickKey]*silenceState),
		expiring:       make(map[nickKey]struct{}),
	}
}

// Name returns "ignore".
func (p *Plugin) Name() string { return pluginName }

// Init implements plugin.Initializer.
func (p *Plugin) Init(ctx context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.host = host
	if p.silence == nil {
		p.silence = make(map[nickKey]*silenceState)
	}
	if p.expiring == nil {
		p.expiring = make(map[nickKey]struct{})
	}
	p.mu.Unlock()

	go p.runExpiryLoop(ctx)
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
	return "Drops messages, notices and invites from ignored nicks or masks before they reach your clients or chat history."
}

// Settings implements plugin.SettingsProvider.
func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{
			Key:   KeyMasks,
			Label: "Ignored on this network",
			Help:  "Nicknames or nick!user@host masks; * and ? are wildcards.",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeNetwork,
		},
		{
			Key:   KeyGlobalMasks,
			Label: "Ignored on all networks",
			Help:  "Nicknames or nick!user@host masks ignored on every network; * and ? are wildcards.",
			Type:  plugin.SettingList,
			Scope: plugin.ScopeUser,
		},
		{
			Key:     KeyUseSilence,
			Label:   "Sync with server-side SILENCE",
			Help:    "Send IRC SILENCE commands for non-channel-scoped masks when the server advertises SILENCE in ISUPPORT (005).",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeNetwork,
			Default: "false",
		},
	}
}

// OnUpstreamConnected records the user's nick.
func (p *Plugin) OnUpstreamConnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev.Nick == "" {
		return
	}
	p.mu.Lock()
	p.nicks[nickKey{ev.User, ev.Network}] = ev.Nick
	p.mu.Unlock()
}

// OnUpstreamDisconnected forgets the user's nick and SILENCE state.
func (p *Plugin) OnUpstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	key := nickKey{ev.User, ev.Network}
	p.mu.Lock()
	delete(p.nicks, key)
	delete(p.silence, key)
	p.mu.Unlock()
}

func (p *Plugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *Plugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

func (p *Plugin) ownNick(user, network string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nicks[nickKey{user, network}]
}

// OnUpstreamMessage drops messages from ignored senders and tracks ISUPPORT SILENCE.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	if msg == nil {
		return plugin.Continue
	}
	if msg.Command == "005" {
		p.handleISUPPORT(ev)
		return plugin.Continue
	}
	if msg.Prefix == nil || msg.Prefix.Name == "" {
		return plugin.Continue
	}
	switch msg.Command {
	case "NICK":
		p.trackNick(ev)
		return plugin.Continue
	case "PRIVMSG", "NOTICE", "INVITE", "TAGMSG":
	default:
		return plugin.Continue
	}
	pfx := msg.Prefix
	if pfx.User == "" && pfx.Host == "" && strings.Contains(pfx.Name, ".") {
		return plugin.Continue // server
	}
	own := ev.Nick // set by the core on upstream events
	if own == "" {
		own = p.ownNick(ev.User, ev.Network)
	}
	if own != "" && foldEqual(own, pfx.Name) {
		return plugin.Continue
	}
	if ev.Host == nil || ev.Network == "" {
		return plugin.Continue
	}
	netMasks := p.masks(ev.Host.Setting(ev.User, ev.Network, KeyMasks))
	globalMasks := p.masks(ev.Host.Setting(ev.User, "", KeyGlobalMasks))
	now := p.now()
	netRules := activeRules(ev.Host, ev.User, ev.Network, now)
	globalRules := activeRules(ev.Host, ev.User, "", now)
	if len(netMasks) == 0 && len(globalMasks) == 0 && len(netRules) == 0 && len(globalRules) == 0 {
		return plugin.Continue
	}
	s := newSubject(pfx)
	if matchAny(netMasks, s) || matchAny(globalMasks, s) {
		return plugin.Drop
	}
	if len(netRules) > 0 || len(globalRules) > 0 {
		ch := messageChannel(ev)
		if matchTimedRules(netRules, s, ch) || matchTimedRules(globalRules, s, ch) {
			return plugin.Drop
		}
	}
	return plugin.Continue
}

func (p *Plugin) trackNick(ev *plugin.MessageEvent) {
	if len(ev.Msg.Params) == 0 {
		return
	}
	k := nickKey{ev.User, ev.Network}
	p.mu.Lock()
	defer p.mu.Unlock()
	if own, ok := p.nicks[k]; ok && foldEqual(own, ev.Msg.Prefix.Name) {
		p.nicks[k] = ev.Msg.Params[0]
	}
}

// masks returns the compiled masks of a raw list setting value.
func (p *Plugin) masks(raw string) []mask {
	if raw == "" {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if m, ok := p.compiled[raw]; ok {
		return m
	}
	m := compileMasks(raw)
	if len(p.compiled) >= maxCompiled {
		clear(p.compiled)
	}
	p.compiled[raw] = m
	return m
}

// Commands implements plugin.CommandProvider.
func (p *Plugin) Commands() []plugin.Command {
	const flags = "[-network name | -global] [-channel #chan]"
	return []plugin.Command{
		{
			Name:    "ignore list",
			Usage:   flags,
			Desc:    "show the ignored masks of the current network (and those ignored on all networks)",
			Handler: p.handleList,
		},
		{
			Name:    "ignore add",
			Usage:   "<mask...> [duration] " + flags + " [-duration 24h]",
			Desc:    "ignore nicks or nick!user@host masks, optionally scoped to a channel or duration (for example 24h, 7d)",
			Handler: p.handleAdd,
		},
		{
			Name:    "ignore del",
			Usage:   "<mask...> " + flags,
			Desc:    "stop ignoring masks",
			Handler: p.handleDel,
		},
	}
}

// target is the list a command operates on.
type target struct {
	network string // "" for global
	global  bool
}

type parsedFlags struct {
	target   target
	channel  string
	duration time.Duration
}

func (t target) key() string {
	if t.global {
		return KeyGlobalMasks
	}
	return KeyMasks
}

func (t target) String() string {
	if t.global {
		return "all networks"
	}
	return t.network
}

// parseArgs extracts -network/-global/-channel/-duration flags from args.
func parseArgs(cmdCtx *plugin.CommandContext, args []string) (parsedFlags, []string, error) {
	var pf parsedFlags
	var networkFlag string
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			rest = append(rest, a)
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		switch name {
		case "global":
			pf.target.global = true
		case "network", "n":
			if !hasValue {
				if i+1 >= len(args) {
					return pf, nil, fmt.Errorf("flag needs an argument: -network")
				}
				i++
				value = args[i]
			}
			networkFlag = value
		case "channel", "c":
			if !hasValue {
				if i+1 >= len(args) {
					return pf, nil, fmt.Errorf("flag needs an argument: -channel")
				}
				i++
				value = args[i]
			}
			ch, err := validateChannel(value)
			if err != nil {
				return pf, nil, err
			}
			pf.channel = ch
		case "duration", "for":
			if !hasValue {
				if i+1 >= len(args) {
					return pf, nil, fmt.Errorf("flag needs an argument: -%s", name)
				}
				i++
				value = args[i]
			}
			d, err := parseDuration(value)
			if err != nil {
				return pf, nil, err
			}
			pf.duration = d
		default:
			return pf, nil, fmt.Errorf("unknown flag %q", a)
		}
	}
	if pf.target.global {
		if networkFlag != "" {
			return pf, nil, fmt.Errorf("-network and -global are mutually exclusive")
		}
		return pf, rest, nil
	}
	pf.target.network = cmdCtx.Network
	if networkFlag != "" {
		if cmdCtx.Host != nil && !slices.Contains(cmdCtx.Host.Networks(cmdCtx.User), networkFlag) {
			return pf, nil, fmt.Errorf("unknown network %q", networkFlag)
		}
		pf.target.network = networkFlag
	}
	if pf.target.network == "" {
		return pf, nil, fmt.Errorf("no network selected: use -network name or -global")
	}
	return pf, rest, nil
}

func splitList(v string) []string {
	var out []string
	for _, l := range strings.Split(v, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func (p *Plugin) current(cmdCtx *plugin.CommandContext, t target) []string {
	return splitList(cmdCtx.Host.Setting(cmdCtx.User, t.network, t.key()))
}

func (p *Plugin) handleList(_ context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	pf, rest, err := parseArgs(cmdCtx, args)
	if err != nil {
		return err
	}
	if pf.duration > 0 {
		return fmt.Errorf("-duration is only valid with ignore add")
	}
	if len(rest) > 0 {
		return fmt.Errorf("unexpected argument: %v", rest[0])
	}
	now := p.now()
	show := func(t target) {
		var items []string
		if pf.channel == "" {
			items = append(items, p.current(cmdCtx, t)...)
		}
		for _, r := range activeRules(cmdCtx.Host, cmdCtx.User, t.network, now) {
			if pf.channel != "" && !foldEqual(r.Channel, pf.channel) {
				continue
			}
			items = append(items, formatRuleSummary(r, now))
		}
		if len(items) == 0 {
			cmdCtx.Reply(fmt.Sprintf("not ignoring anyone on %s", t))
		} else {
			cmdCtx.Reply(fmt.Sprintf("ignored on %s: %s", t, strings.Join(items, ", ")))
		}
	}
	show(pf.target)
	if !pf.target.global {
		show(target{global: true})
	}
	return nil
}

func validateMask(m string) error {
	if m == "" || strings.ContainsAny(m, " \t\r\n,") {
		return fmt.Errorf("invalid mask %q", m)
	}
	if strings.Count(m, "!") > 1 || strings.Count(m, "@") > 1 {
		return fmt.Errorf("invalid mask %q: expected nick or nick!user@host", m)
	}
	return nil
}

func (p *Plugin) addMasks(ctx context.Context, host plugin.Host, user string, t target, masks []string) (added, skipped []string, err error) {
	if len(masks) == 0 {
		return nil, nil, fmt.Errorf("expected at least one mask")
	}
	for _, m := range masks {
		if err := validateMask(m); err != nil {
			return nil, nil, err
		}
	}
	p.editMu.Lock()
	defer p.editMu.Unlock()
	list := splitList(host.Setting(user, t.network, t.key()))
	for _, m := range masks {
		if slices.ContainsFunc(list, func(e string) bool { return foldEqual(e, m) }) {
			skipped = append(skipped, m)
			continue
		}
		list = append(list, m)
		added = append(added, m)
	}
	if len(added) == 0 {
		return nil, skipped, nil
	}
	if err := host.SetSetting(ctx, user, t.network, t.key(), strings.Join(list, "\n")); err != nil {
		return nil, nil, fmt.Errorf("failed to save ignore list: %v", err)
	}
	return added, skipped, nil
}

func (p *Plugin) removeMasks(ctx context.Context, host plugin.Host, user string, t target, masks []string) (removed, missing []string, err error) {
	if len(masks) == 0 {
		return nil, nil, fmt.Errorf("expected at least one mask")
	}
	p.editMu.Lock()
	defer p.editMu.Unlock()
	list := splitList(host.Setting(user, t.network, t.key()))
	for _, m := range masks {
		i := slices.IndexFunc(list, func(e string) bool { return foldEqual(e, m) })
		if i < 0 {
			missing = append(missing, m)
			continue
		}
		removed = append(removed, list[i])
		list = slices.Delete(list, i, i+1)
	}
	if len(removed) == 0 {
		return nil, missing, nil
	}
	if err := host.SetSetting(ctx, user, t.network, t.key(), strings.Join(list, "\n")); err != nil {
		return nil, nil, fmt.Errorf("failed to save ignore list: %v", err)
	}
	return removed, missing, nil
}

func (p *Plugin) handleAdd(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	pf, masks, err := parseArgs(cmdCtx, args)
	if err != nil {
		return err
	}
	if pf.duration == 0 && len(masks) >= 2 && looksLikeDuration(masks[len(masks)-1]) {
		d, err := parseDuration(masks[len(masks)-1])
		if err != nil {
			return err
		}
		pf.duration = d
		masks = masks[:len(masks)-1]
	}
	if pf.channel == "" && pf.duration == 0 {
		added, skipped, err := p.addMasks(ctx, cmdCtx.Host, cmdCtx.User, pf.target, masks)
		if err != nil {
			return err
		}
		for _, m := range skipped {
			cmdCtx.Reply(fmt.Sprintf("already ignoring %s on %s", m, pf.target))
		}
		if len(added) == 0 {
			return nil
		}
		p.syncSilenceForTarget(cmdCtx.Host, cmdCtx.User, pf.target)
		cmdCtx.Reply(fmt.Sprintf("now ignoring %s on %s", strings.Join(added, ", "), pf.target))
		return nil
	}

	added, updated, err := p.addTimedRules(ctx, cmdCtx.Host, cmdCtx.User, pf.target, masks, pf.channel, pf.duration)
	if err != nil {
		return err
	}
	if pf.channel == "" {
		p.syncSilenceForTarget(cmdCtx.Host, cmdCtx.User, pf.target)
	}
	var qual []string
	if pf.channel != "" {
		qual = append(qual, "in "+pf.channel)
	}
	if pf.duration > 0 {
		qual = append(qual, "for "+pf.duration.String())
	}
	suffix := ""
	if len(qual) > 0 {
		suffix = " (" + strings.Join(qual, ", ") + ")"
	}
	if len(added) > 0 {
		cmdCtx.Reply(fmt.Sprintf("now ignoring %s on %s%s", strings.Join(added, ", "), pf.target, suffix))
	}
	if len(updated) > 0 {
		cmdCtx.Reply(fmt.Sprintf("updated ignore for %s on %s%s", strings.Join(updated, ", "), pf.target, suffix))
	}
	return nil
}

func (p *Plugin) handleDel(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	pf, masks, err := parseArgs(cmdCtx, args)
	if err != nil {
		return err
	}
	if pf.duration > 0 {
		return fmt.Errorf("-duration is only valid with ignore add")
	}
	if len(masks) == 0 {
		return fmt.Errorf("expected at least one mask")
	}

	var removed []string
	var missing []string
	if pf.channel == "" {
		removed, missing, err = p.removeMasks(ctx, cmdCtx.Host, cmdCtx.User, pf.target, masks)
		if err != nil {
			return err
		}
		ruleRemoved, err := p.removeTimedRules(ctx, cmdCtx.Host, cmdCtx.User, pf.target, masks, "")
		if err != nil {
			return err
		}
		if len(ruleRemoved) > 0 {
			removed = append(removed, ruleRemoved...)
			// Filter masks that were found in timed/channel rules out of missing.
			stillMissing := missing[:0]
			for _, m := range missing {
				if !slices.ContainsFunc(ruleRemoved, func(r string) bool { return foldEqual(r, m) }) {
					stillMissing = append(stillMissing, m)
				}
			}
			missing = stillMissing
		}
	} else {
		ruleRemoved, err := p.removeTimedRules(ctx, cmdCtx.Host, cmdCtx.User, pf.target, masks, pf.channel)
		if err != nil {
			return err
		}
		removed = ruleRemoved
		for _, m := range masks {
			if !slices.ContainsFunc(ruleRemoved, func(r string) bool { return foldEqual(r, m) }) {
				missing = append(missing, m)
			}
		}
	}

	if len(removed) > 0 {
		p.syncSilenceForTarget(cmdCtx.Host, cmdCtx.User, pf.target)
	}
	for _, m := range missing {
		if pf.channel != "" {
			cmdCtx.Reply(fmt.Sprintf("%s was not ignored in %s on %s", m, pf.channel, pf.target))
		} else {
			cmdCtx.Reply(fmt.Sprintf("%s was not ignored on %s", m, pf.target))
		}
	}
	if len(removed) == 0 {
		return nil
	}
	if pf.channel != "" {
		cmdCtx.Reply(fmt.Sprintf("no longer ignoring %s in %s on %s", strings.Join(removed, ", "), pf.channel, pf.target))
	} else {
		cmdCtx.Reply(fmt.Sprintf("no longer ignoring %s on %s", strings.Join(removed, ", "), pf.target))
	}
	return nil
}

func targetForUI(req *plugin.UIRequest) (target, bool) {
	switch req.Scope {
	case plugin.ScopeNetwork:
		return target{network: req.Network}, true
	case plugin.ScopeUser:
		return target{global: true}, true
	default:
		return target{}, false
	}
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	t, ok := targetForUI(req)
	if !ok {
		return nil, nil
	}
	h := p.getHost()
	if h == nil {
		return nil, nil
	}
	now := p.now()
	masks := splitList(h.Setting(req.User, t.network, t.key()))
	rules := activeRules(h, req.User, t.network, now)
	rows := make([]plugin.PanelRow, 0, len(masks)+len(rules))
	for _, m := range masks {
		rows = append(rows, plugin.PanelRow{
			Cells: []string{m, "all", "never"},
			Actions: []plugin.RowAction{{
				Action: "remove",
				Label:  "Remove",
				Values: map[string]string{"mask": m},
			}},
		})
	}
	for _, r := range rules {
		chCell := r.Channel
		if chCell == "" {
			chCell = "all"
		}
		expCell := "never"
		if !r.ExpiresAt.IsZero() {
			expCell = fmt.Sprintf("%s (%s)", r.ExpiresAt.UTC().Format(time.RFC3339), formatRemaining(now, r.ExpiresAt))
		}
		vals := map[string]string{"mask": r.Mask}
		if r.Channel != "" {
			vals["channel"] = r.Channel
		}
		rows = append(rows, plugin.PanelRow{
			Cells: []string{r.Mask, chCell, expCell},
			Actions: []plugin.RowAction{{
				Action: "remove",
				Label:  "Remove",
				Values: vals,
			}},
		})
	}
	panel := plugin.Panel{
		Key:     "masks",
		Title:   "Ignored masks",
		Help:    "Masks ignored on this network.",
		Columns: []string{"Mask", "Channel", "Expires"},
		Rows:    rows,
		Empty:   "No masks ignored on this network.",
	}
	if t.global {
		panel.Key = "global-masks"
		panel.Help = "Masks ignored on all networks."
		panel.Empty = "No global ignore masks."
	}
	return []plugin.Panel{panel}, nil
}

// Actions implements plugin.ActionProvider.
func (p *Plugin) Actions() []plugin.Action {
	var actions []plugin.Action
	for _, scope := range []plugin.Scope{plugin.ScopeNetwork, plugin.ScopeUser} {
		help := "Add one or more nicks or nick!user@host masks to ignore on this network."
		if scope == plugin.ScopeUser {
			help = "Add one or more nicks or nick!user@host masks to ignore on all networks."
		}
		actions = append(actions,
			plugin.Action{
				Key:   "ignore",
				Label: "Ignore",
				Help:  help,
				Scope: scope,
				Fields: []plugin.Setting{
					{Key: "masks", Label: "Masks", Help: "One nick or nick!user@host mask per line (* and ? are wildcards)", Type: plugin.SettingList},
					{Key: "channel", Label: "Channel (optional)", Help: "Limit ignore to one channel (for example #general; empty = everywhere)", Type: plugin.SettingText},
					{Key: "duration", Label: "Duration (optional)", Help: "Auto-expire after a duration (for example 24h, 7d; empty = permanent)", Type: plugin.SettingText},
				},
			},
			plugin.Action{
				Key:    "remove",
				Label:  "Remove mask",
				Help:   "Stop ignoring a mask.",
				Scope:  scope,
				Danger: true,
				Fields: []plugin.Setting{
					{Key: "mask", Label: "Mask", Type: plugin.SettingText},
					{Key: "channel", Label: "Channel (optional)", Type: plugin.SettingText},
				},
			},
		)
	}
	return actions
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	t, ok := targetForUI(req)
	if !ok {
		return nil, plugin.ErrUnknownAction
	}
	h := p.getHost()
	if h == nil {
		return nil, fmt.Errorf("plugin not initialized")
	}
	switch key {
	case "ignore":
		masks := splitList(req.Values["masks"])
		channel := strings.TrimSpace(req.Values["channel"])
		var dur time.Duration
		if rawDur := strings.TrimSpace(req.Values["duration"]); rawDur != "" {
			var err error
			dur, err = parseDuration(rawDur)
			if err != nil {
				return nil, err
			}
		}
		if channel == "" && dur == 0 {
			added, _, err := p.addMasks(ctx, h, req.User, t, masks)
			if err != nil {
				return nil, err
			}
			if len(added) == 0 {
				return &plugin.ActionResult{Message: fmt.Sprintf("Already ignoring those masks on %s", t)}, nil
			}
			p.syncSilenceForTarget(h, req.User, t)
			return &plugin.ActionResult{Message: fmt.Sprintf("Now ignoring %s on %s", strings.Join(added, ", "), t)}, nil
		}
		added, updated, err := p.addTimedRules(ctx, h, req.User, t, masks, channel, dur)
		if err != nil {
			return nil, err
		}
		if channel == "" {
			p.syncSilenceForTarget(h, req.User, t)
		}
		all := append(added, updated...)
		return &plugin.ActionResult{Message: fmt.Sprintf("Now ignoring %s on %s", strings.Join(all, ", "), t)}, nil
	case "remove":
		mask := strings.TrimSpace(req.Values["mask"])
		if mask == "" {
			return nil, fmt.Errorf("mask is required")
		}
		channel := strings.TrimSpace(req.Values["channel"])
		var removed []string
		if channel == "" {
			r1, _, err := p.removeMasks(ctx, h, req.User, t, []string{mask})
			if err != nil {
				return nil, err
			}
			r2, err := p.removeTimedRules(ctx, h, req.User, t, []string{mask}, "")
			if err != nil {
				return nil, err
			}
			removed = append(r1, r2...)
		} else {
			var err error
			removed, err = p.removeTimedRules(ctx, h, req.User, t, []string{mask}, channel)
			if err != nil {
				return nil, err
			}
		}
		if len(removed) == 0 {
			return nil, fmt.Errorf("%s is not ignored on %s", mask, t)
		}
		p.syncSilenceForTarget(h, req.User, t)
		return &plugin.ActionResult{Message: fmt.Sprintf("No longer ignoring %s on %s", strings.Join(removed, ", "), t)}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

// mask is a compiled, case-folded ignore mask.
type mask struct {
	pattern string
	// full masks match nick!user@host, others the nick only.
	full bool
}

func compileMasks(raw string) []mask {
	var out []mask
	for _, m := range splitList(raw) {
		out = append(out, compileMask(m))
	}
	return out
}

func compileMask(m string) mask {
	m = fold(m)
	if !strings.ContainsAny(m, "!@") {
		return mask{pattern: m}
	}
	nick, userhost, hasBang := strings.Cut(m, "!")
	if !hasBang {
		// "user@host"
		nick, userhost = "*", m
	}
	if nick == "" {
		nick = "*"
	}
	user, host, hasAt := strings.Cut(userhost, "@")
	if !hasAt {
		host = "*"
	}
	if user == "" {
		user = "*"
	}
	if host == "" {
		host = "*"
	}
	return mask{pattern: nick + "!" + user + "@" + host, full: true}
}

// subject is a folded message prefix to match masks against.
type subject struct {
	nick, full string
}

func newSubject(pfx *irc.Prefix) subject {
	nick := fold(pfx.Name)
	return subject{nick: nick, full: nick + "!" + fold(pfx.User) + "@" + fold(pfx.Host)}
}

func matchAny(masks []mask, s subject) bool {
	for _, m := range masks {
		target := s.nick
		if m.full {
			target = s.full
		}
		if globMatch(m.pattern, target) {
			return true
		}
	}
	return false
}

// globMatch reports whether s matches pattern, where "*" matches any
// sequence of bytes and "?" a single byte.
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

// fold applies RFC 1459 case folding.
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
