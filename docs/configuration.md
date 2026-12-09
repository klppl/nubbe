---
title: Configuration
nav_order: 7
---

# Configuration
{: .no_toc }

Nubbe reads `/etc/nubbe/config` (or `-config <path>`). One directive per line,
`#` starts a comment. Reload with `SIGHUP` (`docker kill -s HUP nubbe`): most
settings, plugins and log options apply without a restart.

1. TOC
{:toc}

---

## Example

```
hostname irc.example.org
title "Example bouncer"
tls /etc/nubbe/certs/fullchain.pem /etc/nubbe/certs/privkey.pem
db sqlite3 /var/lib/nubbe/main.db

listen ircs://:6697
listen https+admin://:8443
listen unix+admin:///run/nubbe/admin
listen unix+adminapi:///run/nubbe/adminapi

plugin fail2ban {
	count 5
	timeout 15m
}
```

## Listeners

`listen <uri>`, repeat for each. Plain-text listeners must use a loopback
address unless the scheme ends in `+insecure`.

| URI | For |
|---|---|
| `ircs://[host][:6697]` | IRC clients over TLS (the default) |
| `irc://localhost[:6667]` | Plain IRC on loopback, behind a TLS proxy |
| `irc+insecure://[host][:6667]` | Plain IRC on any address (VPN, Docker network) |
| `wss://`, `ws+insecure://` | WebSocket, for web clients like gamja |
| `https+admin://[:8443]` | Web admin over HTTPS (uses `tls`) |
| `http+admin://localhost[:8080]` | Web admin, loopback only |
| `http+admin+insecure://[:8080]` | Web admin behind a TLS proxy on another host |
| `unix+admin://[path]` | `nubbectl` chat commands |
| `unix+adminapi://[path]` | JSON API for `nubbectl api` (full admin access, mode 0600) |
| `http+prometheus://localhost:<port>` | Prometheus metrics |
| `ident://[:113]` | Ident server |

Unix-socket variants (`unix://`, `ws+unix://`, `http+admin+unix://`), the
file-upload listeners (`https://`, `http+insecure://`) and `http+pprof://` are
in the man page.

## Common directives

| Directive | Meaning |
|---|---|
| `hostname <name>` | Server name shown to clients |
| `title <text>` | Network name for clients not bound to a network *(editable live)* |
| `motd <path>` | MOTD file *(editable live)* |
| `tls <cert> <key>` | Certificate for `ircs`, `wss` and `https+admin` |
| `db sqlite3 <path>` / `db postgres "<dsn>"` | Where users, networks and channels live |
| `message-store db\|fs <dir>\|memory` | Where chat history lives (default: `db`) |
| `max-user-networks <n>` | Networks per user, `-1` for unlimited *(editable live)* |
| `max-unauth-conns-per-ip <n>` | Client connections one IP may hold open before logging in (default `10`, `0` for no limit) |
| `max-conn-rate-per-ip <n>` | Client connections one IP may open per minute (default `30`, `0` for no limit) |
| `audit-log-expiry <duration>` | How long to keep administrative audit entries (default `90d`) |
| `message-expiry <duration>` | Delete history older than this. Preview a policy under **History usage** before editing this directive. |
| `disable-inactive-user <duration>` | Disable users who haven't connected for this long |
| `accept-proxy-ip <cidr…>` | Trust `X-Forwarded-For`/PROXY from these proxies |
| `http-origin <pattern…>` | Web origins allowed to open WebSocket connections |
| `upstream-insecure allow\|admin-only\|deny` | Who may use plain-text upstream connections or skip TLS verification |
| `upstream-engine <path>` | Unix socket of a [`nubbe-engine`](engine) daemon to hold IRC connections across restarts |
| `upstream-flood <delay> <burst>` | Pace lines sent to each IRC server: `burst` at once, then one per `delay` (default `2s 10`, delay `0` turns it off) |
| `auth internal\|http <url>\|oauth2 <url>\|pam` | How passwords are checked. OAuth 2.0 requires HTTPS for discovery and introspection. |
| `log-level`, `log-format text\|json`, `log-file <path>` | Daemon logs. The rotation size limit is 8,796,093,022,207 MiB. |
| `plugin <name> [{ options }]` | Load a plugin (see [Plugins](plugins/)) |

Use a dedicated directory for `message-store fs`. New history is stored under
`.nubbe-history@v2/<account-id>/<network-id>/`. Renaming a network keeps its
history, and recreating an account or network starts with no history. Deleting
a user moves their history into a private `.nubbe-deleted@*` directory outside
automatic retention. Deleted network history stays under its old ID and
remains subject to retention.

### Upgrading filesystem history

Back up the database and history directory together before upgrading. At first
startup, Nubbe uses the current database names to move legacy histories into
the new layout and writes a migration marker. Case or escaped-name collisions,
unmatched directories and conflicting destinations are left in the legacy
layout with a startup warning. An interrupted migration resumes on restart.
Review warnings before moving any leftover data manually. Legacy directories
left behind are outside automatic retention.

Clients can page history by timestamp or by message ID (`msgid=` in IRCv3
`chathistory`). With `db`, history indexes the message IDs the IRC server sent, including
IDs from history stored before upgrading.
`fs` logs drop message tags, so its history lines get IDs that only the
history store knows: a client can page from those, but not from the ID of a
live message. They also replay [multiline messages](clients#multiline-messages)
as separate lines.

The per-IP limits count an IPv6 client by its /64. They apply to IRC and
WebSocket clients, not to Unix sockets. Behind a reverse proxy, set
`accept-proxy-ip` so that clients are told apart: otherwise they all share the
proxy's address and its limits.

### Filesystem uploads

Use a dedicated directory with `file-upload fs <dir>`. Anyone with a download
URL can use it until the file is deleted or expires.

| Directive | Effect |
|---|---|
| `file-upload-user-quota <bytes>` | Storage budget for each account |
| `file-upload-global-quota <bytes>` | Storage budget across the upload directory, including legacy files |
| `file-upload-expiry <days>d` | Expire uploads after this many days |

Set either quota to `0` for unlimited storage and expiry to `0d` to keep files
until deletion. These are the defaults. Uploads reserve quota before writing.
A request over its budget receives HTTP 507. Without Content-Length, a request
reserves the remaining allowance up to the per-upload cap. Retention uses file
modification time and runs at startup and once per minute.

```
file-upload fs /var/lib/nubbe/uploads
file-upload-user-quota 104857600
file-upload-global-quota 1073741824
file-upload-expiry 30d
```

For `file-upload http`, configure quotas and retention in the external service.

```
# allow 20 logins in progress and 60 new connections a minute per address
max-unauth-conns-per-ip 20
max-conn-rate-per-ip 60
```

`upstream-flood` keeps a client paste or a plugin burst from getting you
disconnected for *Excess Flood*. Each IRC connection has its own token bucket;
up to 512 lines wait in its queue without slowing your other networks, and
answers to the server's `PING` skip the queue. Servers that advertise
`soju.im/SAFERATE` aren't paced. The directive is reloaded on `SIGHUP` and
applies from each network's next connection.

```
# a private server that tolerates more
upstream-flood 500ms 20
```

Settings marked *editable live* can also be changed in the web admin or with
`/msg *nubbe server set`. Those overrides are stored in the database.

The [nubbed(1) man page](https://github.com/klppl/nubbe/blob/main/docs/man/nubbed.1.scd)
is the complete reference, including the less common directives `icon`,
`file-upload`, `http-ingress`, `accept-proxy-unix`, `upstream-user-ip`,
`enable-user-on-auth` and `client-cert-auth`.
