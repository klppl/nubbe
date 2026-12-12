package plugin

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
)

// DefaultMaxPanics is the default number of recovered panics after which a
// plugin is automatically disabled.
const DefaultMaxPanics = 10

// PluginConfig selects a registered plugin to enable and supplies its
// key-value configuration.
type PluginConfig struct {
	Name   string
	Config map[string][]string
}

// Options configures a Manager created by NewManager.
type Options struct {
	// Registry is the plugin registry to instantiate plugins from. Defaults to
	// DefaultRegistry when nil.
	Registry *Registry
	// Logger receives error and panic logs. Defaults to slog.Default() when nil.
	Logger *slog.Logger
	// MaxPanics is the number of recovered panics before a plugin is
	// automatically disabled. Defaults to DefaultMaxPanics when <= 0.
	MaxPanics int
	// Reuse retains unchanged entries from a manager using the same backend.
	Reuse *Manager
}

type pluginEntry struct {
	name        string
	plugin      Plugin
	hooks       []string
	commands    []string
	commandDefs []Command
	config      map[string][]string
	cancel      context.CancelFunc
	panics      atomic.Int64
	disabled    atomic.Bool

	description         string
	optIn               bool
	serverOnly          bool
	settings            []Setting
	settingByKey        map[string]Setting
	serverSettings      []Setting
	typedServerSettings bool
	host                *scopedHost // nil until SetBackend
}

// Info describes an enabled plugin managed by a Manager.
type Info struct {
	Name        string
	Description string
	Hooks       []string
	Commands    []string
	Settings    []Setting
	OptIn       bool
	ServerOnly  bool
	Disabled    bool
}

type upstreamMsgEntry struct {
	entry *pluginEntry
	hook  UpstreamMessageHook
}

type upstreamSendEntry struct {
	entry *pluginEntry
	hook  UpstreamSendHook
}

type downstreamSendEntry struct {
	entry *pluginEntry
	hook  DownstreamSendHook
}

type downstreamMsgEntry struct {
	entry *pluginEntry
	hook  DownstreamMessageHook
}

type connEntry struct {
	entry *pluginEntry
	hook  ConnectionHook
}

type cmdEntry struct {
	entry *pluginEntry
	cmd   Command
}

// Manager dispatches lifecycle, message, and command hooks to enabled plugins
// in their configured order.
//
// A nil *Manager is safe to use: all dispatch methods are allocation-free
// no-ops returning Continue or nil.
type Manager struct {
	registry  *Registry
	logger    *slog.Logger
	maxPanics int64

	entries        []*pluginEntry
	byName         map[string]*pluginEntry
	upstreamMsg    []upstreamMsgEntry
	upstreamSend   []upstreamSendEntry
	downstreamSend []downstreamSendEntry
	downstreamMsg  []downstreamMsgEntry
	conn           []connEntry
	auth           []authEntry
	initializers   []initEntry
	reused         map[string]bool
	commands       []cmdEntry
}

