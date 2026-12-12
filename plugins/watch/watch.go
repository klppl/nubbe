// Package watch keeps a "last seen" record of chosen nicks and tells the
// user's clients when they join, part, quit or change nick.
//
// The bouncer is always connected, so the record covers the time no client
// is attached: "seen <nick>" answers when and where a watched nick was last
// active. Only watched nicks are tracked and message texts are not stored.
// Records are kept in plugin storage; writes are throttled to at most one per
// nick per minute and flushed when the network disconnects or the bouncer
// shuts down.
//
// It is a port of the watch.lua plugin of the stugan web IRC client.
package watch

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const pluginName = "watch"

// Setting keys.
const (
	keyNicks  = "nicks"
	keyNotify = "notify"
)

// seenPrefix prefixes the Store keys of last-seen records.
const seenPrefix = "seen:"

const (
	defaultWriteInterval = time.Minute
	defaultFlushInterval = 15 * time.Second
	storeTimeout         = 10 * time.Second
)

var bouncerPrefix = &irc.Prefix{Name: "BouncerServ", User: "BouncerServ", Host: "BouncerServ"}

func init() {
	plugin.Register(New)
}

// record is a last-seen record, stored as JSON.
type record struct {
	Nick   string `json:"nick"`
	Time   int64  `json:"t"`
	What   string `json:"what"`            // message, join, part, kick, quit, nick
	Where  string `json:"where,omitempty"` // channel, if any
	Detail string `json:"detail,omitempty"`
}

type cacheKey struct {
	user, network, nick string // nick is casemapped
}

type entry struct {
	rec       record
	dirty     bool
	gen       uint64
	lastWrite time.Time
}

type listCache struct {
	raw string
	set map[string]bool
}

// Plugin is the watch plugin. A single instance serves every user.
type Plugin struct {
	editMu    sync.Mutex // serializes watch-list read-modify-write edits
	persistMu sync.Mutex // serializes seen: store Set/Delete operations
	mu        sync.Mutex
	host      plugin.Host
	cache     map[cacheKey]*entry
	lists     map[string]listCache // user\x00network -> parsed nicks setting
	kick      chan flushRequest

	writeInterval time.Duration
	flushInterval time.Duration
	now           func() time.Time
}

type flushRequest struct {
	user, network string
	force         bool
	evict         bool
}

var (
	_ plugin.Plugin              = (*Plugin)(nil)
	_ plugin.Describer           = (*Plugin)(nil)
	_ plugin.SettingsProvider    = (*Plugin)(nil)
	_ plugin.CommandProvider     = (*Plugin)(nil)
	_ plugin.Initializer         = (*Plugin)(nil)
	_ plugin.ConnectionHook      = (*Plugin)(nil)
	_ plugin.UpstreamMessageHook = (*Plugin)(nil)
	_ plugin.PanelProvider       = (*Plugin)(nil)
	_ plugin.ActionProvider      = (*Plugin)(nil)
)

// New returns a new watch plugin.
func New() plugin.Plugin {
	return &Plugin{
		cache:         make(map[cacheKey]*entry),
		lists:         make(map[string]listCache),
		kick:          make(chan flushRequest, 64),
		writeInterval: defaultWriteInterval,
		flushInterval: defaultFlushInterval,
		now:           time.Now,
	}
}

// Name returns "watch".
func (p *Plugin) Name() string { return pluginName }

// Description implements plugin.Describer.
func (p *Plugin) Description() string {
	return "Watch nicks: last-seen records (seen <nick>) and join/part/quit alerts"
}

// Settings implements plugin.SettingsProvider.
func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{Key: keyNicks, Label: "Watched nicks", Help: "One nick per line", Type: plugin.SettingList, Scope: plugin.ScopeNetwork},
		{Key: keyNotify, Label: "Notify", Help: "Tell your clients when a watched nick joins, parts, quits or changes nick", Type: plugin.SettingBool, Scope: plugin.ScopeNetwork, Default: "true"},
	}
}

