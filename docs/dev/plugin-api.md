---
title: "Plugin API"
parent: Development
nav_order: 3
has_children: true
---

# Nubbe plugins

Nubbe's plugin system lives in package `github.com/klppl/nubbe/plugin` and uses
compiled-in Go hook interfaces rather than dynamic loading or an out-of-process
runtime.

## Why compiled-in Go hooks

| Approach | Trade-offs |
| --- | --- |
| **Compiled-in Go interfaces (chosen)** | Zero IPC/serialization overhead, type-safe access to `gopkg.in/irc.v4` messages, works with `CGO_ENABLED=0` static binaries (including `-tags moderncsqlite`), simple deployment (single binary). |
| **Go `plugin` package** | Requires CGO (breaks `CGO_ENABLED=0` builds with `-tags moderncsqlite`), demands exact Go toolchain and dependency version matching between host and `.so`, cannot unload plugins, and has limited platform support. |
| **WASM (`wazero`)** | Adds a runtime dependency, ABI/host-function plumbing, and per-message marshaling overhead before a scripting ecosystem exists. |
| **External processes (stdio JSON-RPC)** | Adds IPC latency, process supervision/restart handling, backpressure complexity, and deployment moving parts. |

Because the hook surface is narrow and cleanly separated from core internals, a
future WASM (`wazero`) or JSON-RPC bridge can be implemented later as a single
compiled-in plugin without changing Nubbe core.

## Hook points and semantics

Every plugin implements `plugin.Plugin` (`Name() string`) and opts into any
subset of capability interfaces:

- **`UpstreamMessageHook`** (`OnUpstreamMessage(ctx, ev *MessageEvent) Verdict`):
  incoming IRC message from an upstream server, before core processes it.
- **`UpstreamSendHook`** (`OnUpstreamSend(ctx, ev *MessageEvent) Verdict`):
  outgoing IRC message about to be sent to an upstream server. `PONG` replies
  to server `PING`s and the liveness `PING` skip the queue and are not seen.
- **`DownstreamSendHook`** (`OnDownstreamSend(ctx, ev *MessageEvent) Verdict`):
  outgoing IRC message about to be sent to a downstream client.
- **`DownstreamMessageHook`** (`OnDownstreamMessage(ctx, ev *MessageEvent) Verdict`):
  incoming IRC message from a registered downstream client.
- **`ConnectionHook`**: observes `OnUpstreamConnected`,
  `OnUpstreamDisconnected`, `OnDownstreamConnected`, and
  `OnDownstreamDisconnected` with a `*ConnEvent`.
- **`CommandProvider`** (`Commands() []Command`): registers custom
  `BouncerServ` commands (with `Name`, `Usage`, `Desc`, `Admin`, and `Handler`).
- **`Configurable`** (`Configure(cfg map[string][]string) error`): receives
  key-value configuration from the server config block.

### Dispatch semantics

- **Ordering and short-circuiting**: `Manager` runs plugins in the order they
  are configured. Message hooks return `plugin.Continue` or `plugin.Drop`; a
  `Drop` verdict stops subsequent plugins and suppresses core handling or
  delivery of that message.
- **Copy-on-write messages**: hooks must never mutate `ev.Msg` in place, as the
  original `*irc.Message` may be shared with ring buffers or other downstreams.
  Call `ev.Mutable()` (which copies once and caches the copy on the event) or
  replace `ev.Msg = ev.Msg.Copy()` before editing. `UpstreamSendHook` plugins
  that split one outgoing message into several lines (such as `fish`) can
  append follow-up messages to `ev.Extra` so all fragments are sent in order.
- **Panic isolation**: every hook and command invocation recovers panics per
  plugin, logs the panic and stack trace via `slog`, and continues dispatching
  to remaining plugins. After `Options.MaxPanics` panics (default `10`), the
  offending plugin is automatically disabled and an error is logged; reloading
  plugins (`SIGHUP` or server plugin updates) replaces panic-disabled instances
  with fresh ones.