// NewManager instantiates and configures the enabled plugins in order and
// precomputes per-hook dispatch tables.
func NewManager(configs []PluginConfig, opts Options) (*Manager, error) {
	reg := opts.Registry
	if reg == nil {
		reg = DefaultRegistry
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	maxPanics := opts.MaxPanics
	if maxPanics <= 0 {
		maxPanics = DefaultMaxPanics
	}

	m := &Manager{
		logger:    logger,
		registry:  reg,
		maxPanics: int64(maxPanics),
		entries:   make([]*pluginEntry, 0, len(configs)),
		byName:    make(map[string]*pluginEntry, len(configs)),
		reused:    make(map[string]bool),
	}

	seenCmds := make(map[string]string)

	for _, pc := range configs {
		if pc.Name == "" {
			return nil, fmt.Errorf("plugin: empty plugin name in config")
		}
		if _, dup := m.byName[pc.Name]; dup {
			return nil, fmt.Errorf("plugin: %q configured more than once", pc.Name)
		}
		var entry *pluginEntry
		if opts.Reuse != nil && opts.Reuse.registry == reg {
			old := opts.Reuse.byName[pc.Name]
			if old != nil && !old.disabled.Load() && maps.EqualFunc(old.config, pc.Config, slices.Equal[[]string]) {
				entry = old
				m.reused[pc.Name] = true
			}
		}
		if entry == nil {
			var err error
			entry, err = newPluginEntry(reg, pc, true)
			if err != nil {
				return nil, err
			}
		}
		p := entry.plugin

		m.entries = append(m.entries, entry)
		m.byName[pc.Name] = entry

		if h, ok := p.(UpstreamMessageHook); ok {
			m.upstreamMsg = append(m.upstreamMsg, upstreamMsgEntry{entry: entry, hook: h})
		}
		if h, ok := p.(UpstreamSendHook); ok {
			m.upstreamSend = append(m.upstreamSend, upstreamSendEntry{entry: entry, hook: h})
		}
		if h, ok := p.(DownstreamSendHook); ok {
			m.downstreamSend = append(m.downstreamSend, downstreamSendEntry{entry: entry, hook: h})
		}
		if h, ok := p.(DownstreamMessageHook); ok {
			m.downstreamMsg = append(m.downstreamMsg, downstreamMsgEntry{entry: entry, hook: h})
		}
		if h, ok := p.(ConnectionHook); ok {
			m.conn = append(m.conn, connEntry{entry: entry, hook: h})
		}
		if h, ok := p.(AuthHook); ok {
			m.auth = append(m.auth, authEntry{entry: entry, hook: h})
		}
		if h, ok := p.(Initializer); ok {
			m.initializers = append(m.initializers, initEntry{entry: entry, init: h})
		}
		for _, cmd := range entry.commandDefs {
			key := strings.ToLower(cmd.Name)
			if prev, exists := seenCmds[key]; exists {
				return nil, fmt.Errorf("plugin: command %q from %q conflicts with %q", cmd.Name, pc.Name, prev)
			}
			seenCmds[key] = pc.Name
			cmd.Handler = m.wrapCommandHandler(entry, cmd)
			m.commands = append(m.commands, cmdEntry{entry: entry, cmd: cmd})
		}
	}

	return m, nil
}

func cloneConfig(cfg map[string][]string) map[string][]string {
	out := make(map[string][]string, len(cfg))
	for k, vals := range cfg {
		out[k] = slices.Clone(vals)
	}
	return out
}

func (m *Manager) log() *slog.Logger {
	if m != nil && m.logger != nil {
		return m.logger
	}
	return slog.Default()
}

func (m *Manager) recordPanic(entry *pluginEntry, hook string, recovered any) {
	count := entry.panics.Add(1)
	m.log().Error("plugin panicked",
		"plugin", entry.name,
		"hook", hook,
		"panic", recovered,
		"panics", count,
		"stack", string(debug.Stack()),
	)
	limit := m.maxPanics
	if limit <= 0 {
		limit = DefaultMaxPanics
	}
	if count >= limit && entry.disabled.CompareAndSwap(false, true) {
		m.log().Error("disabling plugin after repeated panics",
			"plugin", entry.name,
			"panics", count,
			"max_panics", limit,
		)
	}
}

func (m *Manager) wrapCommandHandler(
	entry *pluginEntry,
	cmd Command,
) func(ctx context.Context, cmdCtx *CommandContext, args []string) error {
	handler := cmd.Handler
	return func(ctx context.Context, cmdCtx *CommandContext, args []string) (err error) {
		if entry.disabled.Load() {
			return fmt.Errorf("plugin %q is disabled", entry.name)
		}
		if cmdCtx != nil {
			if !cmd.Admin && cmdCtx.User != "" && !entry.enabledFor(cmdCtx.User, cmdCtx.Network) {
				return fmt.Errorf("plugin %q is not enabled for you (use \"plugin enable %s\")", entry.name, entry.name)
			}
			cmdCtx.Host = entry.hostOr(cmdCtx.Host)
		}
		defer func() {
			if r := recover(); r != nil {
				m.recordPanic(entry, "Command:"+cmd.Name, r)
				err = fmt.Errorf("plugin %q command %q failed unexpectedly", entry.name, cmd.Name)
			}
		}()
		if err := handler(ctx, cmdCtx, args); err != nil {
			if strings.HasPrefix(err.Error(), entry.name+":") {
				return err
			}
			return fmt.Errorf("%s: %w", entry.name, err)
		}
		return nil
	}
}

// Plugins returns the names of enabled plugins in configured order.
func (m *Manager) Plugins() []string {
	if m == nil || len(m.entries) == 0 {
		return nil
	}
	names := make([]string, len(m.entries))
	for i, e := range m.entries {
		names[i] = e.name
	}
	return names
}

// IsDisabled reports whether the named plugin has been disabled (for example
// after exceeding MaxPanics). Returns false for nil managers or unknown names.
func (m *Manager) IsDisabled(name string) bool {
	if m == nil {
		return false
	}
	e, ok := m.byName[name]
	if !ok {
		return false
	}
	return e.disabled.Load()
}

// PluginInfos returns read-only metadata for all enabled plugins in configured
// order. Returns nil for a nil manager or when no plugins are enabled.
func (m *Manager) PluginInfos() []Info {
	if m == nil || len(m.entries) == 0 {
		return nil
	}
	out := make([]Info, len(m.entries))
	for i, e := range m.entries {
		out[i] = Info{
			Name:        e.name,
			Description: e.description,
			Hooks:       slices.Clone(e.hooks),
			Commands:    slices.Clone(e.commands),
			Settings:    slices.Clone(e.settings),
			OptIn:       e.optIn,
			ServerOnly:  e.serverOnly,
			Disabled:    e.disabled.Load(),
		}
	}
	return out
}

// UpstreamMessage dispatches ev to all enabled UpstreamMessageHook plugins in
// configured order, stopping immediately on Drop.
func (m *Manager) UpstreamMessage(ctx context.Context, ev *MessageEvent) Verdict {
	if m == nil || len(m.upstreamMsg) == 0 {
		return Continue
	}
	for i := range m.upstreamMsg {
		h := &m.upstreamMsg[i]
		if h.entry.disabled.Load() || !h.entry.enabledFor(ev.User, ev.Network) {
			continue
		}
		if m.callUpstreamMessage(ctx, h, ev) == Drop {
			return Drop
		}
	}
	return Continue
}

func (m *Manager) callUpstreamMessage(ctx context.Context, h *upstreamMsgEntry, ev *MessageEvent) (verdict Verdict) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnUpstreamMessage", r)
			verdict = Continue
		}
	}()
	return h.hook.OnUpstreamMessage(ctx, ev)
}

