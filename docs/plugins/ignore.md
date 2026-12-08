---
title: ignore
parent: Plugins
nav_order: 6
---

# ignore

A bouncer-side ignore list. Messages, notices, CTCPs, invites and `TAGMSG` events (typing indicators, reactions) from ignored people are dropped before they reach your clients, history or notifications, even while you're offline.

## Turn it on

Admin: `/msg *nubbe server plugin load ignore` or *Server → Plugins*. Then it's on for every user.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `masks` | network |  | Ignored on this network. |
| `global-masks` | user |  | Ignored on every network. |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
ignore add troll *!*@*.spam.example
ignore add -global spambot!*@*
ignore list
ignore del troll
```

## In the web admin

Plugins page, per network (network masks) and for all networks (global masks):

- **Ignored masks**: the masks in force, each with a **Remove** button.
- **Ignore**: add nicks or masks, one per line.
- The `masks` and `global-masks` settings hold the same lists, one mask per line.

## Good to know

- A mask is a nick (`troll`) or a `nick!user@host` pattern with `*` and `?`.
- Joins, parts and nick changes are kept, so member lists stay right.
