---
title: Restart without disconnecting
nav_order: 9
---

# Restart without disconnecting
{: .no_toc }

`nubbe-engine` is a small companion daemon that holds your upstream IRC
connections over a local Unix socket. When you restart or upgrade `nubbed`,
the engine stays connected, answers server `PING`s, and buffers incoming
lines. The new `nubbed` resumes every session, so IRC networks never see a
quit/rejoin and the buffered lines are replayed, within the
[limits](#limits) on buffer size and detach time.

Without `upstream-engine`, Nubbe connects to IRC directly, just as before.
Use `nubbe-engine` when you want zero-downtime `nubbed` upgrades or restarts.

1. TOC
{:toc}

---

## Docker Compose

Run `nubbe-engine` alongside `nubbe` and share a named volume at
`/run/nubbe-engine`. Pin `nubbe-engine` to a version tag while leaving `nubbe`
on `:latest`: recreating `nubbe` resumes existing sessions, whereas restarting
`nubbe-engine` drops every IRC connection.

```yaml
services:
  nubbe-engine:
    # Pinned: restarting the engine drops every IRC connection, so upgrade it deliberately.
    image: ghcr.io/klppl/nubbe-engine:0.7
    restart: unless-stopped
    command: ["-buffer-dir", "/var/lib/nubbe-engine"]
    mem_limit: 128m
    volumes:
      - engine_sock:/run/nubbe-engine
      - engine_buffers:/var/lib/nubbe-engine
    networks:
      - outbound

  nubbe:
    # Unpinned: recreating nubbe alone resumes every session without dropping IRC.
    image: ghcr.io/klppl/nubbe:latest
    restart: unless-stopped
    depends_on:
      nubbe-engine:
        condition: service_healthy
    volumes:
      - ./config:/etc/nubbe/config:ro
      - ./data:/var/lib/nubbe
      - engine_sock:/run/nubbe-engine
    ports:
      - "6697:6697"
      - "8443:8443"
    networks:
      - clients

volumes:
  engine_sock:
  engine_buffers:

networks:
  outbound:
  clients:
```

An equivalent ready-to-use file is in
[`contrib/docker/compose.yaml`](https://github.com/klppl/nubbe/blob/main/contrib/docker/compose.yaml).

Only `nubbe-engine` makes outbound connections to IRC servers. If `nubbe`
serves clients behind a reverse proxy or Cloudflare Tunnel (no published
`ports`), `clients` can be marked `internal: true` so `nubbe` has no direct
outbound internet access at all.

The `nubbe-engine` image includes a Docker `HEALTHCHECK` that runs
`nubbe-engine -check` against the default `-listen` socket
(`/run/nubbe-engine/engine.sock`) every 30 seconds (10s timeout, 10s start
period, 3 retries). If you override `-listen`, override the container's
`healthcheck:` to pass the same `-listen` path, or the same `-config` file
when `listen` is set there: `-check` reads it too.

Size `mem_limit` for `nubbe-engine` from your detached buffer budget: roughly
`-buffer-bytes` (default 8 MiB) × networks, capped engine-wide by
`-buffer-total-bytes` (default 64 MiB), plus at least 32 MiB headroom for the
Go runtime and TLS connections. With the default 64 MiB cap, give
`nubbe-engine` at least 96 MiB (`128m` in the example).

You can also keep engine flags in a config file (`flag value`, one per line)
passed with `-config <file>`, and reload it without dropping IRC connections
via `docker kill -s HUP nubbe-engine` ([live reconfiguration](#live-reconfiguration)).

Point `nubbed` at the shared socket in your `config` file:

```
# connect to IRC servers through nubbe-engine
upstream-engine /run/nubbe-engine/engine.sock
```

Reload (`SIGHUP`, `docker kill -s HUP nubbe`) or restart `nubbe` to pick up
the directive: networks use it from their next connection. Sessions already
held by an engine stay there until their network is stopped, which closes them
on the engine they were dialed through. You can confirm the engine is
reachable and inspect held sessions on the **Server** page in the web admin
or with `nubbectl api server info`.

## Resume diagnostics

After a restart, `network status` (`/msg *nubbe`), the web admin dashboard and
networks page, and `nubbectl api network show` say for each network whether
the connection was resumed through the engine, how long it was detached, how
many buffered lines were replayed, and whether the buffer overflowed. After
the engine lost a connection, they say how many saved messages were
recovered:

```
Libera (ircs://irc.libera.chat) [connected]: 12 channels; resumed through nubbe-engine after 42s, 318 buffered lines replayed
```

## Updating

Pull and recreate only `nubbe` — `--no-deps` leaves `nubbe-engine` running so
IRC connections stay open:

```sh
docker compose pull nubbe
docker compose up -d --no-deps nubbe
```

The new `nubbe` container attaches to every existing session and replays any
lines buffered during the restart. When you intentionally upgrade
`nubbe-engine`, bump its pinned tag and run `docker compose up -d nubbe-engine`
(with `-buffer-dir` enabled, detached buffers are recovered on reconnect).

While `nubbe-engine` isn't running, for example while it restarts, `nubbed`
retries each network every 2 seconds instead of backing off, so networks are
back within seconds of the engine. Clients are told only if the engine stays
away for more than 30 seconds:

```
failed connecting/registering to Libera: nubbe-engine isn't running at /run/nubbe-engine/engine.sock (or is restarting); retrying every 2s
```

The web admin **Server** page, `nubbectl api server info`, and
`nubbectl engine list` show the running engine version. Engines from 0.6 or
earlier appear as `unknown (0.6 or older)`. With a reachable admin API,
`nubbectl engine list` also shows the running `nubbed` version.

An older engine can keep running across routine `nubbed` upgrades. When both
versions are known, Nubbe shows an update note if the engine is older. Plan
an engine restart when you need an engine-specific fix or feature. Schedule
it for a maintenance window because restarting the engine disconnects every
IRC network it holds.

## Engine flags

Pass flags as the container `command:` or on the command line when running
`nubbe-engine` directly:

| Flag | Default | Meaning |
|---|---|---|
| `-config <path>` | — | Read settings from this file and re-read it on `SIGHUP` ([live reconfiguration](#live-reconfiguration)) |
| `-listen <path>` | `/run/nubbe-engine/engine.sock` | Unix socket path (created with mode `0600`) |
| `-buffer-lines <n>` | `20000` | Maximum IRC lines buffered per detached session |
| `-buffer-bytes <n>` | `8388608` (8 MiB) | Maximum memory buffered per detached session, in bytes ([how it is counted](#buffer-memory)) |
| `-buffer-total-bytes <n>` | `67108864` (64 MiB) | Maximum memory of all detached sessions' buffers together; past it the largest buffer is dropped (`0` for no limit) |
| `-buffer-dir <path>` | — | Save detached-session buffers there so they survive an engine restart or crash ([persistence](#buffer-persistence)) |
| `-buffer-sync <duration>` | `1s` | With `-buffer-dir`, sync buffer files to disk this often (`0` after every line) |
| `-max-detach <duration>` | `24h` | Close a detached session after this long (`0` keeps it forever) |
| `-ping-interval <duration>` | `2m` | Send a `PING` after this long without a line from the server (`0` disables the liveness check) |
| `-ping-timeout <duration>` | `1m` | Close the server connection if nothing arrives this long after that `PING` |
| `-allow-uid <uid>` | — | Also accept socket connections from this user ID (repeatable) |
| `-metrics-listen <host:port>` | — | Serve [Prometheus metrics](#metrics) at `/metrics` (loopback only) |
| `-metrics-insecure` | `false` | Allow a non-loopback `-metrics-listen` address |
| `-debug` | `false` | Enable debug logging |
| `-check` | `false` | Check that a running engine answers on `-listen` and exit `0` (or `1` on error) |
| `-version` | — | Print version and exit |

Sending `SIGTERM` stops `nubbe-engine` cleanly and sends `QUIT` to every
connected IRC network. `SIGHUP` reloads the settings without dropping any
connection.

## Live reconfiguration

Restarting `nubbe-engine` drops every IRC connection, so its tunables can
change while it runs. Put them in a file passed with `-config`, edit it, and
send `SIGHUP`:

```
# /etc/nubbe-engine.conf: one "flag value" per line, flag names without "-"
buffer-lines 50000
buffer-bytes 16777216
max-detach 48h
ping-interval 3m
allow-uid 1001
debug true
```

- Flags on the command line are the defaults; the file overrides them. An
  `allow-uid` line replaces all `-allow-uid` flags. `#` starts a comment
  only at the beginning of a line. A boolean flag alone means `true`.
- Reloaded live: `buffer-lines`, `buffer-bytes`, `buffer-total-bytes`, `max-detach`,
  `ping-interval`, `ping-timeout`, `buffer-sync`, `allow-uid` and `debug`.
- New buffer limits apply from the next buffered line. A detached session
  already holding more than a lowered limit overflows to a gap, as if the
  limit had been reached.
- `listen`, `buffer-dir`, `metrics-listen` and `metrics-insecure` are read
  at startup only; a reload that changes them logs that they need a
  restart.
- A file that fails to parse is ignored with an error in the log, and the
  current settings stay. Without `-config`, `SIGHUP` changes nothing.

With Docker, mount the file read-only and signal the container:

```yaml
  nubbe-engine:
    image: ghcr.io/klppl/nubbe-engine:0.7
    command: ["-config", "/etc/nubbe-engine.conf"]
    volumes:
      - engine_sock:/run/nubbe-engine
      - ./nubbe-engine.conf:/etc/nubbe-engine.conf:ro
```

```sh
docker kill -s HUP nubbe-engine           # container named nubbe-engine
docker compose kill -s HUP nubbe-engine   # or the Compose service
```

Edit the file in place (or mount its directory instead): some editors
replace the file, and a single-file bind mount keeps showing the old one.

## Buffer persistence

By default the buffer of a detached session lives in the engine's memory, so
a crash or restart of `nubbe-engine` loses it along with the IRC connections.
With `-buffer-dir`, the engine also appends what it buffers to one file per
session in that directory (created with mode `0700`, files `0600`):

```yaml
  nubbe-engine:
    image: ghcr.io/klppl/nubbe-engine:0.7
    command: ["-buffer-dir", "/var/lib/nubbe-engine"]
    volumes:
      - engine_sock:/run/nubbe-engine
      - engine_buffers:/var/lib/nubbe-engine
```

When `nubbed` reconnects a network whose IRC connection the engine lost (the
engine restarted, crashed, or the server dropped a detached session), the
engine dials a new connection and sends the saved lines first. `nubbed`
registers as usual, then stores the saved `PRIVMSG`s and `NOTICE`s in chat
history with their original time and relays them to clients. Joins, modes
and other saved lines described the lost connection and are skipped. Clients
get a notice: *"N saved messages recovered, later messages may have been
missed"*: whatever was said between losing the connection and the new one
cannot be recovered.

- **Size.** A file holds at most what the memory buffer holds
  (`-buffer-lines`, `-buffer-bytes`). When the buffer overflows, the file is
  cut down to a header that records the gap.
- **Durability.** Every line is written to the file as it arrives, so a
  crash of the engine process loses nothing written. Files are synced to
  disk every `-buffer-sync` (default `1s`): a power loss or kernel crash can
  lose the lines of the last interval. `-buffer-sync 0` syncs every line,
  which costs a disk flush per message. A line cut short by a crash is
  dropped and counted as a gap.
- **Lifetime.** A file is removed when its session resumes (the lines are
  still in memory), when it is recovered, on `nubbectl engine close` or
  network deletion, and once it is older than `-max-detach`.
- **Disk errors.** If a write fails, the engine logs a warning and keeps the
  session's buffer in memory only.
- **Compatibility.** Recovery needs `nubbed` from the same release or newer.
  An older `nubbed` doesn't ask for the saved lines and the engine discards
  them.

## Metrics

With `-metrics-listen 127.0.0.1:9101`, the engine serves Prometheus metrics
at `http://127.0.0.1:9101/metrics`. The address must be loopback unless you
add `-metrics-insecure` (for example to scrape it from another container on a
private network). The endpoint has no authentication.

| Metric | Type | Meaning |
|---|---|---|
| `nubbe_engine_sessions{state="attached"\|"detached"}` | gauge | IRC sessions held, by state |
| `nubbe_engine_buffered_lines` | gauge | Lines detached sessions hold for replay |
| `nubbe_engine_buffered_bytes` | gauge | Memory detached sessions hold for replay, counted as for `-buffer-bytes` |
| `nubbe_engine_sessions_with_gap` | gauge | Detached sessions whose buffer overflowed |
| `nubbe_engine_connects_total` | counter | IRC connections dialed |
| `nubbe_engine_dial_errors_total` | counter | Failed dials |
| `nubbe_engine_resumes_total` | counter | Detached sessions resumed by `nubbed` |
| `nubbe_engine_ping_timeouts_total` | counter | Connections closed by the liveness check |
| `nubbe_engine_buffer_gaps_total` | counter | Times a session's buffer overflowed |

Go runtime and process metrics (`go_*`, `process_*`) are included too.

## Inspecting sessions

`nubbectl engine` talks to the engine socket directly, so it works while
`nubbed` is stopped. It uses `-socket`, else `upstream-engine` from the
config file, else `/run/nubbe-engine/engine.sock`:

```sh
nubbectl engine list                  # sessions, state, buffered lines
nubbectl -o json engine list
nubbectl engine close u1/n2 Bye       # send QUIT and end a session
```

Session IDs are `u<user ID>/n<network ID>`. Closing a session that
`nubbed` is attached to makes `nubbed` reconnect the network. The web admin
**Server** page and `nubbectl api server info` show the same sessions with
user and network names.

## Limits

- **Updating the engine drops connections.** `nubbe-engine` is intentionally
  small and changes rarely, but restarting or upgrading it disconnects IRC
  networks. A live TLS connection can't be handed to a new process: Go's TLS
  stack has no way to export its keys and record state, and most IRC
  connections use TLS. With [buffer persistence](#buffer-persistence)
  (`-buffer-dir`), lines buffered while `nubbed` was away survive the
  upgrade and are recovered on the new connection.
- **Buffer limits.** If a detached session exceeds `-buffer-lines` or
  `-buffer-bytes`, the engine drops the buffered lines while continuing to
  track IRC state. When `nubbed` resumes the session, users receive a
  *"may have missed messages"* notice and the session is marked with a gap
  in admin status. When all detached sessions together exceed
  `-buffer-total-bytes`, the session with the largest buffer is the one
  that overflows, whichever session received the line.

## Buffer memory

`-buffer-bytes`, `-buffer-total-bytes`, the `buffered_bytes` of
`nubbectl engine list` and the `nubbe_engine_buffered_bytes` metric count
what a buffered line keeps in memory: the line as it will be replayed (with
its `time` tag) plus an estimated 72 bytes of bookkeeping. A typical
100-byte chat line counts about 200 bytes, so the default 8 MiB holds
around 40,000 such lines and `-buffer-lines` (20,000) is usually reached
first. The 64 MiB total covers about 330,000 lines across all sessions.
Engines before 0.7 counted only the line itself, while keeping several
times more memory per line.
- **Auto-away waits after a restart.** A resumed `nubbed` gives clients two
  minutes to reconnect before marking you away, so a restart doesn't show up
  as away and back. If you were auto-away when `nubbed` restarted, the first
  client to connect marks you back.
- **Hung servers.** The engine pings a silent server, attached or detached,
  and closes the connection if it doesn't answer (`-ping-interval`,
  `-ping-timeout`). `nubbed` runs the same check on its side and closes the
  engine session when it fires, so the reconnect dials the server again.
- **Detach timeout.** If `nubbed` does not reconnect within `-max-detach`,
  the engine closes the session.
- **`identd` and `upstream-user-ip`.** Because the engine owns the TCP
  sockets to IRC servers, outbound source IPs (`upstream-user-ip`) and
  `identd` visibility apply to the engine's host or container.
- **Proxies.** For a network with a SOCKS5 proxy (`-proxy`), the engine
  dials the proxy, which resolves the server name. This needs an engine from
  the same release or newer: an older engine refuses with a version error
  instead of connecting directly. Changing the proxy opens a fresh connection.
- **Unix-socket networks.** Networks using `irc+unix://` are dialed by
  `nubbed` directly, not through the engine.

## Security

{: .warning }
Anyone who can connect to the `nubbe-engine` socket has full control over
every IRC connection it holds: they can attach to streams, send or read IRC
traffic, and close sessions.

- `nubbe-engine` creates its socket with mode `0600`.
- On accept, it checks the peer's user ID (`SO_PEERCRED` on Linux,
  `LOCAL_PEERCRED`/`getpeereid` on macOS and FreeBSD) and closes connections
  from any user other than its own, without a reply. If `nubbed` must run as
  another user, allow it with `-allow-uid <uid>`. Rejections are logged as
  `rejected engine connection`. On other platforms the check is skipped and
  the engine logs a warning at startup.
- Keep both containers running as UID `1000` (the default `nubbe` user in
  both images) so `nubbed` can connect without loosening permissions.
- Do not mount the socket volume into unrelated containers.

For the full flag reference, see the
[nubbe-engine(1) man page](https://github.com/klppl/nubbe/blob/main/docs/man/nubbe-engine.1.scd).
