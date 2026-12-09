---
title: ignore
parent: Plugins
nav_order: 6
---

# ignore

A bouncer-side ignore list with timed ignores, channel-scoped ignores, and optional server-side `SILENCE` sync. Messages, notices, CTCPs, invites and `TAGMSG` events (typing indicators, reactions) from ignored people are dropped before they reach your clients, history or notifications, even while you're offline.

## Turn it on

Admin: `/msg *nubbe server plugin load ignore` or *Server → Plugins*. Then it's on for every user.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `masks` | network |  | Permanent masks ignored on this network. |
| `global-masks` | user |  | Permanent masks ignored on every network. |
| `use-silence` | network | `false` | Sync non-channel-scoped masks to the server with `SILENCE` when the server advertises `SILENCE` in `005` (`ISUPPORT`). |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
ignore add troll *!*@*.spam.example
ignore add troll 24h
ignore add -channel #general noisy 7d
ignore add -global spambot!*@*
ignore list [-channel #general]
ignore del troll
ignore del -channel #general noisy
```

Durations accept Go units (`s`, `m`, `h`) as well as days (`d`) and weeks (`w`), such as `30m`, `24h`, `7d`, or `1w`.

## In the web admin

Plugins page, per network (network masks) and for all networks (global masks):

- **Ignored masks**: active permanent, channel-scoped, and timed masks (with channel and expiry columns), each with a **Remove** button.
- **Ignore**: add nicks or masks, one per line, with optional **Channel** and **Duration** fields.
- The `masks` and `global-masks` settings hold the permanent non-channel lists, one mask per line.

## Good to know

- A mask is a nick (`troll`) or a `nick!user@host` pattern with `*` and `?`.
- Channel-scoped ignores only drop messages and invites for that channel; private messages and other channels are unaffected.
- When `use-silence` is enabled and the server advertises `SILENCE=<N>` in `005`, Nubbe sends `SILENCE +mask` / `SILENCE -mask` for non-channel-scoped masks up to the server's limit and automatically clears expired timed masks.
- Joins, parts and nick changes are kept, so member lists stay right.
