---
title: flooddetach
parent: Plugins
nav_order: 12
---

# flooddetach

Temporarily pauses forwarding messages from a flooding channel to your connected IRC clients while keeping the bouncer joined upstream. Useful for protecting mobile and desktop clients from flood disconnects without parting the channel or losing ops.

This plugin is **opt-in**: after an admin loads it, enable it on the networks where you want protection.

## Turn it on

Admin: `/msg *nubbe server plugin load flooddetach` or *Server → Plugins*.

Then enable it for your account or a network:

```
/msg *nubbe plugin flooddetach on -network libera
```

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `lines` | network | `20` | Channel messages within `window` seconds that trigger flood protection (`5`–`500`). |
| `window` | network | `5` | Sliding window length in seconds (`1`–`60`). |
| `duration` | network | `60` | Seconds to pause forwarding (`5`–`3600`; extends automatically if the channel is still flooding). |
| `exclude` | network |  | Channels exempt from flood protection, one per line (`*` and `?` wildcards). |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
flooddetach list [-network name]
flooddetach reattach <#channel|all> [-network name]
```

## In the web admin

Network *Plugins → flooddetach*:

- **Flood-paused channels**: paused channels, suppressed message counts, and resume times, each with a **Reattach** button.
- **Reattach channel**: resume a channel (or `all`) immediately.

## Good to know

- When a channel triggers flood protection, `BouncerServ` sends one notice; when forwarding resumes, `BouncerServ` sends a notice with how many messages were suppressed.
- Joins, parts, quits, modes, private messages, `BouncerServ` notices, and explicit `CHATHISTORY` batches are not suppressed.