// Init starts the background writer.
func (p *Plugin) Init(ctx context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.host = host
	p.mu.Unlock()
	go p.writer(ctx)
	return nil
}

func (p *Plugin) getHost() plugin.Host {
	p.mu.Lock()
	h := p.host
	p.mu.Unlock()
	return h
}

func (p *Plugin) writer(ctx context.Context) {
	ticker := time.NewTicker(p.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// Best effort: the database is closed only after users stop.
			p.flush(func(cacheKey) bool { return true }, true, false, "")
			return
		case <-ticker.C:
			p.flush(func(cacheKey) bool { return true }, false, false, "")
		case req := <-p.kick:
			evictListKey := ""
			if req.evict && req.user != "" {
				evictListKey = req.user + "\x00" + req.network
			}
			p.flush(func(k cacheKey) bool {
				return req.user == "" || (k.user == req.user && k.network == req.network)
			}, req.force, req.evict, evictListKey)
		}
	}
}

// flush writes dirty records matching filter whose last write is older than
// writeInterval (or all of them with force). When evict is true, clean cache
// entries matching filter (and evictListKey, if non-empty) are evicted after
// flushing.
func (p *Plugin) flush(filter func(cacheKey) bool, force, evict bool, evictListKey string) {
	p.mu.Lock()
	host := p.host
	now := p.now()
	var keys []cacheKey
	for k, e := range p.cache {
		if !e.dirty || !filter(k) || (!force && now.Sub(e.lastWrite) < p.writeInterval) {
			continue
		}
		keys = append(keys, k)
	}
	p.mu.Unlock()
	if host == nil {
		return
	}

	for _, k := range keys {
		p.persistMu.Lock()
		p.mu.Lock()
		e := p.cache[k]
		if e == nil || !e.dirty || (!force && now.Sub(e.lastWrite) < p.writeInterval) {
			p.mu.Unlock()
			p.persistMu.Unlock()
			continue
		}
		b, err := json.Marshal(e.rec)
		if err != nil {
			p.mu.Unlock()
			p.persistMu.Unlock()
			continue
		}
		gen := e.gen
		prevLastWrite := e.lastWrite
		e.dirty = false
		e.lastWrite = now
		p.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
		err = host.Store().Set(ctx, k.user, k.network, seenPrefix+k.nick, string(b))
		cancel()
		p.persistMu.Unlock()

		if err != nil {
			host.Logger().Warn("watch: failed to store last-seen record", "user", k.user, "network", k.network, "err", err)
			p.mu.Lock()
			if cur := p.cache[k]; cur != nil && cur.gen == gen {
				cur.dirty = true
				cur.lastWrite = prevLastWrite
			}
			p.mu.Unlock()
		}
	}

	if evict {
		p.mu.Lock()
		for k, e := range p.cache {
			if filter(k) && !e.dirty {
				delete(p.cache, k)
			}
		}
		if evictListKey != "" {
			delete(p.lists, evictListKey)
		}
		p.mu.Unlock()
	}
}

func (p *Plugin) request(req flushRequest) {
	select {
	case p.kick <- req:
	default: // the periodic flush catches up
	}
}

// ircLower lowercases s with RFC 1459 casemapping.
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

