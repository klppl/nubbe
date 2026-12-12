---
title: "Upstream engine"
parent: Development
nav_order: 5
---

# Upstream engine

`nubbe-engine` holds upstream IRC TCP/TLS connections in a separate process
so `nubbed` can restart without dropping networks.

| Package | Role |
|---|---|
| `internal/engineproto/` | Wire protocol, framing, TLS config builder, session state types, and client |
| `internal/engine/` | Engine session manager, IRC state tracker, and detach buffer |
| `cmd/nubbe-engine/` | Engine daemon binary |
| `internal/bouncer/` | Dials/resumes via `engineproto.Client` when `upstream-engine` is set, and exposes `ServerInfo.Engine` |

## Protocol

See [`internal/engineproto/engineproto.go`](https://github.com/klppl/nubbe/blob/main/internal/engineproto/engineproto.go)
for the complete specification.

`nubbed` opens a new Unix socket connection to `nubbe-engine` for each
operation. Control messages are single-line JSON objects terminated by `\n`
(max `MaxLineLength`, 1 MiB) carrying a protocol version `v`. The engine
speaks `MinVersion = 1` to `Version = 2`. A request carries the lowest version
that can express it (`Request.MinVersion`: 2 only when `dial.proxy` is set),
and the reply echoes it, so releases mix unless a proxy is used. The client
rejects a reply below the request's minimum or above its version with
`CodeVersion`: a version 1 engine answering a proxied request fails instead of
dialing directly. Version 2 adds `DialOptions.Proxy` (SOCKS5 URL, part of the
fingerprint; `omitempty`, so existing fingerprints are unchanged). Both
`nubbed` and the engine dial proxies with `internal/upstreamproxy`, which
sends host names unresolved to the proxy.

| Op | Request fields | Reply / behavior |
|---|---|---|
| `connect` (`OpConnect`) | `session`, `dial` (`DialOptions`), optional `recover` | Replies with `resumed`, `state`, `local_addr`, `remote_addr` (and `recovered`, `recovered_gap`, `recovered_detached_at`, see [buffer persistence](#buffer-persistence)), then hands the socket over to raw `\r\n`-delimited IRC lines in both directions |
| `close` (`OpClose`) | `session`, optional `quit` | Sends `QUIT` upstream, closes the session, replies `ok: true` |
| `list` (`OpList`) | — | Replies with `sessions` (`[]SessionInfo`, including `buffered_bytes`) for admin inspection and `nubbectl engine list` |

Successful `connect` and `list` replies include the optional `engine_version`
build version. Older clients ignore it, and older engines omit it.

Failed replies return `ok: false` with a `code` (`bad_request`, `version`,
`dial_failed`, `not_found`, `internal`) and human-readable `error`. A
`connect` that loses a race with engine shutdown (dialed, but quit before it
attached) fails with `internal`, not `dial_failed`.

## Peer check

`Engine.handle` first calls `checkPeer`: for a `*net.UnixConn` it reads the
peer uid (`peercred_linux.go`: `SO_PEERCRED`; `peercred_bsd.go`:
`LOCAL_PEERCRED` on darwin and freebsd) and drops the connection without a
reply unless the uid is the engine's (`Engine.uid`, `os.Getuid()`) or in
`Options.AllowedUIDs` (`-allow-uid`). `peercred_other.go` returns
`errPeerCredUnsupported`, which allows the connection; `Serve` warns once.

## Session lifecycle

1. **IDs and fingerprints.** `nubbed` names each session with
   `engineproto.SessionID(userID, networkID)` (`u<uid>/n<nid>`); the engine
   treats IDs as opaque. `DialOptions.Fingerprint()` hashes the dial target,
   TLS options, and local address.
2. **Connect / resume.** On `OpConnect`, if a session with the same ID and
   matching fingerprint exists, the engine attaches to it (closing any prior
   attached stream first) and sets `Reply.Resumed = true`. Otherwise it
   closes any old session with that ID and dials a fresh IRC connection.
   Only a session that has seen `001` is resumed: one detached during
   registration is closed with `QUIT` and replaced. `nubbed` also refuses a
   resume without a nick: it sends `OpClose` and connects again. The engine's
   20 s dial timeout is shorter than the client's 30 s reply timeout, so a
   slow dial fails in the engine rather than leaving an unregistered session.
3. **Detach.** If the Unix stream closes without `OpClose` (for instance
   when `nubbed` restarts or crashes), the session detaches. The engine
   keeps the IRC connection open, answers `PING`s, tracks IRC state, and
   buffers incoming lines (adding an IRCv3 `time` tag when missing). Server
   lines that do not parse (blank, whitespace-only or without a command) are
   dropped, attached or not.
4. **Replay and overflow.** On resume, `Reply.State` holds the detach-time
   `SessionState` snapshot (its `registration` lines keep only the latest
   `221` and `396`), followed on the stream by `State.Buffered` raw
   IRC lines before live traffic resumes. If the buffer exceeds
   `-buffer-lines` or `-buffer-bytes`, buffered lines are dropped,
   `State.Gap` is set, `State.Buffered` is `0`, and `Reply.State` reflects
   the current IRC state instead. `State.Away` is the last `305`/`306` the
   server sent (absent from older engines). `nubbed` restores its away state
   from it (or sends `AWAY` once if absent), requests the capabilities it
   wants that are not enabled yet (except `sasl`), and sends `MONITOR C`
   before monitoring its current targets again.
5. **Teardown.** `OpClose` sends `QUIT` and removes the session. An EOF
   from the IRC server closes the attached stream (so `nubbed` reconnects
   normally) or drops a detached session. A per-session liveness goroutine
   sends `PING :nubbe-engine-liveness` after `-ping-interval` without a
   server line and aborts the connection after `-ping-timeout` more; the
   matching `PONG` is dropped (neither relayed nor buffered). `nubbed`'s own
   check (`upstreamConn.watchLiveness`, token `nubbe-liveness`) sends
   `OpClose` on timeout so it doesn't resume the dead session. Detached sessions older than
   `-max-detach` are closed; `SIGTERM` sends `QUIT` to every session.
6. **Failures.** Each server line is parsed once with `xirc.ParseMessage`
   on the session's reader goroutine, outside the session lock (a buffered
   frame is parsed again on replay, see [buffer memory](#buffer-memory)). Locked
   sections release the lock with `defer`, and the reader, the stream writer
   and the request handler recover from panics: a panic closes only that
   session's IRC connection, which tears the session down.

## Metrics

`internal/engine/metrics.go` keeps event counters on the `Engine`
(`counters`: connects, dial errors, resumes, ping timeouts, buffer gaps) and
`Engine.Stats()` adds per-state gauges computed from the session map under
each session lock. `Engine.Collector()` exposes them as a
`prometheus.Collector`; `cmd/nubbe-engine/metrics.go` registers it with the Go
and process collectors on a private registry when `-metrics-listen` is set.
A buffer gap is counted when `bufferFrame` overflows a detached buffer or
`queueFrame` detaches a stream that fell too far behind; carrying an existing
gap into a new detach is not counted again.

`nubbectl engine list|close` (`cmd/nubbectl/engine.go`) uses
`engineproto.Client` directly.

## Stream writes

`writeClient` takes what is queued, up to `writeBatchSize` (64 KiB, at least
one frame), concatenates it and writes it with one `conn.Write`, so replaying
20,000 lines (about 1.2 MB) takes about 20 writes instead of 20,000, and live traffic
is still written as soon as it is queued. `delivered(st, frames, n)` then
removes from the queue only the frames written whole within the `n` bytes
the write reports: on a failed write, the frame cut short and those after it
stay queued and are buffered again by `endStream`, exactly as a single failed
line was before. A plain byte slice is used rather than `bufio.Writer`, whose
error path doesn't say how many bytes of a batch reached the socket.
`TestReplayBatchStreamDies` kills a stream mid-batch and checks that every
line arrives exactly once across two attaches.

## Buffer memory

A live `frame` has `raw` and the parsed `msg`. `bufferFrame` keeps only
`replay` (the line with a `time` tag; `tagged` says whether the engine added
it) and clears `raw` and `msg`: `frame.line()` strips the added tag to get the
server's line back and `frame.message()` parses it again when `delivered` or
a second `bufferFrame` needs it. Recovered frames keep `raw` and no `msg`.

`frame.cost()` (`len(wire())` plus `frameOverhead`, 72 bytes) is what buffer
limits, `bufferBytes`, `stream.bytes` and `Stats.BufferedBytes` count.
`BenchmarkBufferedLineMemory` measures the heap kept per buffered line
against it, and `TestBufferedLineMemory` keeps the two within a factor of
two. Measured with 20,000 100-byte lines: 516 B/line kept before (raw,
replay and the parsed message), 196 B/line after; for lines that already
carry a `time` tag, 773 before and 221 after.

`Engine.buffered` is the sum of detached `bufferBytes`, kept by
`session.addBufferBytes` and `session.dropBuffer` (on overflow, attach and
when the IRC connection ends). `receive`, the end of `writeClient` and
`Reconfigure` call `Engine.enforceBufferTotal` without a session lock: while
the sum exceeds `BufferTotalBytes`, it overflows the session with the most
`bufferBytes` (`trimMu` serializes it; session locks are taken one at a
time).

## Reconfiguration

`Engine.config` is an `atomic.Pointer` to an immutable `config` snapshot
(`Options` plus a `changed` channel); read it with `Engine.opts()` and never
modify it. `Engine.Reconfigure` stores a new snapshot (keeping `BufferDir`,
`Logger` and `Now`), closes the old `changed` channel, passes `BufferSync` to
the persister (`persister.setSync` wakes `syncLoop`) and calls
`session.trimBuffer` on every session, which overflows a detached buffer over
the new limits. `watchLiveness` and `Engine.expire` re-read the options each
round and also wake on `changed`, so a disabled liveness check or `MaxDetach`
can be turned on later.

`cmd/nubbe-engine/config.go` builds the settings: `defineFlags` defines
each reloadable flag on a `flag.FlagSet` with the current value as default,
so the command line (`flag.CommandLine`) gives the base settings and
`parseConfig` applies the `-config` file on a copy through a second FlagSet.
On `SIGHUP`, `reload` re-reads the file, logs restart-only differences
(`restartOnly`) and keeps their running values, sets the `slog.LevelVar` and
calls `Reconfigure`.

## Resume diagnostics

When a connection is in place (`eventUpstreamConnected`), `nubbed` stores
`upstreamConn.connectInfo` on `network.lastConnect`
(`internal/bouncer/resume_diag.go`): whether it went through the engine and,
from `Reply.State`, the resume, `Buffered` count, `Gap` and `DetachedAt`. It
is surfaced as `adminapi.NetworkStatus.LastConnect` (`last_connect` in JSON),
whose `Summary()` is the text BouncerServ, the web admin and `nubbectl` show.

## Buffer persistence

`internal/engine/persist.go`, enabled by `Options.BufferDir` (`-buffer-dir`).

- **File.** `<dir>/<hex(session ID)>.buf`: a JSON header line
  (`persistHeader`: `v`, `session`, `detached_at`, `gap`) followed by the
  buffered lines in replay form (with the `time` tag). `detach` opens it
  (truncating) and `bufferFrame` appends each buffered line, under the session
  lock. An overflow rewrites it as a header with `gap: true`. A write error
  logs, closes and deletes the file; the memory buffer carries on.
- **Sync.** `Options.BufferSync` > 0 marks files dirty and `syncLoop` fsyncs
  them on a ticker (and once at shutdown); 0 fsyncs after each write.
- **Lifetime.** `attach` of a resumed session and `OpClose` delete the file;
  `expireDetached` deletes it after quitting the session, and `expire` scans
  the directory once a minute for files of gone sessions older than
  `MaxDetach`. `readServer` only closes the file when the IRC connection
  ends, and shutdown leaves files in place.
- **Recovery.** `connect` dials a new connection, then `takeRecovered` reads
  and deletes the file if the request set `Recover` (otherwise it deletes
  it). `take` re-applies the buffer limits and drops a trailing partial
  line, setting `gap`. The frames are marked `recovered`: `attach` puts them
  ahead of the queue and sets `Reply.Recovered`, `RecoveredGap`,
  `RecoveredDetachedAt`; `delivered` does not track them and `bufferFrame`
  drops them if the stream ends first.
- **Protocol.** `Request.Recover` and the `Reply.Recovered*` fields are
  optional, so the protocol version is unchanged: an older engine ignores
  `recover`, and an older `nubbed` never sets it. `engineproto.Client`'s
  `ConnectRecover` reads the recovered lines into `Reply.RecoveredLines`.
- **nubbed.** `connectToUpstream` keeps them on `upstreamConn.recoveredLines`;
  after registration, `deliverRecovered` (`upstream_recover.go`) runs the
  `PRIVMSG`/`NOTICE` lines through `handleMessage` with `batch` and `label`
  removed and non-channel targets rewritten to the current nick, sends a
  service notice, and records the count in `network.lastConnect.Recovered`.