- **Server-only plugins**: plugins that only implement `AuthHook` or
  `ScopeServer` actions (without per-user/network hooks, settings, actions, or
  non-admin commands) are flagged `Info.ServerOnly`, omitted from per-user
  plugin lists, and their `Command.Admin` commands bypass per-user enablement.
- **Zero-cost fast path**: per-hook slices are precomputed in `NewManager`, so
  dispatching a hook with no listeners (or calling methods on a `nil`
  `*Manager`) is an allocation-free no-op.

## Concurrency rules

Plugins can embed `plugin.NoopConnectionHook` and implement only the
connection callbacks they use. For upstream messages,
`ev.CurrentNick()` returns the event nick and falls back to the host's
registered upstream nick.

Nubbe processes each user's upstream and downstream events on a single per-user
event-loop goroutine (see [Architecture](architecture.md)).

1. **Never block in a hook**: message and connection hooks run synchronously on
   the per-user goroutine. Do not perform network I/O, slow disk I/O, or sleeps
   inline. Spawn a goroutine for slow work.
2. **Use `Host` for async sends**: `Host.SendToUpstream`,
   `Host.SendToDownstreams`, `Host.SendToDownstream`, and
   `Host.SendToOtherDownstreams` are asynchronous — the core queues messages
   onto the target user's event loop. Safe to call from hooks or background
   goroutines. Copy the scoped host and any other event fields you need before
   starting asynchronous work. During dispatch, the manager reuses the event
   and assigns the host for each plugin.
3. **Synchronize shared plugin state**: a single `Plugin` instance serves all
   users, so its hooks may run concurrently on different user goroutines. Guard
   any mutable plugin state with a mutex or atomics (immutable config parsed in
   `Configure` needs no locking).

## Writing and enabling a plugin

1. Create a package (for example `plugins/<name>`) importing
   `github.com/klppl/nubbe/plugin` (never import the root `nubbe` package).
2. Implement `plugin.Plugin` plus any capability interfaces you need.
3. Register a factory in `init()`:

```go
func init() {
	plugin.Register(New)
}
```

4. Blank-import the package in `cmd/nubbed/plugins.go` so its `init()` runs at
   startup:

```go
import _ "github.com/klppl/nubbe/plugins/highlight"
```

5. Enable and configure the plugin in the `nubbed` config file using the
   repeatable `plugin` block directive:

```scfg
plugin highlight {
	keyword alert
	keyword "production down"
}
```

   Plugin blocks are evaluated in the order they appear in the config file.
   Plugin names must be non-empty, unique, and match a compiled-in plugin
   (otherwise `nubbed` exits at startup and lists available plugins). Child
   directives inside a `plugin` block are combined into `map[string][]string`
   and passed to `Configurable.Configure`; nested child blocks are rejected.
   A plugin with no options can be enabled as `plugin <name>` or
   `plugin <name> {}`.

   `SIGHUP` applies changes to these directives. Administrators can also load,
   configure and unload compiled-in plugins from the web admin Plugins tab
   or with `nubbectl api server plugin`. The configuration file takes
   precedence and its plugins appear first, in file order. Admin-managed
   plugins persist in the database and run in load order. When both sources
   name the same plugin, Nubbe logs a warning and uses the file entry.

   `ServerSettingsProvider` declares typed server options for `Configure`.
   Nubbe ignores `Setting.Scope` for these declarations. A list maps to repeated
   values. Plugins with no schema accept a flat scfg configuration, with one
   directive per line. Single or double quotes group values containing spaces.
   A backslash escapes the next character, lines starting with `#` are comments,
   and repeating a key appends values. Nested blocks are rejected. Raw options
   are write-only. For typed settings, secret values are also write-only.
   An omitted secret is preserved on update and an explicit empty value clears it.

   A manager refresh keeps instances whose name and configuration have stayed
   the same. A configuration that fails to construct or initialize leaves
   the active manager intact. Unloading cancels the plugin's initializer context
   and preserves its per-user and per-network data.

See `plugins/highlight` for a complete working example, `plugin/plugintest`
for testing a plugin against the real `plugin.Manager` with an in-memory
backend, and `internal/bouncer/plugin_test.go` / `internal/bouncer/plugin_platform_test.go` for end-to-end
bouncer integration tests.

