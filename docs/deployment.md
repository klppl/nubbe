---
title: Deployment
nav_order: 8
---

# Deployment

IRC clients need a TLS connection to Nubbe. Pick whichever fits your setup.

| Setup | Config |
|---|---|
| **Own certificate** (Let's Encrypt, …) | `tls <cert> <key>` and `listen ircs://:6697` |
| **Reverse proxy** terminates TLS (Caddy, nginx, relayd) | `listen irc://localhost:6667`, proxy 6697 → 6667 |
| **VPN** (Tailscale, WireGuard) | `listen irc+insecure://<vpn-ip>:6667`; the VPN encrypts |

Reload Nubbe (`SIGHUP`) after renewing a certificate.

## Docker with Cloudflare Tunnel

Cloudflare Tunnel carries HTTP and WebSocket, not raw IRC. Send the web parts
through the tunnel and give native clients a direct (or VPN) path.

| Traffic | Path |
|---|---|
| Web admin | Tunnel → `http+admin+insecure://:8080` |
| Web clients (gamja) | Tunnel → `ws+insecure://:8081` |
| Native IRC clients | Direct `ircs://:6697`, or over Tailscale |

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
      - "100.64.0.1:6667:6667"    # your Tailscale IP: never on the public interface
    networks: [cloudflared_net]

volumes:
  engine_sock:
  engine_buffers:

networks:
  cloudflared_net:
    external: true
```

```
db sqlite3 /var/lib/nubbe/main.db
listen irc+insecure://:6667
listen http+admin+insecure://:8080
listen ws+insecure://:8081
listen unix+admin:///run/nubbe/admin
listen unix+adminapi:///run/nubbe/adminapi
upstream-engine /run/nubbe-engine/engine.sock
# the Docker network cloudflared is on
accept-proxy-ip 172.18.0.0/16
# where your web client (gamja) is hosted
http-origin https://chat.example.org
```

Update `nubbe` without dropping IRC connections by recreating only `nubbe`:

```sh
docker compose pull nubbe
docker compose up -d --no-deps nubbe
```

Size `nubbe-engine`'s `mem_limit` to at least your detached buffer budget
(roughly `-buffer-bytes` × networks, capped by `-buffer-total-bytes`, default
64 MiB) plus 32 MiB headroom (at least 96 MiB with the defaults; `128m` above).
The engine image includes a `HEALTHCHECK` running `nubbe-engine -check` on the
default `-listen` socket; if you override `-listen`, override `healthcheck:`
with the same path too. See [Restart without disconnecting](engine) for
details.

Engine flags can also live in a config file (`flag value`, one per line)
passed with `-config <file>` and reloaded without dropping connections via
`docker kill -s HUP nubbe-engine`.

In Cloudflare Zero Trust, route `admin.example.org` to `http://nubbe:8080`
and `irc-ws.example.org` to `http://nubbe:8081` (WebSocket works over the
same route). Protect the admin hostname with
Cloudflare Access.

## Public HTTP listener

The shared HTTP listener allows 10 seconds for request headers and closes idle
HTTP keep-alive connections after two minutes. These limits leave upgraded
WebSocket connections and upload body handling to their respective handlers.

## Guides

- [Restart without disconnecting](engine): run `nubbe-engine` so `nubbe` restarts and upgrades don't drop IRC connections
- [Cloudflare Tunnel, in depth](https://github.com/klppl/nubbe/blob/main/contrib/cloudflare-tunnel.md)
- [Caddy](https://github.com/klppl/nubbe/blob/main/contrib/caddy.md),
  [nginx](https://github.com/klppl/nubbe/blob/main/contrib/nginx.md),
  [certbot](https://github.com/klppl/nubbe/blob/main/contrib/certbot.md)
- [systemd unit](https://github.com/klppl/nubbe/blob/main/contrib/nubbed.service)

## Backups

Use the [backup and restore guide](backup) to capture the database, filesystem history, uploads and configuration together.
