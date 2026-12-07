---
title: watch
parent: Plugins
nav_order: 9
---

# watch

Keeps a "last seen" record for nicks you choose and tells you when they join, part, quit or change nick. The bouncer is always online, so it also covers the time you weren't.

## Turn it on

Admin: `/msg *nubbe server plugin load watch` or *Server → Plugins*. Then it's on for every user.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `nicks` | network |  | Watched nicks, one per line. |
| `notify` | network | `true` | Send a notice on join, part, kick, quit and nick changes. |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
watch add bob carol
watch list
watch del carol
seen bob                  bob was last seen 1h30m ago, talking in #go
```

## In the web admin

Network plugin page: watched nicks with last seen and **Remove**, and **Watch nick**.

## Good to know

Only watched nicks are tracked, and message texts are never stored.
