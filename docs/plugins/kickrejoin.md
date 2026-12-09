---
title: kickrejoin
parent: Plugins
nav_order: 13
---

# kickrejoin

Automatically rejoins a channel after you are kicked, waiting a configurable delay and stopping after a configurable number of consecutive kicks.

This plugin is **opt-in**: after an admin loads it, enable it for your account or on specific networks.

## Turn it on

Admin: `/msg *nubbe server plugin load kickrejoin` or *Server → Plugins*.

Then enable it where you want it:

```
/msg *nubbe plugin kickrejoin on -network libera
```

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `delay` | network | `5` | Seconds to wait after a kick before sending `JOIN` (`1`–`300`). |
| `max-attempts` | network | `3` | Maximum consecutive rejoin attempts for the same channel before giving up (`1`–`20`). |
| `channels` | network |  | Optional channel filter, one per line (`*` and `?` wildcards; empty means all channels on this network). |

## In the web admin

Network *Plugins → kickrejoin*:

- **Rejoin status**: shows channels with pending, blocked, or exhausted rejoin attempts.

## Good to know

- The attempt counter resets as soon as you successfully join the channel again.
- If the server rejects a rejoin because you are banned (`474`), the channel is invite-only (`473`), full (`471`), or requires a key (`475`), any pending rejoin timer for that channel is cancelled.
- After exceeding `max-attempts`, `BouncerServ` sends a notice and stops retrying.