## Per-user platform

Administrators load compiled-in plugins server-wide. Each user decides how
the loaded plugins apply to their networks, like ZNC user and network modules.

- **Enablement.** A loaded plugin is enabled for every user unless it
  implements `OptIn` (then disabled until enabled). Users override it for all
  their networks or per network (reserved setting key `enabled`). Message,
  connection and command hooks only run for users and networks where the
  plugin is enabled; `Host.Enabled(user, network)` reports the state.
- **Settings.** Implement `SettingsProvider` to declare settings
  (`plugin.Setting`: key, label, help, type `text|number|bool|select|secret|list`,
  scope `user|network`, options, default). The web admin UI, BouncerServ and
  the JSON API render and validate them generically. Read them with
  `Host.Setting(user, network, key)` or use `Host.SettingBool`,
  `Host.SettingInt(user, network, key, min, max)` or `Host.SettingList`.
  The getters use the stored value or the declared default. The integer
  getter clamps the result to the supplied bounds. Write with
  `Host.SetSetting`. `secret` values are write-only for users. On a
  renamed setting, `Setting.LegacyKey` preserves its storage key and
  accepts the previous spelling on reads and writes.
- **Storage.** `Host.Store()` is persistent key-value storage private to the
  plugin, per user and optionally per network (`network ""` is user-wide),
  stored in `PluginData` and deleted with the user or network. Passing both
  `user == ""` and `network == ""` stores server-wide plugin data in
  `server_plugin_data` (used by `fail2ban` to persist active bans across
  restarts and config changes). Reads come from memory; writes hit the
  database synchronously. A `plugin.JSONValue[T]` wraps a key with typed
  `Load`, `Set`, and atomic `Update` methods. Use `Update` when editing
  a stored value concurrently. Its callback may return
  `plugin.ErrDeleteJSONValue` to remove the key or `plugin.ErrKeepJSONValue`
  to leave it untouched.
- **Prometheus metrics.** `Host.Counter(name, help)` returns a monotonically
  increasing `plugin.Counter` exported as `nubbe_plugin_<plugin>_<name>` when
  a Prometheus listener is configured. Repeated calls (including after plugin
  reloads or reconfigurations) reuse the same collector without duplicate
  registration errors. Used by `fail2ban` and `webhook`.
- **Holding joins.** From `OnUpstreamConnected`, `ev.HoldJoins()` delays
  rejoining saved channels until the returned release function is called (from
  any goroutine) or 30 seconds pass. Use it to authenticate with services or
  set user modes (e.g. QuakeNet +x) before joining. `ev.Nick` carries the
  current nick.
- **Resumed sessions.** With `upstream-engine`, a connection that nubbe-engine
  kept open across a nubbed restart is resumed rather than registered again.
  `OnUpstreamConnected` then has `ev.Resumed` set: the session is already
  logged in and in its channels, so don't authenticate again. `HoldJoins` is a
  no-op on a resumed event. Lines the server sent while nubbed was away are
  then dispatched to `OnUpstreamMessage` like live traffic, with their
  original `time` tag.
- **Client and upstream state.** `Host.ClientCount(user, network)` returns the
  number of connected clients (e.g. to notify only when nobody is attached);
  downstream `ConnEvent` carries a unique `ClientID` and the client's sorted
  negotiated IRCv3 capabilities in `Caps` (check with `ev.HasCap("...")`).
  `Host.SendToDownstream(user, network, clientID, msg)` targets a single
  connected client, and `Host.SendToOtherDownstreams(user, network, excludeClientID, msg)`
  broadcasts to all clients on that network except the excluded one (used by
  `clientnotify` so a newly connected client does not receive its own notice).
  `Host.UpstreamNick(user, network)` returns the user's current nickname and
  `true` when that network's upstream connection is registered (or `"", false`
  when disconnected); `Host.Networks(user)` and `Host.Users()` enumerate users
  and networks. Plugins can be loaded, reconfigured, or enabled while networks
  are already connected, so message hooks should prefer `ev.Nick` and stateful
  commands, panels, or hooks should consult `Host.UpstreamNick` rather than
  relying only on `OnUpstreamConnected`.
