---
title: Home
nav_order: 1
permalink: /
---

# Nubbe
{: .fs-9 }

An IRC bouncer that stays connected for you, keeps your history, and is easy to run.
{: .fs-6 .fw-300 }

[Get started](getting-started){: .btn .btn-primary .fs-5 .mb-4 .mb-md-0 .mr-2 }
[View on GitHub](https://github.com/klppl/nubbe){: .btn .fs-5 .mb-4 .mb-md-0 }

---

Nubbe keeps your IRC connections open on a server. Your phone, laptop and web
client all connect to Nubbe and see the same channels, nicks and history, even
for what happened while you were offline.

It's built on a modern IRCv3 core and adds the admin comfort of ZNC.

## Highlights

| Feature | What you get |
|---|---|
| **Many users, many networks** | One server for your whole group. SQLite or PostgreSQL. |
| **Chat history** | Clients fetch what they missed with IRCv3 `chathistory`. |
| **Web admin** | Users, networks, channels, plugins, logs and traffic in the browser. |
| **Plugins** | FiSH, NickServ, QuakeNet Q, ignore, webhooks, fail2ban and more, loaded live. |
| **Chat control** | Manage networks, plugins and the server from any IRC client with `/msg *nubbe`. |
| **Upgrade without disconnecting** | With [`nubbe-engine`](engine), restarts and updates never drop your IRC connections. |
| **Easy to run** | A single static binary or a small container image for amd64 and arm64. |

## Five-minute tour

Try it on your own machine with Docker:

```sh
mkdir nubbe && cd nubbe && mkdir data && sudo chown 1000:1000 data
cat > config <<'CONF'
db sqlite3 /var/lib/nubbe/main.db
listen irc+insecure://:6667
listen http+admin+insecure://:8080
listen unix+adminapi:///run/nubbe/adminapi
CONF
docker run -d --name nubbe -p 127.0.0.1:6667:6667 -p 127.0.0.1:8080:8080 \
  -v "$PWD/config:/etc/nubbe/config:ro" -v "$PWD/data:/var/lib/nubbe" \
  ghcr.io/klppl/nubbe:latest
docker exec -it nubbe nubbectl api user create alex -admin   # asks for a password
```

- **IRC:** connect your client to `localhost:6667` (no TLS) with username
  `alex/irc.libera.chat` and your password. Nubbe adds Libera Chat and
  connects.
- **Web admin:** open <http://localhost:8080> and sign in. The login cookie
  is marked `Secure`, which Chrome and Firefox accept on `localhost` over
  plain HTTP. Safari, and any browser reaching it by a LAN IP or hostname,
  may drop the cookie and fail to sign in: use Chrome or Firefox on the same
  machine, or put the web admin behind HTTPS.

This setup is for trying Nubbe locally. For a real server with TLS, see
[Getting started](getting-started).

## Where next

- [Getting started](getting-started): install, first user, first connection
- [Connecting clients](clients): which clients work best and how to set them up
- [Chat commands](commands): `/msg *nubbe` reference
- [Plugins](plugins/): what each plugin does and how to turn it on
- [Coming from ZNC](from-znc): concepts side by side, and importing your ZNC config
