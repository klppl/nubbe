---
title: Web admin
nav_order: 4
---

# Web admin

A built-in, server-rendered admin site. No JavaScript build and no external
assets. Admins manage everything; other users manage their own account.

## Turn it on

Add a listener to the config and restart `nubbed`. Listeners are only read at
startup: `SIGHUP` does not add or remove them.

```
# loopback only: reach it through an SSH tunnel or a local proxy
listen http+admin://127.0.0.1:8080
# HTTPS with the certificate from the tls directive
listen https+admin://:8443
# behind a TLS proxy on another host, such as Cloudflare Tunnel
listen http+admin+insecure://:8080
```

Sign in with your Nubbe username and password. Changing the password,
disabling the account, or deleting it ends all of its web sessions. Login
attempts are limited to 10 per IP address and per username in five minutes.
The web admin processes up to four authentication requests at once and
accepts usernames of up to 256 bytes.

## What's in it

| Page | What you can do |
|---|---|
| **Dashboard** | Version, uptime and live connection state of every network; for [`nubbe-engine`](engine) connections, whether they were resumed and with how many replayed lines or a gap |
| **My networks** | Add networks from a list of popular ones or by server, port and encryption; edit, delete and reconnect; auto-away and `*buffextras` overrides; ordered perform commands; SASL (PLAIN, SCRAM-SHA-256/512), client certificates |
| **Channels** | Per network: joined or detached, topic, members; add, edit, detach |
| **Plugins** | Turn plugins on or off, change settings, see their data and run actions |
| **Account** | Nick, real name, auto-away message/delay/nick, `*buffextras` event replay, password and login certificates |
| **Users** *(admin)* | Create, edit, disable and delete users |
| **Logs** *(admin)* | Recent daemon logs, filtered by level |
| **Server** *(admin)* | Title, MOTD and network limit; [`nubbe-engine`](engine) status and sessions; load and unload plugins; traffic; broadcast |

Changes take effect right away and are stored in the database.

- **Server settings** (title, MOTD, network limit) changed here override the
  config file; each shows where its value comes from and can be reset to the
  file value.
- **Plugins** work the other way round: a plugin loaded by a `plugin`
  directive in the config file wins over one loaded here, and is read-only in
  the web admin. Edit the config file and reload with `SIGHUP` to change it.

## Security

- The network form shows whether an upstream password or connect commands are
  set, and lists saved perform commands with credentials redacted so you can
  add, reorder, remove or clear entries without exposing secrets. Leave the
  password and replacement textarea blank to keep saved values. Raw commands can
  contain credentials.
- **Advanced → SOCKS5 proxy** connects a network through a proxy such as Tor
  (`socks5://127.0.0.1:9050`); the proxy also looks up the server's name. A
  saved proxy password is shown as `xxxxx`: leave it to keep it. Networks
  with a proxy get a **proxy** badge.
- CSRF tokens, strict cookies, a strict Content Security Policy and login rate
  limiting are always on.
- `+insecure` listeners still mark cookies `Secure`, so browsers must reach them
  over HTTPS.

{: .tip }
Everything here is also available from your IRC client with
[`/msg *nubbe`](commands) and from scripts with [`nubbectl api`](nubbectl).

## Account sessions

Open **Sessions** from the user edit page to view active IRC clients and
browser sessions with IP addresses and connection times. Revoke a single
session or all sessions on the account. Users can manage their own sessions
and administrators can manage any account. Changing the password in web
admin ends existing browser and IRC sessions for the account.

## Uploads

Open **Uploads** from the user edit page to view and delete that account's
filesystem uploads. Administrators can manage any account and see total
storage usage in **Server → Uploads**. Deleting a file invalidates its
public download URL.

### History usage

Open **Server operations → History usage** for the server totals, or
**History usage** on an account to see its networks. Enter a proposed policy
such as `30d` to preview how many messages and bytes it would remove.

### Administrative audit log

Administrators can open **Server operations → Audit log** to see who changed
accounts, credentials, networks, plugins or server settings, and when. The log
records the type and target of a change and omits passwords and secret values.

### Two-factor authentication

Open your account and select **Two-factor authentication**. Enter your
current password, import the `otpauth:` URI or enter the key manually, and
confirm with a six-digit code. Save the recovery codes shown after setup.
Each recovery code works once. Setup signs your browser sessions out.
Subsequent web sign-ins require your account password and an authenticator
or recovery code.

An administrator can reset an account's two-factor setup from this page.
A Unix operator can reset it with `nubbectl api user reset-totp <name>`.
Resetting removes the enrolled authenticator and recovery codes and revokes
that account's browser sessions.

### App passwords

Open **App passwords** on your account to create, list or revoke named IRC
credentials. The page shows the credential once when you create it. The
session inventory includes the device name for sessions authenticated with
an app password. Sign in to the web admin with your account password.

### Import or export an account configuration

Open **Import or export** on the account to download the configuration as
JSON. Paste a configuration into the import form and preview it before
applying it. An import adds networks and their channels and plugin settings
to the account. Resolve conflicts before applying.

The **Include credentials and sensitive settings** checkbox includes
network credentials, perform commands, and secret or unclassified plugin
settings. Use **Allow credentials and sensitive settings** to load such a
document. Protect it like a password.