// UpstreamSend dispatches ev to all enabled UpstreamSendHook plugins in
// configured order, stopping immediately on Drop.
func (m *Manager) UpstreamSend(ctx context.Context, ev *MessageEvent) Verdict {
	if m == nil || len(m.upstreamSend) == 0 {
		return Continue
	}
	for i := range m.upstreamSend {
		h := &m.upstreamSend[i]
		if h.entry.disabled.Load() || !h.entry.enabledFor(ev.User, ev.Network) {
			continue
		}
		if m.callUpstreamSend(ctx, h, ev) == Drop {
			return Drop
		}
	}
	return Continue
}

func (m *Manager) callUpstreamSend(ctx context.Context, h *upstreamSendEntry, ev *MessageEvent) (verdict Verdict) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnUpstreamSend", r)
			verdict = Continue
		}
	}()
	return h.hook.OnUpstreamSend(ctx, ev)
}

// DownstreamSend dispatches ev to all enabled DownstreamSendHook plugins in
// configured order, stopping immediately on Drop.
func (m *Manager) DownstreamSend(ctx context.Context, ev *MessageEvent) Verdict {
	if m == nil || len(m.downstreamSend) == 0 {
		return Continue
	}
	for i := range m.downstreamSend {
		h := &m.downstreamSend[i]
		if h.entry.disabled.Load() || !h.entry.enabledFor(ev.User, ev.Network) {
			continue
		}
		if m.callDownstreamSend(ctx, h, ev) == Drop {
			return Drop
		}
	}
	return Continue
}

func (m *Manager) callDownstreamSend(ctx context.Context, h *downstreamSendEntry, ev *MessageEvent) (verdict Verdict) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnDownstreamSend", r)
			verdict = Continue
		}
	}()
	return h.hook.OnDownstreamSend(ctx, ev)
}

// DownstreamMessage dispatches ev to all enabled DownstreamMessageHook plugins
// in configured order, stopping immediately on Drop.
func (m *Manager) DownstreamMessage(ctx context.Context, ev *MessageEvent) Verdict {
	if m == nil || len(m.downstreamMsg) == 0 {
		return Continue
	}
	for i := range m.downstreamMsg {
		h := &m.downstreamMsg[i]
		if h.entry.disabled.Load() || !h.entry.enabledFor(ev.User, ev.Network) {
			continue
		}
		if m.callDownstreamMessage(ctx, h, ev) == Drop {
			return Drop
		}
	}
	return Continue
}