- **Auth hooks.** `AuthHook` observes client connections
  (`OnConnectionAttempt`, return `Drop` to refuse by IP) and login results
  (`OnAuthResult`). Nubbe calls `OnConnectionAttempt` on accept, before
  checking SASL credentials, and after a failed SASL login. Both hooks run
  on connection goroutines and apply server-wide.
- **Background work.** Implement `Initializer` to get your `Host` and a context
  cancelled on shutdown, unload or reconfiguration, e.g. to run a delivery worker. `Describer` provides a
  one-line description for the UI.

- **Panels and actions.** Implement `PanelProvider` (read-only tables, e.g. a
  ban list) and `ActionProvider` (buttons with optional form fields, e.g.
  "unban", "log in now"), per user, per network or server-wide
  (`ScopeServer`, admins only). The web admin UI, JSON API and nubbectl render
  them generically, like ZNC module pages. Field values are validated against
  the declared fields before `RunAction` is called. Both run on web/API
  goroutines (and on the caller's user goroutine for BouncerServ `plugin
  ui|run`), so they must be safe for concurrent use and must not wait for a
  user's event loop. `UIRequest.Admin` is true for the server scope and, in
  user and network scopes, reports whether the *target* user is an
  administrator (an admin acting for another user gets that user's view).
  Return errors with user-facing messages: they are shown as-is. See
  [webadmin.md](webadmin.md#plugin-panels-and-actions).

Every hook, command and `Init` receives a `Host` scoped to the plugin, so
storage and settings never leak between plugins.

## Host behavior (`internal/bouncer/plugin_host.go`)

- `Host.SendToUpstream`, `Host.SendToDownstreams`, `Host.SendToDownstream`,
  and `Host.SendToOtherDownstreams` look up the user and perform a non-blocking
  send of `eventPluginSend` onto `u.events`. If the user's event queue is full,
  they immediately return an `"event queue full"` error rather than blocking
  (preventing deadlocks when called from a hook running on `user.run()`).
- In `user.run()`, `SendToUpstream` calls `uc.SendMessage` on the named
  network's active upstream connection; `SendToDownstreams`, `SendToDownstream`
  (filtering to `dc.id == targetClientID`), and `SendToOtherDownstreams`
  (skipping `dc.id == excludeClientID`) forward the message to matching
  downstreams bound to that network via `dc.SendMessage` (respecting
  per-downstream capabilities) and rewrite `NOTICE` target `*` to each
  downstream's current nick.
- `Host.Logger()` returns the server logger tagged with `component=plugin`.
- `Host.UpstreamNick(user, network)` reads a lock-free per-user snapshot
  updated on the user goroutine when an upstream registers, changes nick, or
  disconnects.

## Core choke points

`plugin.Manager` is wired into the bouncer core (via `Server.SetPlugins` and
`internal/bouncer/plugin_host.go`) and invokes hooks at these choke points. When no plugins are
configured, `srv.pluginManager()` returns `nil` and every call site skips event construction:

- **Incoming upstream** (`internal/bouncer/upstream.go`, `(*upstreamConn).handleMessage`): only
  when `uc.registered`, right after message normalization (stripping
  `label`/`batch` tags, applying `serverPrefix`, and normalizing the `time`
  tag) and before the `switch msg.Command` dispatch. On `Drop`, returns `nil`.
- **Outgoing upstream** (`internal/bouncer/upstream.go`, `(*upstreamConn).SendMessage`): only
  when `uc.registered`, before `message-tags` capability stripping and
  `uc.conn.SendMessage`. On `Drop`, returns without sending.
- **Outgoing downstream** (`internal/bouncer/downstream.go`, `(*downstreamConn).SendMessage`):
  only for registered downstreams attached to a user (`dc.registered &&
  dc.user != nil`), **before** per-downstream capability filtering so plugins
  inspect the unstripped message and any tags they add still obey client caps.
  On `Drop`, returns without sending.
- **Incoming downstream** (`internal/bouncer/downstream.go`,
  `(*downstreamConn).handleMessageRegistered`): at entry (when `dc.user != nil`)
  before the `switch msg.Command` dispatch. On `Drop`, returns `nil`.
- **Connection lifecycle** (`internal/bouncer/user.go`, `(*user).run` event loop):
  - `eventUpstreamConnected` → `Manager.UpstreamConnected`
  - `(*user).handleUpstreamDisconnected` (from `eventUpstreamDisconnected`) →
    `Manager.UpstreamDisconnected` (passing `uc.network.lastError`)
  - `eventDownstreamConnected` → `Manager.DownstreamConnected` (after welcome)
  - `eventDownstreamDisconnected` → `Manager.DownstreamDisconnected` (only for
    previously welcomed connections)
- **BouncerServ commands** (`internal/bouncer/service.go`, `handleServiceCommand` and
  `handleServiceHelp`): fallback lookup against `Manager.Commands()` when
  `serviceCommands.Get` does not match a built-in command. Enforces
  `Command.Admin` before invoking `Handler`, wires `CommandContext.Reply` to
  `ctx.print`, lists non-restricted plugin commands in `help`, and prints usage
  and description for `help <command>`.

## Bundled plugins

Enable a bundled plugin in the server Plugins tab, with `/msg *nubbe server
plugin load <name>`, or in a `plugin <name>` block; users then enable, disable
and configure it from the web admin UI, BouncerServ or `nubbectl api plugin
...`.

From IRC (`/msg *nubbe` or `/msg BouncerServ`), everything about a plugin starts
with its name:

```
plugins                         list plugins and whether they're on for you
fish                            show fish: state, settings, keys, actions, commands
plugin fish on|off|default      turn it on or off for all networks (-network for one)
plugin fish set mark "[enc] "   change a setting (per-network ones use the current network)
plugin fish run set target=#chan key=secret
plugin watch seen bob           run one of the plugin's own commands
server plugin load webhook allow-private-targets=true   (admins)
```

Actions can declare a `LegacyKey` so older action URLs, open forms, and
commands continue to run with the current action's input and confirmation rules.

| Plugin | What it does |
| --- | --- |
| [`autoop`](plugins/autoop.md) | Automatically grants `+o` or `+v` to trusted `nick!user@host` masks on join (rejects bare nicks and wildcard-only hosts). |
| `autoreply` | Sends a one-time `NOTICE` auto-reply to private messages while detached (see [reference](plugins/autoreply.md)). |
| `clientnotify` | Alerts other connected clients with a `BouncerServ` `NOTICE` when a client connects from a new IP (see [reference](plugins/clientnotify.md)). |
| [`fail2ban`](plugins/fail2ban.md) | Temporarily refuses IRC connections after repeated failed logins. |
| [`fish`](plugins/fish.md) | Encrypts and decrypts IRC messages and topics using FiSH. |
| [`flooddetach`](plugins/flooddetach.md) | Opt-in protection that pauses forwarding messages from flooding channels to clients until traffic subsides. |
| [`highlight`](plugins/highlight.md) | Server-wide and personal highlight rules (keywords, regex, channel filters) with a persistent highlight inbox. |
| `ignore` | Drops messages, notices, CTCPs and invites from ignored nicks or masks before they reach clients or chat history ([docs](plugins/ignore.md)). |
| [`kickrejoin`](plugins/kickrejoin.md) | Opt-in automatic rejoin after being kicked, with configurable delay and max attempts. |
| `nickserv` | Identifies to NickServ on connect when SASL isn't available, ghosts and keeps your nick. See [nickserv](plugins/nickserv.md). |
| `qauth` | Logs in to QuakeNet's Q on connect (CHALLENGEAUTH) and sets +x before joining channels. See [qauth](plugins/qauth.md). |
| `watch` | Last-seen records and join/part/quit alerts for chosen nicks (`seen <nick>`). See [watch](plugins/watch.md). |
| `webhook` | Delivers push notifications to Discord, Slack, ntfy, or generic JSON webhooks on highlights and PMs (see [reference](plugins/webhook.md)). |
