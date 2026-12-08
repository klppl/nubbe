// Package clientnotify implements a Nubbe plugin (modeled after ZNC's
// clientnotify module) that alerts a user's other connected clients with a
// BouncerServ NOTICE when another client connects from a new IP address (or on
// every connect/disconnect, if configured).
package clientnotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin"
)

const (
	pluginName  = "clientnotify"
	storeKeyIPs = "known_ips"
	maxKnownIPs = 50
)

var bouncerPrefix = &irc.Prefix{
	Name: "BouncerServ",
	User: "BouncerServ",
	Host: "BouncerServ",
}

func init() {
	plugin.Register(New)
}

type knownIP struct {
	IP       string    `json:"ip"`
	LastSeen time.Time `json:"last_seen"`
}

type userIPState struct {
	ips   []knownIP
	dirty bool
	gen   uint64
}

// Plugin tracks recently seen client IPs per user in Host.Store and sends
// BouncerServ NOTICEs to other connected clients on new connections.
type Plugin struct {
	nowFn     func() time.Time
	mu        sync.Mutex
	persistMu sync.Mutex
	host      plugin.Host
	cache     map[string]*userIPState
	dirty     chan struct{}
}

var (
	_ plugin.Plugin           = (*Plugin)(nil)
	_ plugin.Describer        = (*Plugin)(nil)
	_ plugin.SettingsProvider = (*Plugin)(nil)
	_ plugin.Initializer      = (*Plugin)(nil)
	_ plugin.ConnectionHook   = (*Plugin)(nil)
	_ plugin.CommandProvider  = (*Plugin)(nil)
	_ plugin.PanelProvider    = (*Plugin)(nil)
	_ plugin.ActionProvider   = (*Plugin)(nil)
)

// New returns a new clientnotify plugin instance.
func New() plugin.Plugin {
	return &Plugin{
		nowFn: time.Now,
		cache: make(map[string]*userIPState),
		dirty: make(chan struct{}, 1),
	}
}

// Name returns "clientnotify".
func (p *Plugin) Name() string { return pluginName }

// Init implements plugin.Initializer.
func (p *Plugin) Init(ctx context.Context, host plugin.Host) error {
	p.mu.Lock()
	p.host = host
	if p.cache == nil {
		p.cache = make(map[string]*userIPState)
	}
	if p.dirty == nil {
		p.dirty = make(chan struct{}, 1)
	}
	dirtyCh := p.dirty
	p.mu.Unlock()

	go p.writer(ctx, host, dirtyCh)
	return nil
}

func (p *Plugin) writer(ctx context.Context, host plugin.Host, dirtyCh <-chan struct{}) {
	for {
		select {
		case <-dirtyCh:
			p.flushDirty(ctx, host)
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			p.flushDirty(flushCtx, host)
			cancel()
			return
		}
	}
}

func (p *Plugin) flushDirty(ctx context.Context, host plugin.Host) {
	if host == nil {
		return
	}
	store := host.Store()
	for {
		p.persistMu.Lock()
		p.mu.Lock()
		var targetUser string
		var snap []knownIP
		var snapGen uint64
		for user, st := range p.cache {
			if st.dirty {
				targetUser = user
				snap = slices.Clone(st.ips)
				snapGen = st.gen
				st.dirty = false
				break
			}
		}
		p.mu.Unlock()

		if targetUser == "" {
			p.persistMu.Unlock()
			return
		}

		err := persistKnownIPs(ctx, store, targetUser, snap)
		p.persistMu.Unlock()

		if err != nil {
			if host.Logger() != nil {
				host.Logger().Warn("clientnotify: failed to store known IPs",
					"user", targetUser,
					"err", err,
				)
			}
			p.mu.Lock()
			if st := p.cache[targetUser]; st != nil && st.gen == snapGen {
				st.dirty = true
			}
			p.mu.Unlock()
			return
		}
	}
}

func persistKnownIPs(ctx context.Context, store plugin.Store, user string, ips []knownIP) error {
	if len(ips) == 0 {
		return store.Delete(ctx, user, "", storeKeyIPs)
	}
	raw, err := json.Marshal(ips)
	if err != nil {
		return err
	}
	return store.Set(ctx, user, "", storeKeyIPs, string(raw))
}

