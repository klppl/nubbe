# Running Nubbe behind Cloudflare Tunnel

Cloudflare Tunnel only carries HTTP(S) and WebSocket traffic for ordinary
visitors. Raw TCP through a tunnel needs `cloudflared access` running on every
client, and Cloudflare Spectrum only proxies arbitrary TCP on Enterprise plans.
So plan for two paths:

| Traffic | Path |
| --- | --- |
| Web admin UI | Tunnel → `http+admin+insecure://` |
| Web IRC clients (e.g. gamja) | Tunnel → `ws+insecure://` (WebSocket) |
| Native IRC clients (goguma, senpai, Halloy, WeeChat, …) | Direct `ircs://` on port 6697, **not** through Cloudflare |

If the bouncer is only for yourself, a VPN such as Tailscale is an alternative
to opening port 6697: connect your clients to the server's Tailscale address.

## Container

The image is published as `ghcr.io/klppl/nubbe`. It runs as uid 1000, reads
`/etc/nubbe/config` and keeps its database in `/var/lib/nubbe`.
To build it locally instead (Docker or OrbStack), run `make image`, or
`make image PLATFORM=linux/amd64` for an x86 server from an Apple Silicon Mac.

```yaml
# compose.yaml
services:
  nubbe:
    image: ghcr.io/klppl/nubbe:latest
    container_name: nubbe
    restart: unless-stopped
    mem_limit: 256m
    volumes:
      - ./config:/etc/nubbe/config:ro
      - ./data:/var/lib/nubbe          # chown 1000:1000 data
      - ./certs:/etc/nubbe/certs:ro    # TLS certificate for direct ircs://
    ports:
      - "6697:6697"                    # native IRC clients, over TLS
    networks: [cloudflared_net]

networks:
  cloudflared_net:
    external: true
```

Only port 6697 is published. The web admin UI and the WebSocket listener stay
on the Docker network, where the `cloudflared` container reaches them by name.

## Config

```
hostname irc.example.org
title "Example bouncer"
tls /etc/nubbe/certs/fullchain.pem /etc/nubbe/certs/privkey.pem
db sqlite3 /var/lib/nubbe/main.db

listen ircs://:6697
listen ws+insecure://:8081
listen http+admin+insecure://:8080
listen unix+admin:///run/nubbe/admin
listen unix+adminapi:///run/nubbe/adminapi

# Trust X-Forwarded-For / Forwarded from cloudflared: use the subnet of the
# Docker network it shares with nubbe (docker network inspect cloudflared_net).
accept-proxy-ip 10.0.5.0/24

# Web clients allowed to open WebSocket connections
http-origin https://chat.example.org
```

The `+insecure` listeners log a warning at startup because they accept
plain-text connections on a non-loopback address. That is expected here: the
only thing that can reach them is `cloudflared` on the Docker network, and
Cloudflare terminates TLS. `http+admin+insecure` always marks session cookies
`Secure`, so the admin UI only works when browsers reach it over HTTPS.

## Tunnel routes

In Cloudflare Zero Trust → Networks → Tunnels → your tunnel → Public hostnames:

| Hostname | Service |
| --- | --- |
| `bouncer-admin.example.org` | `http://nubbe:8080` |
| `irc-ws.example.org` | `http://nubbe:8081` (WebSocket works over the same route) |

Put the admin hostname behind a Cloudflare Access policy as well, so only you
can reach the login page.

## Direct IRC: DNS, firewall and certificate

1. Add a DNS record for `irc.example.org` pointing to the server's public IP
   with the proxy **off** (grey cloud, "DNS only"). Cloudflare can't proxy IRC.
2. Allow inbound TCP 6697 from anywhere in the server firewall.
3. Get a certificate that IRC clients trust. Cloudflare origin certificates
   won't work because clients don't trust them. Let's Encrypt with the DNS-01
   challenge works even though port 80 isn't open, for example with
   `certbot certonly --dns-cloudflare` and a Cloudflare API token limited to
   *Zone → DNS → Edit*. Copy or mount the result into `./certs`.
4. After a renewal, reload the certificate without dropping connections:
   `docker kill -s HUP nubbe`.

## Admin from the server

```sh
docker exec -it nubbe nubbectl api user create -admin alex   # first admin (prompts for a password)
docker exec nubbe nubbectl api status
docker exec nubbe nubbectl user status                  # BouncerServ
```