func splitNicks(raw string) []string {
	var out []string
	for _, n := range strings.Split(raw, "\n") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// watched returns the casemapped set of watched nicks. Called with p.mu held.
func (p *Plugin) watchedLocked(raw, user, network string) map[string]bool {
	key := user + "\x00" + network
	if lc, ok := p.lists[key]; ok && lc.raw == raw {
		return lc.set
	}
	set := make(map[string]bool)
	for _, n := range splitNicks(raw) {
		set[ircLower(n)] = true
	}
	p.lists[key] = listCache{raw: raw, set: set}
	return set
}

func channelTarget(target, channelTypes, statusMsg string) (string, bool) {
	if statusMsg != "" {
		target = strings.TrimLeft(target, statusMsg)
	}
	if target == "" {
		return "", false
	}
	if channelTypes == "" {
		channelTypes = "#&!+"
	}
	if strings.ContainsRune(channelTypes, rune(target[0])) {
		return target, true
	}
	return "", false
}

// OnUpstreamMessage records activity of watched nicks.
func (p *Plugin) OnUpstreamMessage(_ context.Context, ev *plugin.MessageEvent) plugin.Verdict {
	msg := ev.Msg
	if msg.Prefix == nil || msg.Prefix.Name == "" || ev.Network == "" {
		return plugin.Continue
	}
	if msg.Prefix.User == "" && msg.Prefix.Host == "" && strings.Contains(msg.Prefix.Name, ".") {
		return plugin.Continue // from a server
	}
	switch msg.Command {
	case "PRIVMSG", "NOTICE", "JOIN", "PART", "KICK", "QUIT", "NICK":
	default:
		return plugin.Continue
	}
	nick := msg.Prefix.Name
	param := func(i int) string {
		if i < len(msg.Params) {
			return msg.Params[i]
		}
		return ""
	}

	raw := ev.Host.Setting(ev.User, ev.Network, keyNicks)
	if raw == "" {
		return plugin.Continue
	}
	notify := msg.Command != "PRIVMSG" && msg.Command != "NOTICE" &&
		ev.Host.Setting(ev.User, ev.Network, keyNotify) == "true"
	p.mu.Lock()
	defer p.mu.Unlock()
	set := p.watchedLocked(raw, ev.User, ev.Network)
	if len(set) == 0 {
		return plugin.Continue
	}
	now := p.now().Unix()
	var notice string

	switch msg.Command {
	case "PRIVMSG", "NOTICE":
		if !set[ircLower(nick)] {
			return plugin.Continue
		}
		where := ""
		if ch, ok := channelTarget(param(0), ev.ChannelTypes, ev.StatusMsg); ok {
			where = ch
		}
		p.seenLocked(ev.User, ev.Network, record{Nick: nick, Time: now, What: "message", Where: where})
	case "JOIN":
		if !set[ircLower(nick)] {
			return plugin.Continue
		}
		p.seenLocked(ev.User, ev.Network, record{Nick: nick, Time: now, What: "join", Where: param(0)})
		notice = fmt.Sprintf("%s (%s) joined %s", nick, msg.Prefix.String(), param(0))
	case "PART":
		if !set[ircLower(nick)] {
			return plugin.Continue
		}
		p.seenLocked(ev.User, ev.Network, record{Nick: nick, Time: now, What: "part", Where: param(0), Detail: param(1)})
		notice = fmt.Sprintf("%s left %s", nick, param(0))
		if r := param(1); r != "" {
			notice += " (" + r + ")"
		}
	case "KICK":
		kicked := param(1)
		if !set[ircLower(kicked)] {
			return plugin.Continue
		}
		p.seenLocked(ev.User, ev.Network, record{Nick: kicked, Time: now, What: "kick", Where: param(0), Detail: nick})
		notice = fmt.Sprintf("%s was kicked from %s by %s", kicked, param(0), nick)
	case "QUIT":
		if !set[ircLower(nick)] {
			return plugin.Continue
		}
		p.seenLocked(ev.User, ev.Network, record{Nick: nick, Time: now, What: "quit", Detail: param(0)})
		notice = nick + " quit"
		if r := param(0); r != "" {
			notice += " (" + r + ")"
		}
	case "NICK":
		newNick := param(0)
		oldWatched, newWatched := set[ircLower(nick)], set[ircLower(newNick)]
		if !oldWatched && !newWatched {
			return plugin.Continue
		}
		if oldWatched {
			p.seenLocked(ev.User, ev.Network, record{Nick: nick, Time: now, What: "nick_to", Detail: newNick})
		}
		if newWatched {
			p.seenLocked(ev.User, ev.Network, record{Nick: newNick, Time: now, What: "nick_from", Detail: nick})
		}
		notice = nick + " is now known as " + newNick
	}

	if notice != "" && notify {
		msg := &irc.Message{
			Prefix:  bouncerPrefix.Copy(),
			Command: "NOTICE",
			Params:  []string{"*", "watch: " + notice},
		}
		if err := ev.Host.SendToDownstreams(ev.User, ev.Network, msg); err != nil {
			ev.Host.Logger().Warn("watch: failed to notify clients", "user", ev.User, "network", ev.Network, "err", err)
		}
	}
	return plugin.Continue
}

// seenLocked updates the in-memory record and schedules a write.
func (p *Plugin) seenLocked(user, network string, rec record) {
	k := cacheKey{user, network, ircLower(rec.Nick)}
	e := p.cache[k]
	if e == nil {
		e = &entry{}
		p.cache[k] = e
	}
	e.rec = rec
	e.dirty = true
	e.gen++
	if p.now().Sub(e.lastWrite) >= p.writeInterval {
		p.request(flushRequest{user: user, network: network})
	}
}

// OnUpstreamDisconnected flushes the network's pending records and evicts
// clean cache entries.
func (p *Plugin) OnUpstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	p.request(flushRequest{user: ev.User, network: ev.Network, force: true, evict: true})
}