func (m *Manager) callDownstreamMessage(ctx context.Context, h *downstreamMsgEntry, ev *MessageEvent) (verdict Verdict) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnDownstreamMessage", r)
			verdict = Continue
		}
	}()
	return h.hook.OnDownstreamMessage(ctx, ev)
}

// UpstreamConnected notifies all enabled ConnectionHook plugins in configured
// order that an upstream connection has been established.
func (m *Manager) UpstreamConnected(ctx context.Context, ev *ConnEvent) {
	if m == nil || len(m.conn) == 0 {
		return
	}
	for i := range m.conn {
		h := &m.conn[i]
		if h.entry.disabled.Load() || !h.entry.enabledFor(ev.User, ev.Network) {
			continue
		}
		m.callUpstreamConnected(ctx, h, ev)
	}
}

func (m *Manager) callUpstreamConnected(ctx context.Context, h *connEntry, ev *ConnEvent) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnUpstreamConnected", r)
		}
	}()
	h.hook.OnUpstreamConnected(ctx, ev)
}

// UpstreamDisconnected notifies all enabled ConnectionHook plugins in
// configured order that an upstream connection has closed.
func (m *Manager) UpstreamDisconnected(ctx context.Context, ev *ConnEvent) {
	if m == nil || len(m.conn) == 0 {
		return
	}
	for i := range m.conn {
		h := &m.conn[i]
		if h.entry.disabled.Load() || !h.entry.enabledFor(ev.User, ev.Network) {
			continue
		}
		m.callUpstreamDisconnected(ctx, h, ev)
	}
}

func (m *Manager) callUpstreamDisconnected(ctx context.Context, h *connEntry, ev *ConnEvent) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnUpstreamDisconnected", r)
		}
	}()
	h.hook.OnUpstreamDisconnected(ctx, ev)
}

// DownstreamConnected notifies all enabled ConnectionHook plugins in
// configured order that a downstream client has connected.
func (m *Manager) DownstreamConnected(ctx context.Context, ev *ConnEvent) {
	if m == nil || len(m.conn) == 0 {
		return
	}
	for i := range m.conn {
		h := &m.conn[i]
		if h.entry.disabled.Load() || !h.entry.enabledFor(ev.User, ev.Network) {
			continue
		}
		m.callDownstreamConnected(ctx, h, ev)
	}
}

func (m *Manager) callDownstreamConnected(ctx context.Context, h *connEntry, ev *ConnEvent) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnDownstreamConnected", r)
		}
	}()
	h.hook.OnDownstreamConnected(ctx, ev)
}

// DownstreamDisconnected notifies all enabled ConnectionHook plugins in
// configured order that a downstream client has disconnected.
func (m *Manager) DownstreamDisconnected(ctx context.Context, ev *ConnEvent) {
	if m == nil || len(m.conn) == 0 {
		return
	}
	for i := range m.conn {
		h := &m.conn[i]
		if h.entry.disabled.Load() || !h.entry.enabledFor(ev.User, ev.Network) {
			continue
		}
		m.callDownstreamDisconnected(ctx, h, ev)
	}
}

func (m *Manager) callDownstreamDisconnected(ctx context.Context, h *connEntry, ev *ConnEvent) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnDownstreamDisconnected", r)
		}
	}()
	h.hook.OnDownstreamDisconnected(ctx, ev)
}

// Commands returns all BouncerServ commands registered by currently-enabled
// CommandProvider plugins in configured order. Returned command handlers wrap
// the underlying plugin handler with panic recovery and disabled-state checks.
func (m *Manager) Commands() []Command {
	if m == nil || len(m.commands) == 0 {
		return nil
	}
	out := make([]Command, 0, len(m.commands))
	for i := range m.commands {
		c := &m.commands[i]
		if c.entry.disabled.Load() {
			continue
		}
		out = append(out, c.cmd)
	}
	return out
}

// PluginCommands returns the BouncerServ commands registered by the named
// plugin, or nil if the plugin is unknown or disabled.
func (m *Manager) PluginCommands(name string) []Command {
	if m == nil {
		return nil
	}
	e, ok := m.byName[name]
	if !ok || e.disabled.Load() || len(e.commandDefs) == 0 {
		return nil
	}
	out := make([]Command, 0, len(e.commandDefs))
	for i := range m.commands {
		if m.commands[i].entry == e {
			out = append(out, m.commands[i].cmd)
		}
	}
	return out
}
