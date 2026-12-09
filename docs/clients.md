---
title: Connecting clients
nav_order: 3
---

# Connecting clients

Every client logs in with your **Nubbe username and password**. What you put in
the username decides which network the connection is for.

| Username | Meaning |
|---|---|
| `alex` | All networks at once, for clients that support `soju.im/bouncer-networks` |
| `alex/libera` | Only the network named `libera` |
| `alex/irc.libera.chat` | Only that server; Nubbe adds it as a network if it's new |
| `alex/libera@laptop` | Same, with a client name, so each device keeps its own read position |

Nubbe closes the connection after three failed SASL logins. SASL PLAIN
impersonation requires an enabled administrator account.

## Recommended clients

These understand Nubbe's extensions: one connection for all networks, history
on scroll-back, and network management inside the client.

| Client | Platform | History | All networks in one connection | Push notifications |
|---|---|---|---|---|
| [goguma](https://codeberg.org/emersion/goguma) | Android, iOS | ✓ | ✓ | ✓ |
| [gamja](https://codeberg.org/emersion/gamja) | Web | ✓ | ✓ | |
| [senpai](https://sr.ht/~delthas/senpai/) | Terminal | ✓ | ✓ | |
| [Halloy](https://halloy.chat) | Desktop | ✓ | ✓ | |

Any other IRC client works too (WeeChat, irssi, HexChat, mIRC, Textual…).
Set up one server entry per network with `alex/<network>` as the username.

## Multiline messages

When the IRC server supports IRCv3 `draft/multiline` (Ergo, for example),
Nubbe offers it to clients with the server's limits, and passes multiline
messages both ways. Clients without it get the lines one by one, without blank
lines. If the server doesn't support it, a client's multiline message is sent
as separate lines.

History keeps a multiline message as one line per row and replays it as a
multiline message. Two limits:

- `CHATHISTORY` limits count lines: a multiline message cut by the limit
  comes back as separate lines.
- `message-store fs` (ZNC logs) keeps no tags, so its history has separate
  lines and no blank lines.

## Bots

Nubbe passes IRCv3 bot mode through: the server's `BOT` mode letter, the
`bot` message tag, the `B` WHO flag and the WHOIS "is a bot" line (only to the
client that asked). BouncerServ (`*nubbe`) is marked as a bot too: its
messages carry the `bot` tag for clients with `message-tags`.

## Channel renames

When the IRC server renames a channel (IRCv3 `draft/channel-rename`, for
example Ergo's `/RENAME`), Nubbe keeps the channel under its new name: the
saved channel (with its detach settings) and its history move along. Clients
with `draft/channel-rename` see the rename; other clients see you leave the
old name and join the new one. A client with the capability can rename a
channel itself with `/quote RENAME #old #new [reason]` when the server lets
it. A detached channel stays detached and quiet.

With `message-store fs`, if the new name already has logs for some day, the
old name's file for that day stays where it was.

## ZNC playback

Clients made for ZNC's playback module (Textual, WeeChat's `zncplayback.py`,
AdiIRC) work unchanged. With the `znc.in/playback` capability a client gets no
automatic backlog on connect and asks for it instead:

| `/msg *playback …` | Does |
|---|---|
| `PLAY <buffers> [from] [to]` | Replay messages between two Unix timestamps (seconds, decimals allowed; `0` or none means no limit). `<buffers>` is a comma-separated list of names with `*` and `?` wildcards, e.g. `*` or `#*`. |
| `LIST` | Buffers and the time of their latest message |
| `CLEAR <buffers>` | Accepted and ignored: history is shared by all clients and kept |

Playback needs a `db` or `fs` message store and a connection for one network
(`alex/libera`). It replays messages and notices, up to 4000 per buffer, and
skips detached channels.

## Server address: TLS or plain

Clients assume TLS on port 6697 when you type just a host. If Nubbe listens
for plain IRC (for example `irc+insecure://` on port 6667 over Tailscale or a
LAN), say so in the address, or the client gets "connection refused":

| Nubbe listens on | Type in the client |
|---|---|
| `ircs://` (TLS, 6697) | `nubbe.example.org` |
| `irc+insecure://` (plain, 6667) | `irc+insecure://100.64.0.1:6667` |

goguma reads these addresses as written. Clients with separate fields use
port 6667 and turn TLS off. Only use plain IRC on a network that already
encrypts traffic, such as Tailscale or WireGuard.

## Multiple devices

Connect as many clients as you like. They all see the same channels. Add
`@devicename` to the username (`alex/libera@phone`) so each device remembers
what it has already read.

## Managing networks from the client

If your client has no network manager, use chat commands:

```
/msg *nubbe network create -addr irc.libera.chat -name libera
/msg *nubbe network status
/msg *nubbe sasl set-plain -network libera myaccount mypassword
/msg *nubbe sasl set-scram -network libera myaccount mypassword
```

See [Chat commands](commands), or use the [web admin](web-admin).

### App passwords

Create a separate app password for each device under **App passwords** in
the web admin, or with `app-password create <device-name>` in BouncerServ.
Use your usual bouncer username with the generated password in IRC PASS or
SASL PLAIN. The account session inventory shows the app password's device
name. Revoking the password disconnects the sessions using it.