func (p *Plugin) OnUpstreamConnected(context.Context, *plugin.ConnEvent)      {}
func (p *Plugin) OnDownstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *Plugin) OnDownstreamDisconnected(context.Context, *plugin.ConnEvent) {}

// lookup returns the last-seen record of nick, from memory or storage.
func (p *Plugin) lookup(h plugin.Host, user, network, nick string) (record, bool) {
	k := cacheKey{user, network, ircLower(nick)}
	p.mu.Lock()
	e := p.cache[k]
	var rec record
	if e != nil {
		rec = e.rec
	}
	p.mu.Unlock()
	if e != nil {
		return rec, true
	}
	raw, ok := h.Store().Get(user, network, seenPrefix+k.nick)
	if !ok {
		return record{}, false
	}
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return record{}, false
	}
	return rec, true
}

func (p *Plugin) describeWhen(rec record) string {
	t := time.Unix(rec.Time, 0)
	ago := p.now().Sub(t).Round(time.Second)
	if ago < 0 {
		ago = 0
	}
	return fmt.Sprintf("%s ago (%s)", formatAgo(ago), t.UTC().Format("2006-01-02 15:04 MST"))
}

func describeWhat(rec record) string {
	switch rec.What {
	case "message":
		if rec.Where != "" {
			return "talking in " + rec.Where
		}
		return "sending you a private message"
	case "join":
		return "joining " + rec.Where
	case "part":
		return "leaving " + rec.Where
	case "kick":
		return "being kicked from " + rec.Where + " by " + rec.Detail
	case "quit":
		if rec.Detail != "" {
			return "quitting (" + rec.Detail + ")"
		}
		return "quitting"
	case "nick_to":
		return "changing nick to " + rec.Detail
	case "nick_from":
		return "changing nick from " + rec.Detail
	case "nick":
		return "changing nick (" + rec.Detail + ")"
	default:
		return rec.What
	}
}

func (p *Plugin) describe(rec record) string {
	return p.describeWhen(rec) + ", " + describeWhat(rec)
}

func formatAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// Commands implements plugin.CommandProvider.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{Name: "watch list", Usage: "[-network <name>]", Desc: "list watched nicks and when they were last seen", Handler: p.cmdList},
		{Name: "watch add", Usage: "[-network <name>] <nick>...", Desc: "watch nicks", Handler: p.cmdAdd},
		{Name: "watch del", Usage: "[-network <name>] <nick>...", Desc: "stop watching nicks and forget their last-seen records", Handler: p.cmdDel},
		{Name: "seen", Usage: "[-network <name>] <nick>", Desc: "show when a watched nick was last seen", Handler: p.cmdSeen},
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
		if !slices.Contains(cc.Host.Networks(cc.User), network) {
			return "", nil, fmt.Errorf("unknown network %q", network)
		}
	}
	if network == "" {
		return "", nil, fmt.Errorf("no network: connect to a network or pass -network <name>")
	}
	return network, args, nil
}

