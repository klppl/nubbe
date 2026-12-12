// Package plugin defines the compiled-in plugin interfaces, registry, and
// dispatch manager for Nubbe.
//
// Plugins are Go types registered at init time via Register and enabled via
// configuration. A plugin implements Plugin and any combination of the optional
// hook, command, and configuration interfaces in this package.
package plugin

import (
	"context"
	"log/slog"
	"slices"

	"gopkg.in/irc.v4"
)

// Verdict controls whether Nubbe continues processing a message after a hook
// runs or drops it.
type Verdict uint8

const (
	// Continue passes the event to subsequent plugins and then to Nubbe core.
	Continue Verdict = iota
	// Drop stops further plugin dispatch and suppresses core processing or
	// delivery of the message.
	Drop
)

// String returns a human-readable name for the verdict.
func (v Verdict) String() string {
	switch v {
	case Continue:
		return "continue"
	case Drop:
		return "drop"
	default:
		return "unknown"
	}
}

// Host exposes safe, asynchronous actions that plugins may invoke against the
// bouncer core.
//
// SendToUpstream and SendToDownstreams are asynchronous: implementations
// enqueue the message onto the target user's event loop rather than performing
// blocking network I/O synchronously.
//
// Concurrency contract: message and connection hooks execute synchronously on
// the per-user event-loop goroutine and must never block (no network I/O, slow
// disk I/O, or sleeping). Plugins that need slow or blocking work must spawn a
// goroutine and deliver any resulting messages back via Host. Because multiple
// users run on separate goroutines, a plugin's methods may be called
// concurrently for different users.
type Host interface {
	// SendToUpstream asynchronously enqueues msg to be sent to the named
	// network's upstream IRC server for user.
	SendToUpstream(user, network string, msg *irc.Message) error

	// SendToDownstreams asynchronously enqueues msg to be sent to user's
	// downstream IRC clients associated with network.
	SendToDownstreams(user, network string, msg *irc.Message) error

	// SendToDownstream asynchronously enqueues msg to be sent to the single
	// downstream IRC client identified by clientID on user's network ("" for
	// unbound clients).
	SendToDownstream(user, network string, clientID uint64, msg *irc.Message) error

	// SendToOtherDownstreams asynchronously enqueues msg to be sent to user's
	// downstream IRC clients associated with network ("" for unbound clients),
	// excluding excludeClientID (if non-zero).
	SendToOtherDownstreams(user, network string, excludeClientID uint64, msg *irc.Message) error

	// Logger returns a structured logger for the plugin host.
	Logger() *slog.Logger

	// Store returns the calling plugin's persistent storage.
	Store() Store
	// Setting returns the effective value of one of the calling plugin's
	// declared settings: the stored value for user (and network, for
	// network-scoped settings), else the declared default.
	Setting(user, network, key string) string
	// SettingBool returns the effective boolean setting.
	SettingBool(user, network, key string) bool
	// SettingInt returns the effective integer setting clamped to [min, max].
	SettingInt(user, network, key string, min, max int) int
	// SettingList returns the non-empty, trimmed lines of a setting.
	SettingList(user, network, key string) []string
	// SetSetting stores a setting value. Network-scoped settings require a
	// network; an empty value resets the setting to its default.
	SetSetting(ctx context.Context, user, network, key, value string) error
	// Enabled reports whether the calling plugin is enabled for user and
	// network (network "" checks the user-wide state).
	Enabled(user, network string) bool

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

	// Counter returns a Prometheus counter named nubbe_plugin_<plugin>_<name>,
	// registering it once and reusing it across plugin reloads. Returns a
	// no-op counter when name is invalid or metrics are unavailable.
	Counter(name, help string) Counter
}

// MessageEvent carries an IRC message through a message hook.
//
// Hooks must not mutate the original *irc.Message in place because it may be
// shared with other consumers (ring buffers, other downstream clients, etc.).
// To modify a message, either call ev.Mutable() and edit the returned copy, or
// assign a freshly copied message to ev.Msg (ev.Msg = ev.Msg.Copy()).
type MessageEvent struct {
	// User is the Nubbe username owning the connection.
	User string
	// Network is the user's network name, or empty when not bound to a network.
	Network string
	// Nick, ChannelTypes and StatusMsg describe the registered upstream on
	// upstream message events. ChannelTypes and StatusMsg follow ISUPPORT.
	Nick         string
	ChannelTypes string
	StatusMsg    string
	// Msg is the IRC message being processed. Follow copy-on-write rules before
	// mutating it.
	Msg *irc.Message
	// Extra holds additional IRC messages to send immediately after Msg in
	// order (supported by UpstreamSendHook for splitting long lines).
	Extra []*irc.Message
	// Host provides safe asynchronous callbacks into the bouncer core.
	Host Host

	owned *irc.Message
}

