---
title: "autoreply reference"
parent: "Plugin API"
grand_parent: Development
---

# `autoreply` plugin

Sends a one-time `NOTICE` auto-reply to incoming private `PRIVMSG` messages
while you are detached (or always, if configured). Nubbe already manages IRC
`AWAY` status automatically when no clients are connected; this plugin handles
only the auto-reply response.

## Server configuration

Enable the plugin in `nubbed.conf`:

```scfg
plugin autoreply
```

No server-wide config options are required.

## Settings

| Key | Scope | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `message` | `network` | `text` | *(empty)* | Per-network auto-reply `NOTICE` text. Overrides `default-message`. |
| `default-message` | `user` | `text` | *(empty)* | Fallback auto-reply `NOTICE` used on networks where `message` is empty. Leaving both empty disables auto-replies. |
| `only-detached` | `user` | `bool` | `true` | Only send auto-replies while no client is connected to that network (`ClientCount(user, network) == 0`). |

Example via `BouncerServ`:

```text
plugin set autoreply default-message "I'm away; I'll read your message when I'm back."
plugin set autoreply -network libera message "Away from Libera right now."
```

## Web UI

On each network's plugin page (`ScopeNetwork`), `autoreply` exposes:

- **Replied this away period** panel: lists the nicks that have already received
  an auto-reply during the current away period and the UTC time each reply was
  sent.
- **Reset** action: clears the replied list for the network so those senders
  will receive an auto-reply again on their next private message.

## Behaviour and caveats

- **Loop prevention**: replies are always sent as `NOTICE` (never `PRIVMSG`),
  and incoming `NOTICE` messages never trigger an auto-reply.
- **Once per sender per away period**: each sender nick (case-insensitive) gets
  at most one auto-reply until a downstream client connects to that network,
  which resets the "already replied" set for that network.
- **Ignored traffic**: channel messages, CTCP messages, own nick (self-echo),
  server prefixes, `*`-prefixed bouncer pseudo-nicks, and common IRC service
  nicks (`NickServ`, `ChanServ`, `MemoServ`, `HostServ`, `OperServ`, `BotServ`,
  `Global`, `Q`, `X`, `S`, `BouncerServ`, etc.) are ignored.
- **Rate limiting**: auto-replies are rate-limited globally per network (5
  replies per minute) to avoid upstream flood kicks during PM bursts.
- **Per-network override**: because plugin setting keys must be unique across
  scopes, the user-wide fallback is named `default-message` while the
  per-network override is named `message`. To disable auto-reply on a single
  network when `default-message` is set, disable the plugin for that network
  (`plugin disable autoreply -network <name>`).