func (p *Plugin) cmdList(_ context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: watch list [-network <name>]")
	}
	nicks := splitNicks(cc.Host.Setting(cc.User, network, keyNicks))
	if len(nicks) == 0 {
		cc.Reply("watch: not watching anyone on " + network + " (use \"watch add <nick>\")")
		return nil
	}
	cc.Reply(fmt.Sprintf("watch: %d nick(s) on %s:", len(nicks), network))
	for _, n := range nicks {
		info := "never seen"
		if rec, ok := p.lookup(cc.Host, cc.User, network, n); ok {
			info = "last seen " + p.describe(rec)
		}
		cc.Reply("  " + n + ": " + info)
	}
	return nil
}

func (p *Plugin) addNicks(ctx context.Context, h plugin.Host, user, network string, candidates []string, strict bool) ([]string, error) {
	p.editMu.Lock()
	defer p.editMu.Unlock()
	nicks := splitNicks(h.Setting(user, network, keyNicks))
	have := make(map[string]bool, len(nicks))
	for _, n := range nicks {
		have[ircLower(n)] = true
	}
	var added []string
	for _, n := range candidates {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if strings.ContainsAny(n, " ,*?!@") {
			if strict {
				return nil, fmt.Errorf("invalid nick %q", n)
			}
			continue
		}
		if have[ircLower(n)] {
			continue
		}
		have[ircLower(n)] = true
		nicks = append(nicks, n)
		added = append(added, n)
	}
	if len(added) == 0 {
		return nil, nil
	}
	if err := h.SetSetting(ctx, user, network, keyNicks, strings.Join(nicks, "\n")); err != nil {
		return nil, err
	}
	return added, nil
}

func (p *Plugin) removeNicks(ctx context.Context, h plugin.Host, user, network string, targets []string) ([]string, error) {
	p.editMu.Lock()
	defer p.editMu.Unlock()
	del := make(map[string]bool, len(targets))
	for _, n := range targets {
		if n = strings.TrimSpace(n); n != "" {
			del[ircLower(n)] = true
		}
	}
	var keep, removed []string
	for _, n := range splitNicks(h.Setting(user, network, keyNicks)) {
		if del[ircLower(n)] {
			removed = append(removed, n)
		} else {
			keep = append(keep, n)
		}
	}
	if len(removed) == 0 {
		return nil, nil
	}
	if err := h.SetSetting(ctx, user, network, keyNicks, strings.Join(keep, "\n")); err != nil {
		return nil, err
	}
	for _, n := range removed {
		k := cacheKey{user, network, ircLower(n)}
		p.persistMu.Lock()
		p.mu.Lock()
		delete(p.cache, k)
		p.mu.Unlock()
		err := h.Store().Delete(ctx, user, network, seenPrefix+k.nick)
		p.persistMu.Unlock()
		if err != nil {
			return removed, err
		}
	}
	return removed, nil
}

func (p *Plugin) cmdAdd(ctx context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: watch add [-network <name>] <nick>...")
	}
	added, err := p.addNicks(ctx, cc.Host, cc.User, network, args, true)
	if err != nil {
		return err
	}
	if len(added) == 0 {
		cc.Reply("watch: nothing to add")
		return nil
	}
	cc.Reply("watch: now watching " + strings.Join(added, ", ") + " on " + network)
	return nil
}

func (p *Plugin) cmdDel(ctx context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: watch del [-network <name>] <nick>...")
	}
	removed, err := p.removeNicks(ctx, cc.Host, cc.User, network, args)
	if err != nil {
		return err
	}
	if len(removed) == 0 {
		cc.Reply("watch: none of those nicks are watched on " + network)
		return nil
	}
	cc.Reply("watch: no longer watching " + strings.Join(removed, ", ") + " on " + network)
	return nil
}

