package plugin

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/plugin/ircutil"
)

// Kinds of values stored through Backend.
const (
	KindData    = "data"
	KindSetting = "setting"
)

type authEntry struct {
	entry *pluginEntry
	hook  AuthHook
}

type initEntry struct {
	entry *pluginEntry
	init  Initializer
}

func (e *pluginEntry) loadMeta(p Plugin) error {
	if d, ok := p.(Describer); ok {
		e.description = d.Description()
	}
	if o, ok := p.(OptIn); ok {
		e.optIn = o.OptIn()
	}
	e.settingByKey = make(map[string]Setting)
	sp, ok := p.(SettingsProvider)
	if !ok {
		return nil
	}
	for _, st := range sp.Settings() {
		if st.Key == "" || st.Key == EnabledKey || strings.ContainsAny(st.Key, " \t\r\n") {
			return fmt.Errorf("invalid setting key %q", st.Key)
		}
		if _, dup := e.settingByKey[st.Key]; dup {
			return fmt.Errorf("setting %q declared twice", st.Key)
		}
		if st.Type == "" {
			st.Type = SettingText
		}
		if st.Scope == "" {
			st.Scope = ScopeUser
		}
		switch st.Type {
		case SettingText, SettingNumber, SettingBool, SettingSelect, SettingSecret, SettingList:
		default:
			return fmt.Errorf("setting %q: unknown type %q", st.Key, st.Type)
		}
		if st.Scope != ScopeUser && st.Scope != ScopeNetwork {
			return fmt.Errorf("setting %q: unknown scope %q", st.Key, st.Scope)
		}
		if st.Default != "" {
			if _, err := normalizeSettingValue(st, st.Default); err != nil {
				return fmt.Errorf("setting %q: invalid default: %w", st.Key, err)
			}
		}
		e.settings = append(e.settings, st)
		e.settingByKey[st.Key] = st
		if alias := st.LegacyKey; alias != "" {
			if alias == EnabledKey || strings.ContainsAny(alias, " \t\r\n") {
				return fmt.Errorf("invalid legacy setting key %q", alias)
			}
			if _, dup := e.settingByKey[alias]; dup {
				return fmt.Errorf("setting %q declared twice", alias)
			}
			e.settingByKey[alias] = st
		}
	}
	return nil
}

func (e *pluginEntry) hostOr(h Host) Host {
	if e.host != nil {
		return e.host
	}
	return h
}

// enabledFor reports whether the plugin is enabled for user and network.
// Events without a user, or managers without a backend, are always enabled.
func (e *pluginEntry) enabledFor(user, network string) bool {
	if e.host == nil || user == "" {
		return true
	}
	return e.host.Enabled(user, network)
}

func parseSettingInt(value string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(value), 10, 64)
}

func parseSettingBool(value string) (bool, error) {
	return strconv.ParseBool(strings.TrimSpace(value))
}

func normalizeSettingValue(st Setting, value string) (string, error) {
	switch st.Type {
	case SettingNumber:
		n, err := parseSettingInt(value)
		if err != nil {
			return "", fmt.Errorf("%q is not a number", value)
		}
		return strconv.FormatInt(n, 10), nil
	case SettingBool:
		b, err := parseSettingBool(value)
		if err != nil {
			return "", fmt.Errorf("%q is not a boolean", value)
		}
		return strconv.FormatBool(b), nil
	case SettingSelect:
		if !slices.Contains(st.Options, value) {
			return "", fmt.Errorf("%q is not one of %s", value, strings.Join(st.Options, ", "))
		}
		return value, nil
	case SettingList:
		return strings.Join(ircutil.SplitList(value), "\n"), nil
	default:
		if strings.ContainsAny(value, "\r\n") {
			return "", fmt.Errorf("value must be a single line")
		}
		return value, nil
	}
}

// scopedHost is the Host given to one plugin.
type scopedHost struct {
	backend Backend
	entry   *pluginEntry
}

var _ Host = (*scopedHost)(nil)

func (h *scopedHost) SendToUpstream(user, network string, msg *irc.Message) error {
	return h.backend.SendToUpstream(user, network, msg)
}

func (h *scopedHost) SendToDownstreams(user, network string, msg *irc.Message) error {
	return h.backend.SendToDownstreams(user, network, msg)
}

func (h *scopedHost) SendToDownstream(user, network string, clientID uint64, msg *irc.Message) error {
	return h.backend.SendToDownstream(user, network, clientID, msg)
}

func (h *scopedHost) SendToOtherDownstreams(user, network string, excludeClientID uint64, msg *irc.Message) error {
	return h.backend.SendToOtherDownstreams(user, network, excludeClientID, msg)
}

func (h *scopedHost) Logger() *slog.Logger {
	return h.backend.Logger().With("plugin", h.entry.name)
}

func (h *scopedHost) Store() Store {
	return pluginStore{h}
}

