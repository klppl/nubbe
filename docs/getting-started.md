---
title: Getting started
nav_order: 2
---

# Getting started
{: .no_toc }

1. TOC
{:toc}

---

## 1. Install

### Docker (recommended)

The image `ghcr.io/klppl/nubbe` runs on amd64 and arm64, runs as uid 1000,
reads `/etc/nubbe/config` and stores its database in `/var/lib/nubbe`.

```yaml
# compose.yaml
services:
  nubbe:
    image: ghcr.io/klppl/nubbe:latest
    container_name: nubbe
    restart: unless-stopped
    volumes:
      - ./config:/etc/nubbe/config:ro
      - ./data:/var/lib/nubbe          # sudo chown 1000:1000 data
      - ./certs:/etc/nubbe/certs:ro    # your TLS certificate
    ports:
      - "6697:6697"                    # IRC over TLS
```

Tags: `latest` (newest release), `0.3` (newest 0.3.x), `0.3.0` (exact
version) and `edge` (the main branch).

{: .tip }
Add [`nubbe-engine`](engine) (`ghcr.io/klppl/nubbe-engine`) to update Nubbe
without dropping your IRC connections.

### Binaries

Download a static build for Linux, macOS or FreeBSD from the
[releases page](https://github.com/klppl/nubbe/releases). Each archive holds
`nubbed` (the daemon), `nubbectl`, `nubbedb` and [`nubbe-engine`](engine), the man pages, an example
config and a systemd unit. Check it against `SHA256SUMS`.

### From source

```sh
git clone https://github.com/klppl/nubbe && cd nubbe
make && sudo make install
```

You need Go. SQLite uses cgo by default; build with
`GOFLAGS=-tags=moderncsqlite` for a pure-Go binary.

## 2. Configure

A small, complete config for a server with a TLS certificate:

```
hostname irc.example.org
tls /etc/nubbe/certs/fullchain.pem /etc/nubbe/certs/privkey.pem
db sqlite3 /var/lib/nubbe/main.db

# IRC clients
listen ircs://:6697
# web admin, reached via an SSH tunnel or a proxy
listen http+admin://127.0.0.1:8080
# local admin sockets for nubbectl
listen unix+admin:///run/nubbe/admin
listen unix+adminapi:///run/nubbe/adminapi
```

No certificate? Put Nubbe behind a reverse proxy that handles TLS, or reach it
over a VPN such as Tailscale. See [Deployment](deployment) and the full
[configuration reference](configuration).

## 3. Create your account

With the daemon running, create the first admin. It asks for a password:

```sh
nubbectl api user create alex -admin
```

In Docker: `docker exec -it nubbe nubbectl api user create alex -admin`.
Change passwords on a running daemon through the web admin,
`nubbectl api user update alex -password-prompt`, or
`/msg *nubbe user update -password …`. Use `nubbedb change-password` only
while the daemon is stopped. Enter a nonempty password at the prompt or on
standard input.

## 4. Connect a client

Use the server's address, port 6697 with TLS, and:

- **Username:** `alex` if your client supports `soju.im/bouncer-networks`
  (goguma, gamja, senpai, Halloy). It shows all your networks.
- **Username:** `alex/irc.libera.chat` for any other client. Nubbe adds the
  network on first connect. Use one client "server" entry per network.
- **Password:** your Nubbe password.

More in [Connecting clients](clients).

## 5. Make it yours

- Open the [web admin](web-admin) to add networks, channels and plugins.
- Or stay in your client and type `/msg *nubbe help`. See [Chat commands](commands).
- Coming from ZNC? [Import your ZNC config](from-znc).
