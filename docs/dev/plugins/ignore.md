---
title: "ignore reference"
parent: "Plugin API"
grand_parent: Development
---

# ignore

Bouncer-side ignore list supporting permanent masks, timed ignores,
channel-scoped ignores, and optional server-side `SILENCE` sync
(`plugins/ignore/ignore.go`, `plugins/ignore/rules_silence.go`).

Dropped: `PRIVMSG`, `NOTICE`, CTCP requests and replies (including `ACTION`),
`INVITE` and `TAGMSG` (typing indicators, reactions) from a matching sender.
Everything else (joins, parts, nick changes, modes) is kept, so channel member
lists stay correct. Messages from servers (no `nick!user@host` prefix) and your
own messages (echo-message) are never dropped.

## Enabling

```scfg
plugin ignore
```

The plugin has no server-wide options. Once loaded it is enabled for every
user; users can disable it for all their networks or one network (web UI,
`plugin disable ignore [-network name]`).

## Settings

| Key | Scope | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `masks` | network | list | | Permanent masks ignored on this network. |
| `global-masks` | user | list | | Permanent masks ignored on every network. |
| `use-silence` | network | bool | `false` | Sync non-channel-scoped masks to the upstream server using `SILENCE` when advertised in `005` (`RPL_ISUPPORT`). |

A mask is either a nickname (`troll`) or a `nick!user@host` glob
(`*!*@*.spam.example`, `troll!*@*`). `*` matches any sequence and `?` one
character. Partial forms are completed: `*@host` means `*!*@host` and
`nick!user` means `nick!user@*`.

Timed and channel-scoped rules are stored as JSON in `Host.Store()` under key
`rules` (per network or `""` for global). Expired rules stop matching
immediately against `now` and are pruned periodically in the background
(clearing any synced `SILENCE` entries as they expire).

## Commands

All commands act on the current network (the network the client is bound
to), another network with `-network name`, or the user-wide list with
`-global`.

- `ignore list [-network name | -global] [-channel #chan]`: show permanent,
  channel-scoped, and active timed masks.
- `ignore add <mask...> [duration] [-network name | -global] [-channel #chan] [-duration 24h]`:
  start ignoring masks. A trailing duration argument (such as `24h`, `7d`,
  `1w`) or `-duration` sets automatic expiry; `-channel` restricts the ignore
  to one channel (including `INVITE` targeting that channel).
- `ignore del <mask...> [-network name | -global] [-channel #chan]`: stop
  ignoring masks (matching both permanent settings and timed/channel rules).

## Web UI

On each network's plugin page (`ScopeNetwork`, per-network masks) and on the
user plugins page (`ScopeUser`, global masks), `ignore` exposes:

- **Ignored masks** panel (`Mask`, `Channel`, `Expires`): lists active
  permanent and timed/channel-scoped rules with a **Remove** row action.
- **Ignore** action: add one or more masks with optional `channel` and
  `duration` fields.

## Server-side `SILENCE`

When `use-silence` is `true` on a network and the upstream server advertises
`SILENCE` (or `SILENCE=<max>`, default 15) in `005` (`RPL_ISUPPORT`), the
plugin tracks the server's limit and sends `SILENCE +nick!user@host` /
`SILENCE -nick!user@host` for non-channel-scoped masks (network, global, and
active non-channel timed rules). Channel-scoped ignores are excluded from
`SILENCE` because server-side `SILENCE` applies across all channels and PMs.

## Caveats

- **Case mapping.** Masks are compared with RFC 1459 case folding (ASCII
  letters, plus `[]\~` equal to `{}|^`) regardless of the network's
  `CASEMAPPING`.
- **Own messages.** Messages from your current nick on the network are never
  dropped, even if a mask matches you.
- Messages already in chat history are not removed when you add a mask.
