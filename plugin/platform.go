package plugin

import (
	"context"
	"log/slog"
	"sync"

	"gopkg.in/irc.v4"
)

// This file defines the per-user plugin platform: persistent storage, user
// and network settings, join holds and authentication hooks.

// SettingType describes how a setting is edited and validated.
type SettingType string

const (
	SettingText   SettingType = "text"
	SettingNumber SettingType = "number" // integer
	SettingBool   SettingType = "bool"   // "true" or "false"
	SettingSelect SettingType = "select" // one of Setting.Options
	SettingSecret SettingType = "secret" // write-only: never shown back to users
	SettingList   SettingType = "list"   // newline-separated values
)

// Scope says where a setting lives.
type Scope string

const (
	// ScopeUser settings apply to all of a user's networks.
	ScopeUser Scope = "user"
	// ScopeNetwork settings are set per network.
	ScopeNetwork Scope = "network"
)

// EnabledKey is the reserved setting key controlling whether a plugin is
// enabled for a user ("" network) or for one network. Plugins must not
// declare it.
const EnabledKey = "enabled"

// Setting declares a user-editable plugin setting. Settings are shown in the
// web admin UI and managed with the BouncerServ "plugin" command.
type Setting struct {
	Key string
	// LegacyKey is a previous public spelling and the existing storage key
	// for a renamed setting. Both public spellings address the same value.
	LegacyKey string
	Label     string
	Help      string
	Type      SettingType
	Scope     Scope
	Options   []string // for SettingSelect
	Default   string
}

// StorageKey returns the backing key for this setting.
func (s Setting) StorageKey() string {
	if s.LegacyKey != "" {
		return s.LegacyKey
	}
	return s.Key
}

// MatchesKey reports whether a public name or its legacy spelling matches.
func (s Setting) MatchesKey(key string) bool {
	return s.Key == key || s.StorageKey() == key
}

// SettingsProvider is implemented by plugins that declare user settings.
type SettingsProvider interface {
	Settings() []Setting
}

// Describer is implemented by plugins that provide a one-line description.
type Describer interface {
	Description() string
}

// OptIn is implemented by plugins that are disabled for every user until the
// user (or an admin on their behalf) enables them. Other plugins are enabled
// by default.
type OptIn interface {
	OptIn() bool
}

// Initializer is implemented by plugins that need their Host outside of
// hooks (e.g. to run background workers). Init is called once, after the
// bouncer core is ready and before any hook. The context is cancelled on
// shutdown or when the instance is unloaded or reconfigured.
type Initializer interface {
	Init(ctx context.Context, host Host) error
}

// Store is persistent key-value storage private to one plugin. Values are
// scoped to a user and optionally one of their networks (network "" means
// user-wide). Reads are served from memory; writes go to the database
// synchronously, so they may block briefly.
type Store interface {
	Get(user, network, key string) (value string, ok bool)
	Set(ctx context.Context, user, network, key, value string) error
	Delete(ctx context.Context, user, network, key string) error
	// Update atomically changes a key with respect to other store writes.
	// The callback receives the current value and existence flag. Return keep
	// false to delete the key, or an error to leave it untouched. The callback
	// must not perform store writes.
	Update(ctx context.Context, user, network, key string, edit func(value string, exists bool) (next string, keep bool, err error)) error
	// List returns all keys with the given prefix for user and network.
	List(user, network, prefix string) map[string]string
}

// ConnEvent fields and helpers for the platform. holdJoins is set by the core
// only for upstream-connected events.
type joinHolder struct {
	mu sync.Mutex
	fn func() (release func())
}

// HoldJoins delays rejoining the network's saved channels until the returned
// release function is called (from any goroutine, any number of times) or a
// timeout elapses. It is only effective when called synchronously from
// OnUpstreamConnected; elsewhere it returns a no-op release function.
//
// Use it to authenticate (e.g. to QuakeNet Q or NickServ) or set user modes
// before channels are joined.
func (e *ConnEvent) HoldJoins() (release func()) {
	if e == nil || e.holder == nil {
		return func() {}
	}
	e.holder.mu.Lock()
	defer e.holder.mu.Unlock()
	if e.holder.fn == nil {
		return func() {}
	}
	return e.holder.fn()
}

// SetJoinHolder is used by the bouncer core to enable HoldJoins on an event.
func (e *ConnEvent) SetJoinHolder(fn func() (release func())) {
	e.holder = &joinHolder{fn: fn}
}

// AuthEvent describes a downstream (IRC client) connection or login attempt.
type AuthEvent struct {
	// RemoteIP is the client IP address, without port.
	RemoteIP string
	// Username is the attempted username, if known.
	Username string
	// Mechanism is "PASS", "PLAIN", "EXTERNAL" or "" for connection attempts.
	Mechanism string
	// Err is the authentication error, nil on success.
	Err error
	// Host provides callbacks into the bouncer core.
	Host Host
}

// AuthHook is implemented by plugins that observe client connections and
// logins (e.g. to ban brute-force sources). Unlike other hooks, these run on
// the connection's goroutine, not on a user event loop, and are not subject to
// per-user enablement.
type AuthHook interface {
	// OnConnectionAttempt is called at connection time and rechecked
	// around failed SASL logins before registration. Returning Drop closes the connection.
	OnConnectionAttempt(ctx context.Context, ev *AuthEvent) Verdict
	// OnAuthResult is called after each login attempt.
	OnAuthResult(ctx context.Context, ev *AuthEvent)
}

// Backend is implemented by the bouncer core. The Manager wraps it in a
// per-plugin Host, so that storage and settings are scoped to each plugin.
type Backend interface {
	SendToUpstream(user, network string, msg *irc.Message) error
	SendToDownstreams(user, network string, msg *irc.Message) error
	SendToDownstream(user, network string, clientID uint64, msg *irc.Message) error
	SendToOtherDownstreams(user, network string, excludeClientID uint64, msg *irc.Message) error
	Logger() *slog.Logger

	// PluginValue returns a stored value of the given kind
	// ("data" or "setting").
	PluginValue(plugin, kind, user, network, key string) (string, bool)
	SetPluginValue(ctx context.Context, plugin, kind, user, network, key, value string) error
	DeletePluginValue(ctx context.Context, plugin, kind, user, network, key string) error
	// UpdatePluginValue applies edit while holding the same write lock as Set
	// and Delete, and propagates errors while loading the current value.
	UpdatePluginValue(ctx context.Context, plugin, kind, user, network, key string, edit func(value string, exists bool) (next string, keep bool, err error)) error
	ListPluginValues(plugin, kind, user, network, prefix string) map[string]string

	// ClientCount returns the number of connected downstream clients of the
	// user bound to network ("" counts all of the user's clients).
	ClientCount(user, network string) int
	// UpstreamNick returns the user's current nickname on the named network
	// and true if its upstream connection is registered, or ("", false) when
	// disconnected or unknown.
	UpstreamNick(user, network string) (string, bool)
	// Networks returns the names of the user's networks.
	Networks(user string) []string
	// Users returns the usernames of all loaded users.
	Users() []string
	// PluginCounter returns (or creates once) a Prometheus counter scoped to
	// the named plugin.
	PluginCounter(plugin, name, help string) Counter
}