func (p *Plugin) cmdSeen(_ context.Context, cc *plugin.CommandContext, args []string) error {
	network, args, err := networkArg(cc, args)
	if err != nil {
		return err
	}
	if len(args) != 1 {
		return fmt.Errorf("usage: seen [-network <name>] <nick>")
	}
	nick := args[0]
	if rec, ok := p.lookup(cc.Host, cc.User, network, nick); ok {
		cc.Reply(nick + " was last seen " + p.describe(rec))
		return nil
	}
	watched := false
	for _, n := range splitNicks(cc.Host.Setting(cc.User, network, keyNicks)) {
		if ircLower(n) == ircLower(nick) {
			watched = true
		}
	}
	if watched {
		cc.Reply(nick + " has not been seen since you started watching them")
	} else {
		cc.Reply(nick + " is not watched on " + network + ": only watched nicks are tracked (\"watch add " + nick + "\")")
	}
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
	nicks := splitNicks(h.Setting(req.User, req.Network, keyNicks))
	rows := make([]plugin.PanelRow, 0, len(nicks))
	for _, n := range nicks {
		lastSeen := "Never"
		what := "—"
		if rec, ok := p.lookup(h, req.User, req.Network, n); ok {
			lastSeen = p.describeWhen(rec)
			what = describeWhat(rec)
		}
		rows = append(rows, plugin.PanelRow{
			Cells: []string{n, lastSeen, what},
			Actions: []plugin.RowAction{{
				Action: "remove",
				Label:  "Remove",
				Values: map[string]string{"nick": n},
			}},
		})
	}
	return []plugin.Panel{{
		Key:     "watched",
		Title:   "Watched nicks",
		Columns: []string{"Nick", "Last seen", "Where / What"},
		Rows:    rows,
		Empty:   "Not watching any nicks on this network.",
	}}, nil
}

// Actions implements plugin.ActionProvider.
func (p *Plugin) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "watch",
			Label: "Watch nick",
			Help:  "Add one or more nicks to watch on this network.",
			Scope: plugin.ScopeNetwork,
			Fields: []plugin.Setting{
				{Key: "nicks", Label: "Nicks", Help: "One nick per line", Type: plugin.SettingList},
			},
		},
		{
			Key:    "remove",
			Label:  "Remove nick",
			Help:   "Stop watching a nick and forget its last-seen record.",
			Scope:  plugin.ScopeNetwork,
			Danger: true,
			Fields: []plugin.Setting{
				{Key: "nick", Label: "Nick", Type: plugin.SettingText},
			},
		},
	}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	h := p.getHost()
	if h == nil {
		return nil, fmt.Errorf("plugin not initialized")
	}
	switch key {
	case "watch":
		candidates := splitNicks(req.Values["nicks"])
		if len(candidates) == 0 {
			return nil, fmt.Errorf("at least one nick is required")
		}
		added, err := p.addNicks(ctx, h, req.User, req.Network, candidates, true)
		if err != nil {
			return nil, err
		}
		if len(added) == 0 {
			return &plugin.ActionResult{Message: "Already watching those nicks on " + req.Network}, nil
		}
		return &plugin.ActionResult{Message: "Now watching " + strings.Join(added, ", ") + " on " + req.Network}, nil
	case "remove":
		nick := strings.TrimSpace(req.Values["nick"])
		if nick == "" {
			return nil, fmt.Errorf("nick is required")
		}
		removed, err := p.removeNicks(ctx, h, req.User, req.Network, []string{nick})
		if err != nil {
			return nil, err
		}
		if len(removed) == 0 {
			return nil, fmt.Errorf("%s is not watched on %s", nick, req.Network)
		}
		return &plugin.ActionResult{Message: "No longer watching " + strings.Join(removed, ", ") + " on " + req.Network}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}
