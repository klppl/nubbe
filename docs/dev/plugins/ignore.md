---
title: "ignore reference"
parent: "Plugin API"
grand_parent: Development
---

# ignore

Bouncer-side ignore list, ported from stugan's `ignore.lua`. IRC has no
native ignore, so Nubbe drops messages from ignored senders as they arrive
from the upstream server, before the bouncer core handles them: they never
reach your clients, chat history, highlights or detached-channel relaying,
whether or not a client is attached.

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

| Key | Scope | Type | Description |
| --- | --- | --- | --- |
| `masks` | network | list | Masks ignored on this network. |
| `global-masks` | user | list | Masks ignored on every network. |

A mask is either a nickname (`troll`) or a `nick!user@host` glob
(`*!*@*.spam.example`, `troll!*@*`). `*` matches any sequence and `?` one
character. Partial forms are completed: `*@host` means `*!*@host` and
`nick!user` means `nick!user@*`.

Settings are edited on the web admin *Plugins* pages, with BouncerServ
(`plugin set ignore masks troll '*!*@*.spam.example'`), with
`nubbectl api plugin set <user> ignore masks=troll masks='*!*@*.spam.example' -network <id>`,
or with the commands below.

## Commands

All commands act on the current network (the network the client is bound
to), another network with `-network name`, or the user-wide list with
`-global`.

- `ignore list [-network name | -global]`: show the masks ignored on the
  network and on all networks.
- `ignore add <mask...> [-network name | -global]`: start ignoring masks.
  Masks already in the list (case-insensitively) are reported and skipped.
- `ignore del <mask...> [-network name | -global]`: stop ignoring masks.

```
/msg BouncerServ ignore add troll *!*@*.spam.example
/msg BouncerServ ignore add -global spambot!*@*
/msg BouncerServ ignore list
/msg BouncerServ ignore del troll
```

The commands write the same settings as the web UI, so both stay in sync.

## Web UI

On each network's plugin page (`ScopeNetwork`, per-network masks) and on the
user plugins page (`ScopeUser`, global masks), `ignore` exposes:

- **Ignored masks** panel: lists the masks active at that scope with a
  **Remove** row action.
- **Ignore** action: add one or more nicks or `nick!user@host` masks (one per
  line) to that scope's ignore list.

## Caveats

- **Case mapping.** Masks are compared with RFC 1459 case folding (ASCII
  letters, plus `[]\~` equal to `{}|^`) regardless of the network's
  `CASEMAPPING`. On networks using `ascii` case mapping, a mask can also match
  nicks that only differ in those four characters.
- **Own messages.** Messages from your current nick on the network are never
  dropped, even if a mask matches you.
- Messages already in chat history are not removed when you add a mask.
- Server-side ignore (e.g. `SILENCE` or `+g` caller-id modes) is not used:
  ignored users can still see you online and message you; the bouncer just
  discards what they send.
