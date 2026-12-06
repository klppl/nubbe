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
  outgoing IRC message about to be sent to an upstream server.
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
  replace `ev.Msg = ev.Msg.Copy()` before editing.
- **Panic isolation**: every hook and command invocation recovers panics per
  plugin, logs the panic and stack trace via `slog`, and continues dispatching
  to remaining plugins. After `Options.MaxPanics` panics (default `10`), the
  offending plugin is automatically disabled and an error is logged.
- **Zero-cost fast path**: per-hook slices are precomputed in `NewManager`, so
  dispatching a hook with no listeners (or calling methods on a `nil`
  `*Manager`) is an allocation-free no-op.

## Concurrency rules

Nubbe processes each user's upstream and downstream events on a single per-user
event-loop goroutine (see `doc/architecture.md`).

1. **Never block in a hook**: message and connection hooks run synchronously on
   the per-user goroutine. Do not perform network I/O, slow disk I/O, or sleeps
   inline. Spawn a goroutine for slow work.
2. **Use `Host` for async sends**: `Host.SendToUpstream` and
   `Host.SendToDownstreams` are asynchronous — the core queues messages onto the
   target user's event loop. Safe to call from hooks or background goroutines.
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

4. Blank-import the package in `cmd/nubbed` so its `init()` runs at startup:

```go
import _ "github.com/klppl/nubbe/plugins/highlight"
```

5. Enable and configure the plugin in the `nubbed` config file (planned `scfg`
   syntax):

```scfg
plugin highlight {
	keyword alert
	keyword "production down"
}
```

See `plugins/highlight` for a complete working example with unit tests using a
fake `plugin.Host`.

## Core choke points

When wiring `plugin.Manager` into the bouncer core, hooks are invoked at these
choke points:

- **Incoming upstream** (`upstream.go`, `(*upstreamConn).handleMessage`): right
  after message normalization (stripping `label`/`batch` tags, applying
  `serverPrefix`, and normalizing the `time` tag) and before the
  `switch msg.Command` dispatch. On `Drop`, return `nil`.
- **Outgoing upstream** (`upstream.go`, `(*upstreamConn).SendMessage`): before
  forwarding to `uc.conn.SendMessage`. On `Drop`, return without sending.
- **Outgoing downstream** (`downstream.go`, `(*downstreamConn).SendMessage`):
  before capability filtering/sending to the client connection. On `Drop`,
  return without sending.
- **Incoming downstream** (`downstream.go`,
  `(*downstreamConn).handleMessageRegistered`): at entry before the
  `switch msg.Command` dispatch. On `Drop`, return `nil`.
- **Connection lifecycle** (`user.go`, `(*user).run` event loop):
  - `eventUpstreamConnected` → `Manager.UpstreamConnected`
  - `(*user).handleUpstreamDisconnected` (from `eventUpstreamDisconnected`) →
    `Manager.UpstreamDisconnected`
  - `eventDownstreamConnected` → `Manager.DownstreamConnected`
  - `eventDownstreamDisconnected` → `Manager.DownstreamDisconnected`
- **BouncerServ commands** (`service.go`, `handleServiceCommand`): fallback
  lookup against `Manager.Commands()` when `serviceCommands.Get` does not match
  a built-in command (enforcing `Command.Admin` before invoking `Handler`, and
  including plugin commands in `help` output).