func (p *Plugin) ensureLoaded(store plugin.Store, user string) {
	p.mu.Lock()
	_, ok := p.cache[user]
	p.mu.Unlock()
	if ok {
		return
	}
	ips := loadKnownIPs(store, user)
	p.mu.Lock()
	if _, ok := p.cache[user]; !ok {
		if p.cache == nil {
			p.cache = make(map[string]*userIPState)
		}
		p.cache[user] = &userIPState{ips: ips}
	}
	p.mu.Unlock()
}

func (p *Plugin) getHost() plugin.Host {
	p.mu.Lock()
	h := p.host
	p.mu.Unlock()
	return h
}

// Description returns a one-line description for UIs.
func (p *Plugin) Description() string {
	return "Notify other connected clients when a client connects from a new IP."
}

// Settings declares the user-editable clientnotify settings.
func (p *Plugin) Settings() []plugin.Setting {
	return []plugin.Setting{
		{
			Key:     "new-ip-only",
			Label:   "New IPs only",
			Help:    "Only notify when a client connects from an IP not in the last 50 known IPs.",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeUser,
			Default: "true",
		},
		{
			Key:     "notify-disconnect",
			Label:   "Notify on disconnect",
			Help:    "Also notify remaining connected clients when a client disconnects.",
			Type:    plugin.SettingBool,
			Scope:   plugin.ScopeUser,
			Default: "false",
		},
	}
}

// Commands returns the BouncerServ commands for managing known client IPs.
func (p *Plugin) Commands() []plugin.Command {
	return []plugin.Command{
		{
			Name:    "clientnotify",
			Usage:   "list|clear",
			Desc:    "list or clear known client IP addresses",
			Handler: p.handleCommand,
		},
	}
}

func (p *Plugin) handleCommand(ctx context.Context, cmdCtx *plugin.CommandContext, args []string) error {
	if cmdCtx == nil || cmdCtx.Host == nil {
		return errors.New("clientnotify: missing command context")
	}
	if cmdCtx.User == "" {
		return errors.New("clientnotify: command requires a user")
	}
	if len(args) == 0 {
		return errors.New("usage: clientnotify list|clear")
	}

	switch strings.ToLower(args[0]) {
	case "list":
		ips := p.listKnownIPs(cmdCtx.Host.Store(), cmdCtx.User)
		if len(ips) == 0 {
			cmdCtx.Reply("no known client IPs")
			return nil
		}
		cmdCtx.Reply(fmt.Sprintf("known client IPs (%d):", len(ips)))
		for _, entry := range ips {
			cmdCtx.Reply(fmt.Sprintf("  %s (last seen %s)", entry.IP, entry.LastSeen.UTC().Format(time.RFC3339)))
		}
		return nil

	case "clear":
		if err := p.clearKnownIPs(ctx, cmdCtx.Host.Store(), cmdCtx.User); err != nil {
			return err
		}
		cmdCtx.Reply("cleared known client IPs")
		return nil

	default:
		return errors.New("usage: clientnotify list|clear")
	}
}

func (p *Plugin) listKnownIPs(store plugin.Store, user string) []knownIP {
	p.ensureLoaded(store, user)
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.cache[user]
	if st == nil {
		return nil
	}
	return slices.Clone(st.ips)
}

func (p *Plugin) clearKnownIPs(ctx context.Context, store plugin.Store, user string) error {
	p.ensureLoaded(store, user)
	p.persistMu.Lock()
	defer p.persistMu.Unlock()

	p.mu.Lock()
	st := p.cache[user]
	prev := slices.Clone(st.ips)
	st.ips = nil
	st.dirty = false
	st.gen++
	gen := st.gen
	p.mu.Unlock()

	if err := store.Delete(ctx, user, "", storeKeyIPs); err != nil {
		p.mu.Lock()
		if cur := p.cache[user]; cur != nil && cur.gen == gen {
			cur.ips = prev
		}
		p.mu.Unlock()
		return fmt.Errorf("clientnotify: failed to clear known IPs: %w", err)
	}
	return nil
}