// Mutable returns a writable *irc.Message for this event using copy-on-write.
// On the first call (or after ev.Msg has been replaced with a different
// pointer), it copies ev.Msg via Copy(), stores the copy in ev.Msg, and marks
// it owned so subsequent calls to Mutable() on the same event reuse the copy
// without allocating again. Returns nil if e or e.Msg is nil.
func (e *MessageEvent) Mutable() *irc.Message {
	if e == nil || e.Msg == nil {
		return nil
	}
	if e.owned != e.Msg {
		e.Msg = e.Msg.Copy()
		e.owned = e.Msg
	}
	return e.Msg
}

// ConnEvent carries connection lifecycle metadata through a ConnectionHook.
type ConnEvent struct {
	// User is the Nubbe username owning the connection.
	User string
	// Network is the user's network name, or empty for unbound downstreams.
	Network string
	// Host provides safe asynchronous callbacks into the bouncer core.
	Host Host
	// Err optionally records the error that caused a disconnect.
	Err error
	// Nick is the user's current nickname on the upstream network
	// (upstream events only).
	Nick string
	// RemoteIP is the client IP address (downstream events only).
	RemoteIP string
	// ClientID uniquely identifies the downstream connection for its lifetime
	// (downstream events only; 0 for upstream events).
	ClientID uint64
	// Caps is the sorted list of IRCv3 capabilities negotiated by the
	// downstream client (downstream events only).
	Caps []string
	// Resumed is set on OnUpstreamConnected when nubbe-engine resumed a
	// session that was already registered (and logged in, and in its
	// channels) before nubbed restarted. Plugins should not log in again;
	// HoldJoins is a no-op.
	Resumed bool

	holder *joinHolder
}

// HasCap reports whether the downstream client negotiated the named IRCv3
// capability.
func (e *ConnEvent) HasCap(name string) bool {
	if e == nil {
		return false
	}
	return slices.Contains(e.Caps, name)
}

// Plugin is the base interface implemented by every compiled-in Nubbe plugin.
// A plugin may additionally implement any subset of the optional capability
// interfaces defined in this package.
type Plugin interface {
	// Name returns the unique, stable identifier for the plugin used in
	// configuration and logs.
	Name() string
}

// UpstreamMessageHook intercepts IRC messages received from an upstream server
// before the bouncer processes them.
type UpstreamMessageHook interface {
	OnUpstreamMessage(ctx context.Context, ev *MessageEvent) Verdict
}

// UpstreamSendHook intercepts IRC messages about to be sent to an upstream
// server.
type UpstreamSendHook interface {
	OnUpstreamSend(ctx context.Context, ev *MessageEvent) Verdict
}

// DownstreamSendHook intercepts IRC messages about to be sent to a downstream
// client.
type DownstreamSendHook interface {
	OnDownstreamSend(ctx context.Context, ev *MessageEvent) Verdict
}

// DownstreamMessageHook intercepts IRC messages received from a registered
// downstream client.
type DownstreamMessageHook interface {
	OnDownstreamMessage(ctx context.Context, ev *MessageEvent) Verdict
}

// ConnectionHook observes upstream and downstream connection lifecycle events.
type ConnectionHook interface {
	OnUpstreamConnected(ctx context.Context, ev *ConnEvent)
	OnUpstreamDisconnected(ctx context.Context, ev *ConnEvent)
	OnDownstreamConnected(ctx context.Context, ev *ConnEvent)
	OnDownstreamDisconnected(ctx context.Context, ev *ConnEvent)
}

// CommandContext provides execution context for a BouncerServ command supplied
// by a plugin.
type CommandContext struct {
	// User is the Nubbe username invoking the command, if any.
	User string
	// Network is the active network name, if any.
	Network string
	// Admin reports whether the caller has administrator privileges.
	Admin bool
	// Reply sends a line of text back to the command invoker.
	Reply func(text string)
	// Host provides safe asynchronous callbacks into the bouncer core.
	Host Host
}

// Command describes a BouncerServ command provided by a plugin.
type Command struct {
	Name    string
	Usage   string
	Desc    string
	Admin   bool
	Handler func(ctx context.Context, cmdCtx *CommandContext, args []string) error
}

// CommandProvider is implemented by plugins that expose BouncerServ commands.
type CommandProvider interface {
	Commands() []Command
}

// Configurable is implemented by plugins that accept key-value configuration
// from a config block such as:
//
//	plugin <name> {
//	    key value...
//	}
type Configurable interface {
	Configure(cfg map[string][]string) error
}
