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
  nubbe:
    image: ghcr.io/klppl/nubbe:latest
    restart: unless-stopped
    volumes:
      - ./config:/etc/nubbe/config:ro
      - ./data:/var/lib/nubbe
    ports:
      - "100.64.0.1:6667:6667"    # your Tailscale IP: never on the public interface
    networks: [cloudflared_net]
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
# the Docker network cloudflared is on
accept-proxy-ip 172.18.0.0/16
# where your web client (gamja) is hosted
http-origin https://chat.example.org
```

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

Back up the `db` file (or PostgreSQL database). It holds users, networks,
plugin settings and, with the default `message-store db`, chat history.