func (p *Plugin) forgetIP(ctx context.Context, store plugin.Store, user, rawIP string) (string, error) {
	ip := normalizeIP(rawIP)
	if ip == "" {
		return "", errors.New("IP address is required")
	}
	p.ensureLoaded(store, user)
	p.persistMu.Lock()
	defer p.persistMu.Unlock()

	p.mu.Lock()
	st := p.cache[user]
	idx := slices.IndexFunc(st.ips, func(e knownIP) bool { return e.IP == ip })
	if idx < 0 {
		p.mu.Unlock()
		return "", fmt.Errorf("IP %s is not in the known list", ip)
	}
	prev := slices.Clone(st.ips)
	st.ips = slices.Delete(slices.Clone(st.ips), idx, idx+1)
	next := slices.Clone(st.ips)
	st.dirty = false
	st.gen++
	gen := st.gen
	p.mu.Unlock()

	if err := persistKnownIPs(ctx, store, user, next); err != nil {
		p.mu.Lock()
		if cur := p.cache[user]; cur != nil && cur.gen == gen {
			cur.ips = prev
		}
		p.mu.Unlock()
		return "", fmt.Errorf("clientnotify: failed to update known IPs: %w", err)
	}
	return "Forgot client IP " + ip, nil
}

// Panels implements plugin.PanelProvider.
func (p *Plugin) Panels(_ context.Context, req *plugin.UIRequest) ([]plugin.Panel, error) {
	if req.Scope != plugin.ScopeUser {
		return nil, nil
	}
	h := p.getHost()
	if h == nil {
		return nil, nil
	}
	ips := p.listKnownIPs(h.Store(), req.User)
	rows := make([]plugin.PanelRow, 0, len(ips))
	for _, entry := range ips {
		rows = append(rows, plugin.PanelRow{
			Cells: []string{entry.IP, entry.LastSeen.UTC().Format(time.RFC3339)},
			Actions: []plugin.RowAction{{
				Action: "forget",
				Label:  "Forget",
				Values: map[string]string{"ip": entry.IP},
			}},
		})
	}
	return []plugin.Panel{{
		Key:     "known-ips",
		Title:   "Known client IPs",
		Columns: []string{"IP", "Last seen"},
		Rows:    rows,
		Empty:   "No known client IPs.",
	}}, nil
}

// Actions implements plugin.ActionProvider.
func (p *Plugin) Actions() []plugin.Action {
	return []plugin.Action{
		{
			Key:   "forget",
			Label: "Forget IP",
			Help:  "Remove one IP address from the known client IP list.",
			Scope: plugin.ScopeUser,
			Fields: []plugin.Setting{
				{Key: "ip", Label: "IP address", Type: plugin.SettingText},
			},
		},
		{
			Key:     "forget-all",
			Label:   "Forget all",
			Help:    "Clear all known client IP addresses.",
			Scope:   plugin.ScopeUser,
			Danger:  true,
			Confirm: "Forget all known client IP addresses? Your next connection from any IP will trigger a notification.",
		},
	}
}

// RunAction implements plugin.ActionProvider.
func (p *Plugin) RunAction(ctx context.Context, key string, req *plugin.UIRequest) (*plugin.ActionResult, error) {
	h := p.getHost()
	if h == nil {
		return nil, errors.New("plugin not initialized")
	}
	switch key {
	case "forget":
		msg, err := p.forgetIP(ctx, h.Store(), req.User, req.Values["ip"])
		if err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: msg}, nil
	case "forget-all":
		if err := p.clearKnownIPs(ctx, h.Store(), req.User); err != nil {
			return nil, err
		}
		return &plugin.ActionResult{Message: "Cleared known client IPs"}, nil
	default:
		return nil, plugin.ErrUnknownAction
	}
}

func (p *Plugin) OnUpstreamConnected(context.Context, *plugin.ConnEvent)    {}
func (p *Plugin) OnUpstreamDisconnected(context.Context, *plugin.ConnEvent) {}

// OnDownstreamConnected records the client's IP in persistent storage and, if
// warranted by settings, notifies the user's other connected clients.
func (p *Plugin) OnDownstreamConnected(ctx context.Context, ev *plugin.ConnEvent) {
	if ev == nil || ev.Host == nil || ev.User == "" {
		return
	}

	ip := normalizeIP(ev.RemoteIP)
	isNew := false
	if ip != "" {
		isNew = p.recordIP(ev.Host.Store(), ev.User, ip)
	}

	newIPOnly := ev.Host.Setting(ev.User, ev.Network, "new-ip-only") != "false"
	if newIPOnly && !isNew {
		return
	}

	displayIP := ip
	if displayIP == "" {
		displayIP = "unknown"
	}
	text := formatEventText("connected", displayIP, ev.Network)
	p.notifyOtherClients(ev.Host, ev.User, ev.Network, ev.ClientID, true, text)
}

