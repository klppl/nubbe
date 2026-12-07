package plugin

import (
	"context"
	"fmt"
	"log/slog"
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
}

type pluginEntry struct {
	name     string
	plugin   Plugin
	hooks    []string
	commands []string
	panics   atomic.Int64
	disabled atomic.Bool

	description  string
	optIn        bool
	settings     []Setting
	settingByKey map[string]Setting
	host         *scopedHost // nil until SetBackend
}

// Info describes an enabled plugin managed by a Manager.
type Info struct {
	Name        string
	Description string
	Hooks       []string
	Commands    []string
	Settings    []Setting
	OptIn       bool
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
		maxPanics: int64(maxPanics),
		entries:   make([]*pluginEntry, 0, len(configs)),
		byName:    make(map[string]*pluginEntry, len(configs)),
	}

	seenCmds := make(map[string]string)

	for _, pc := range configs {
		if pc.Name == "" {
			return nil, fmt.Errorf("plugin: empty plugin name in config")
		}
		if _, dup := m.byName[pc.Name]; dup {
			return nil, fmt.Errorf("plugin: %q configured more than once", pc.Name)
		}
		factory, ok := reg.Lookup(pc.Name)
		if !ok {
			return nil, fmt.Errorf("plugin: unknown plugin %q", pc.Name)
		}
		p := factory()
		if p == nil {
			return nil, fmt.Errorf("plugin: factory for %q returned nil", pc.Name)
		}

		if c, ok := p.(Configurable); ok {
			if err := c.Configure(cloneConfig(pc.Config)); err != nil {
				return nil, fmt.Errorf("plugin: configuring %q: %w", pc.Name, err)
			}
		} else if len(pc.Config) > 0 {
			return nil, fmt.Errorf("plugin: %q does not accept configuration", pc.Name)
		}

		entry := &pluginEntry{
			name:   pc.Name,
			plugin: p,
		}
		m.entries = append(m.entries, entry)
		m.byName[pc.Name] = entry

		if h, ok := p.(UpstreamMessageHook); ok {
			entry.hooks = append(entry.hooks, "upstream-message")
			m.upstreamMsg = append(m.upstreamMsg, upstreamMsgEntry{entry: entry, hook: h})
		}
		if h, ok := p.(UpstreamSendHook); ok {
			entry.hooks = append(entry.hooks, "upstream-send")
			m.upstreamSend = append(m.upstreamSend, upstreamSendEntry{entry: entry, hook: h})
		}
		if h, ok := p.(DownstreamSendHook); ok {
			entry.hooks = append(entry.hooks, "downstream-send")
			m.downstreamSend = append(m.downstreamSend, downstreamSendEntry{entry: entry, hook: h})
		}
		if h, ok := p.(DownstreamMessageHook); ok {
			entry.hooks = append(entry.hooks, "downstream-message")
			m.downstreamMsg = append(m.downstreamMsg, downstreamMsgEntry{entry: entry, hook: h})
		}
		if h, ok := p.(ConnectionHook); ok {
			entry.hooks = append(entry.hooks, "connection")
			m.conn = append(m.conn, connEntry{entry: entry, hook: h})
		}
		if h, ok := p.(AuthHook); ok {
			entry.hooks = append(entry.hooks, "auth")
			m.auth = append(m.auth, authEntry{entry: entry, hook: h})
		}
		if h, ok := p.(Initializer); ok {
			m.initializers = append(m.initializers, initEntry{entry: entry, init: h})
		}
		if err := entry.loadMeta(p); err != nil {
			return nil, fmt.Errorf("plugin: %q: %w", pc.Name, err)
		}
		if err := validateActions(entry); err != nil {
			return nil, fmt.Errorf("plugin: %q: %w", pc.Name, err)
		}
		if cp, ok := p.(CommandProvider); ok {
			for _, cmd := range cp.Commands() {
				if cmd.Name == "" {
					return nil, fmt.Errorf("plugin: %q registered a command with an empty name", pc.Name)
				}
				if cmd.Handler == nil {
					return nil, fmt.Errorf("plugin: %q registered command %q with nil handler", pc.Name, cmd.Name)
				}
				key := strings.ToLower(cmd.Name)
				if prev, exists := seenCmds[key]; exists {
					return nil, fmt.Errorf("plugin: command %q from %q conflicts with %q", cmd.Name, pc.Name, prev)
				}
				seenCmds[key] = pc.Name

				wrapped := cmd
				origHandler := cmd.Handler
				wrapped.Handler = m.wrapCommandHandler(entry, cmd.Name, origHandler)
				entry.commands = append(entry.commands, cmd.Name)
				m.commands = append(m.commands, cmdEntry{entry: entry, cmd: wrapped})
			}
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
	cmdName string,
	handler func(ctx context.Context, cmdCtx *CommandContext, args []string) error,
) func(ctx context.Context, cmdCtx *CommandContext, args []string) error {
	return func(ctx context.Context, cmdCtx *CommandContext, args []string) (err error) {
		if entry.disabled.Load() {
			return fmt.Errorf("plugin %q is disabled", entry.name)
		}
		if cmdCtx != nil {
			if cmdCtx.User != "" && !entry.enabledFor(cmdCtx.User, cmdCtx.Network) {
				return fmt.Errorf("plugin %q is not enabled for you (use \"plugin enable %s\")", entry.name, entry.name)
			}
			cmdCtx.Host = entry.hostOr(cmdCtx.Host)
		}
		defer func() {
			if r := recover(); r != nil {
				m.recordPanic(entry, "Command:"+cmdName, r)
				err = fmt.Errorf("plugin %q command %q failed unexpectedly", entry.name, cmdName)
			}
		}()
		return handler(ctx, cmdCtx, args)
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
