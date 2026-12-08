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
`/run/nubbe-engine`. Pin `nubbe-engine` to a version tag so routine `nubbe`
updates don't restart it.

```yaml
services:
  nubbe-engine:
    image: ghcr.io/klppl/nubbe-engine:0.3
    restart: unless-stopped
    volumes:
      - engine_sock:/run/nubbe-engine
    networks:
      - outbound

  nubbe:
    image: ghcr.io/klppl/nubbe:latest
    restart: unless-stopped
    depends_on:
      - nubbe-engine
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

networks:
  outbound:
  clients:
```

Only `nubbe-engine` makes outbound connections to IRC servers. If `nubbe`
serves clients behind a reverse proxy or Cloudflare Tunnel (no published
`ports`), `clients` can be marked `internal: true` so `nubbe` has no direct
outbound internet access at all.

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

## Updating

Pull and recreate only `nubbe` — leave `nubbe-engine` running:

```sh
docker compose pull nubbe
docker compose up -d --no-deps nubbe
```

The new `nubbe` container attaches to every existing session and replays any
lines buffered during the restart.

## Engine flags

Pass flags as the container `command:` or on the command line when running
`nubbe-engine` directly:

| Flag | Default | Meaning |
|---|---|---|
| `-listen <path>` | `/run/nubbe-engine/engine.sock` | Unix socket path (created with mode `0600`) |
| `-buffer-lines <n>` | `20000` | Maximum IRC lines buffered per detached session |
| `-buffer-bytes <n>` | `8388608` (8 MiB) | Maximum bytes buffered per detached session |
| `-max-detach <duration>` | `24h` | Close a detached session after this long (`0` keeps it forever) |
| `-ping-interval <duration>` | `2m` | Send a `PING` after this long without a line from the server (`0` disables the liveness check) |
| `-ping-timeout <duration>` | `1m` | Close the server connection if nothing arrives this long after that `PING` |
| `-allow-uid <uid>` | — | Also accept socket connections from this user ID (repeatable) |
| `-debug` | `false` | Enable debug logging |
| `-version` | — | Print version and exit |

Sending `SIGTERM` stops `nubbe-engine` cleanly and sends `QUIT` to every
connected IRC network.

## Limits

- **Updating the engine drops connections.** `nubbe-engine` is intentionally
  small and changes rarely, but restarting or upgrading it disconnects IRC
  networks.
- **Buffer limits.** If a detached session exceeds `-buffer-lines` or
  `-buffer-bytes`, the engine drops the buffered lines while continuing to
  track IRC state. When `nubbed` resumes the session, users receive a
  *"may have missed messages"* notice and the session is marked with a gap
  in admin status.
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
