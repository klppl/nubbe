---
title: qauth
parent: Plugins
nav_order: 8
---

# qauth

Logs in to QuakeNet's Q on every connect using CHALLENGEAUTH (your password never crosses the network), sets +x, and only then joins channels, so your real host is never shown. A connection resumed by nubbe-engine after a restart is still logged in, so it is left alone.

## Turn it on

Admin: `/msg *nubbe server plugin load qauth` or *Server → Plugins*. Then it's on for every user.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `username` | network |  | Q account. |
| `password` | network |  | Q password (never shown). |
| `method` | network | `challenge` | `challenge`, or `plain` if a network blocks it. |
| `hide-host` | network | `true` | Set +x and wait for the hidden host before joining. The previous key `hidehost` remains an alias. |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
qauth set <username> <password>
qauth status
qauth auth                log in now
qauth clear
```

## In the web admin

Network plugin page: login status and **Log in now**.