func (h *scopedHost) Setting(user, network, key string) string {
	st, ok := h.entry.settingByKey[key]
	if !ok {
		return ""
	}
	if st.Scope == ScopeUser {
		network = ""
	} else if network == "" {
		return st.Default
	}
	if v, ok := h.backend.PluginValue(h.entry.name, KindSetting, user, network, st.StorageKey()); ok {
		return v
	}
	return st.Default
}

func (h *scopedHost) SettingBool(user, network, key string) bool {
	value, err := parseSettingBool(h.Setting(user, network, key))
	if err != nil {
		value, _ = parseSettingBool(h.entry.settingByKey[key].Default)
	}
	return value
}

func (h *scopedHost) SettingInt(user, network, key string, lo, hi int) int {
	n, err := parseSettingInt(h.Setting(user, network, key))
	if err != nil {
		n, _ = parseSettingInt(h.entry.settingByKey[key].Default)
	}
	return int(min(max(n, int64(lo)), int64(hi)))
}

func (h *scopedHost) SettingList(user, network, key string) []string {
	return ircutil.SplitList(h.Setting(user, network, key))
}

func (h *scopedHost) SetSetting(ctx context.Context, user, network, key, value string) error {
	network, value, err := h.entry.validateSetting(network, key, value)
	if err != nil {
		return err
	}
	if key != EnabledKey {
		key = h.entry.settingByKey[key].StorageKey()
	}
	if value == "" {
		return h.backend.DeletePluginValue(ctx, h.entry.name, KindSetting, user, network, key)
	}
	return h.backend.SetPluginValue(ctx, h.entry.name, KindSetting, user, network, key, value)
}

func (h *scopedHost) Enabled(user, network string) bool {
	if network != "" {
		if v, ok := h.backend.PluginValue(h.entry.name, KindSetting, user, network, EnabledKey); ok {
			return v == "true"
		}
	}
	if v, ok := h.backend.PluginValue(h.entry.name, KindSetting, user, "", EnabledKey); ok {
		return v == "true"
	}
	return !h.entry.optIn
}

func (h *scopedHost) ClientCount(user, network string) int {
	return h.backend.ClientCount(user, network)
}

func (h *scopedHost) UpstreamNick(user, network string) (string, bool) {
	return h.backend.UpstreamNick(user, network)
}

func (h *scopedHost) Networks(user string) []string {
	return h.backend.Networks(user)
}

func (h *scopedHost) Users() []string {
	return h.backend.Users()
}

func (h *scopedHost) Counter(name, help string) Counter {
	if h.backend == nil {
		return NoopCounter()
	}
	if _, ok := MetricName(h.entry.name, name); !ok {
		return NoopCounter()
	}
	c := h.backend.PluginCounter(h.entry.name, name, help)
	if c == nil {
		return NoopCounter()
	}
	return c
}

// validateSetting checks a setting write and returns the network to store it
// under and the normalized value ("" resets).
func (e *pluginEntry) validateSetting(network, key, value string) (string, string, error) {
	if key == EnabledKey {
		if value == "" {
			return network, "", nil
		}
		b, err := strconv.ParseBool(value)
		if err != nil {
			return "", "", fmt.Errorf("%q is not a boolean", value)
		}
		return network, strconv.FormatBool(b), nil
	}
	st, ok := e.settingByKey[key]
	if !ok {
		return "", "", fmt.Errorf("plugin %q has no setting %q", e.name, key)
	}
	switch st.Scope {
	case ScopeUser:
		network = ""
	case ScopeNetwork:
		if network == "" {
			return "", "", fmt.Errorf("setting %q is per network: a network is required", key)
		}
	}
	if value == "" {
		return network, "", nil
	}
	v, err := normalizeSettingValue(st, value)
	if err != nil {
		return "", "", fmt.Errorf("setting %q: %w", key, err)
	}
	return network, v, nil
}

type pluginStore struct {
	h *scopedHost
}

type storeKey struct{ plugin, user, network, key string }

type storeWriteLock struct {
	mu   sync.Mutex
	refs int
}

// Writes to the same key serialize, including across plugin reloads.
var storeWriteLocks = struct {
	sync.Mutex
	keys map[storeKey]*storeWriteLock
}{keys: make(map[storeKey]*storeWriteLock)}

func (s pluginStore) lockWrite(user, network, key string) func() {
	addr := storeKey{s.h.entry.name, user, network, key}
	storeWriteLocks.Lock()
	lock := storeWriteLocks.keys[addr]
	if lock == nil {
		lock = &storeWriteLock{}
		storeWriteLocks.keys[addr] = lock
	}
	lock.refs++
	storeWriteLocks.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		storeWriteLocks.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(storeWriteLocks.keys, addr)
		}
		storeWriteLocks.Unlock()
	}
}

func (s pluginStore) Get(user, network, key string) (string, bool) {
	return s.h.backend.PluginValue(s.h.entry.name, KindData, user, network, key)
}