// OnDownstreamDisconnected notifies remaining connected clients when
// notify-disconnect is enabled.
func (p *Plugin) OnDownstreamDisconnected(_ context.Context, ev *plugin.ConnEvent) {
	if ev == nil || ev.Host == nil || ev.User == "" {
		return
	}
	if ev.Host.Setting(ev.User, ev.Network, "notify-disconnect") != "true" {
		return
	}
	displayIP := normalizeIP(ev.RemoteIP)
	if displayIP == "" {
		displayIP = "unknown"
	}
	text := formatEventText("disconnected", displayIP, ev.Network)
	p.notifyOtherClients(ev.Host, ev.User, ev.Network, ev.ClientID, false, text)
}

func (p *Plugin) recordIP(store plugin.Store, user, ip string) bool {
	now := p.now().UTC()
	p.ensureLoaded(store, user)

	p.mu.Lock()
	st := p.cache[user]
	ips := slices.Clone(st.ips)
	isNew := true
	for i := range ips {
		if ips[i].IP == ip {
			ips[i].LastSeen = now
			isNew = false
			break
		}
	}
	if isNew {
		ips = append(ips, knownIP{IP: ip, LastSeen: now})
	}

	sort.SliceStable(ips, func(i, j int) bool {
		return ips[i].LastSeen.After(ips[j].LastSeen)
	})
	if len(ips) > maxKnownIPs {
		ips = ips[:maxKnownIPs]
	}

	st.ips = ips
	st.dirty = true
	st.gen++
	dirtyCh := p.dirty
	p.mu.Unlock()

	if dirtyCh != nil {
		select {
		case dirtyCh <- struct{}{}:
		default:
		}
	}
	return isNew
}

func loadKnownIPs(store plugin.Store, user string) []knownIP {
	raw, ok := store.Get(user, "", storeKeyIPs)
	if !ok || raw == "" {
		return nil
	}
	var ips []knownIP
	if err := json.Unmarshal([]byte(raw), &ips); err != nil {
		return nil
	}
	return ips
}

// notifyOtherClients sends a BouncerServ NOTICE to connected clients other
// than the one that triggered the event. On connect, ClientCount already
// includes the connecting client; on disconnect, it already excludes it.
func (p *Plugin) notifyOtherClients(host plugin.Host, user, eventNet string, excludeClientID uint64, isConnect bool, text string) {
	total := host.ClientCount(user, "")
	if isConnect {
		if total <= 1 {
			return
		}
	} else {
		if total <= 0 {
			return
		}
	}

	notice := &irc.Message{
		Prefix:  bouncerPrefix.Copy(),
		Command: "NOTICE",
		Params:  []string{"*", text},
	}

	nets := host.Networks(user)
	if eventNet != "" && !slices.Contains(nets, eventNet) {
		nets = append(slices.Clone(nets), eventNet)
	}

	boundTotal := 0
	for _, netName := range nets {
		c := host.ClientCount(user, netName)
		boundTotal += c
		if c <= 0 {
			continue
		}
		if isConnect && netName == eventNet && c <= 1 {
			// The only client on this network is the one that just connected.
			continue
		}
		if err := host.SendToOtherDownstreams(user, netName, excludeClientID, notice); err != nil && host.Logger() != nil {
			host.Logger().Warn("clientnotify: failed to send notice",
				"user", user,
				"network", netName,
				"err", err,
			)
		}
	}

	unbound := total - boundTotal
	if unbound > 0 && (!isConnect || eventNet != "" || unbound > 1) {
		if err := host.SendToOtherDownstreams(user, "", excludeClientID, notice); err != nil && host.Logger() != nil {
			host.Logger().Warn("clientnotify: failed to send notice to unbound clients",
				"user", user,
				"err", err,
			)
		}
	}
}

func formatEventText(action, ip, network string) string {
	if network != "" {
		return fmt.Sprintf("client %s from %s (network %s)", action, ip, network)
	}
	return fmt.Sprintf("client %s from %s", action, ip)
}

func normalizeIP(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap().String()
	}
	return s
}

func (p *Plugin) now() time.Time {
	if p.nowFn != nil {
		return p.nowFn()
	}
	return time.Now()
}