func (s pluginStore) Set(ctx context.Context, user, network, key, value string) error {
	unlock := s.lockWrite(user, network, key)
	defer unlock()
	return s.h.backend.SetPluginValue(ctx, s.h.entry.name, KindData, user, network, key, value)
}

func (s pluginStore) Delete(ctx context.Context, user, network, key string) error {
	unlock := s.lockWrite(user, network, key)
	defer unlock()
	return s.h.backend.DeletePluginValue(ctx, s.h.entry.name, KindData, user, network, key)
}

func (s pluginStore) Update(ctx context.Context, user, network, key string, edit func(string, bool) (string, bool, error)) error {
	unlock := s.lockWrite(user, network, key)
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	current, exists := s.Get(user, network, key)
	next, keep, err := edit(current, exists)
	if err != nil {
		return err
	}
	if keep {
		if exists && next == current {
			return nil
		}
		return s.h.backend.SetPluginValue(ctx, s.h.entry.name, KindData, user, network, key, next)
	}
	if !exists {
		return nil
	}
	return s.h.backend.DeletePluginValue(ctx, s.h.entry.name, KindData, user, network, key)
}

func (s pluginStore) List(user, network, prefix string) map[string]string {
	return s.h.backend.ListPluginValues(s.h.entry.name, KindData, user, network, prefix)
}

// SetBackend attaches the bouncer core to the manager: every plugin gets its
// own scoped Host. It must be called before any hook runs.
func (m *Manager) SetBackend(b Backend) {
	if m == nil {
		return
	}
	for _, e := range m.entries {
		if m.reused[e.name] {
			continue
		}
		if b == nil {
			e.host = nil
		} else {
			e.host = &scopedHost{backend: b, entry: e}
		}
	}
}

// Init starts each new Initializer in configured order. Lifecycle calls must be serialized.
func (m *Manager) Init(ctx context.Context) error {
	if m == nil {
		return nil
	}
	for _, ie := range m.initializers {
		if ie.entry.host == nil {
			return fmt.Errorf("plugin: Init called before SetBackend")
		}
	}
	var started []*pluginEntry
	for _, ie := range m.initializers {
		if ie.entry.cancel != nil {
			continue
		}
		pluginCtx, cancel := context.WithCancel(ctx)
		ie.entry.cancel = cancel
		started = append(started, ie.entry)
		if err := m.callInit(pluginCtx, ie); err != nil {
			for _, entry := range started {
				entry.cancel()
				entry.cancel = nil
			}
			return fmt.Errorf("plugin: initializing %q: %w", ie.entry.name, err)
		}
	}
	return nil
}

func (m *Manager) callInit(ctx context.Context, ie initEntry) (err error) {
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(ie.entry, "Init", r)
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return ie.init.Init(ctx, ie.entry.host)
}

// HostFor returns the scoped Host of the named plugin, or nil.
func (m *Manager) HostFor(name string) Host {
	if m == nil {
		return nil
	}
	e, ok := m.byName[name]
	if !ok || e.host == nil {
		return nil
	}
	return e.host
}

// ValidateSetting checks a setting write for the named plugin, as done by
// Host.SetSetting. It returns the network to store it under ("" for user-wide)
// and the normalized value ("" means reset).
func (m *Manager) ValidateSetting(name, network, key, value string) (string, string, error) {
	if m == nil {
		return "", "", fmt.Errorf("unknown plugin %q", name)
	}
	e, ok := m.byName[name]
	if !ok {
		return "", "", fmt.Errorf("unknown plugin %q", name)
	}
	return e.validateSetting(network, key, value)
}

// ConnectionAttempt dispatches to AuthHook plugins, stopping on Drop.
func (m *Manager) ConnectionAttempt(ctx context.Context, ev *AuthEvent) Verdict {
	if m == nil {
		return Continue
	}
	for i := range m.auth {
		h := &m.auth[i]
		if h.entry.disabled.Load() {
			continue
		}
		if m.callConnectionAttempt(ctx, h, ev) == Drop {
			return Drop
		}
	}
	return Continue
}

func (m *Manager) callConnectionAttempt(ctx context.Context, h *authEntry, ev *AuthEvent) (verdict Verdict) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnConnectionAttempt", r)
			verdict = Continue
		}
	}()
	return h.hook.OnConnectionAttempt(ctx, ev)
}

// AuthResult dispatches a login result to AuthHook plugins.
func (m *Manager) AuthResult(ctx context.Context, ev *AuthEvent) {
	if m == nil {
		return
	}
	for i := range m.auth {
		h := &m.auth[i]
		if h.entry.disabled.Load() {
			continue
		}
		m.callAuthResult(ctx, h, ev)
	}
}

func (m *Manager) callAuthResult(ctx context.Context, h *authEntry, ev *AuthEvent) {
	ev.Host = h.entry.hostOr(ev.Host)
	defer func() {
		if r := recover(); r != nil {
			m.recordPanic(h.entry, "OnAuthResult", r)
		}
	}()
	h.hook.OnAuthResult(ctx, ev)
}
