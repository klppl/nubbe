---
title: "clientnotify reference"
parent: "Plugin API"
grand_parent: Development
---

# `clientnotify` plugin

Modeled after ZNC's `clientnotify` module, this plugin tracks recently seen
client IP addresses per user and sends a `BouncerServ` `NOTICE` to the user's
other connected clients when another client connects from a new IP (or on every
connect/disconnect if configured).

## Server configuration

Enable the plugin in `nubbed.conf`:

```scfg
plugin clientnotify
```

No server-wide config options are required.

## User settings

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `new-ip-only` | `bool` | `true` | Only notify when a client connects from an IP not in the last 50 known IPs. |
| `notify-disconnect` | `bool` | `false` | Also notify remaining connected clients when a client disconnects. |

## BouncerServ commands

- `clientnotify list`: lists up to the 50 most recently seen client IP
  addresses for your account along with their last-seen UTC timestamps.
- `clientnotify clear`: clears your stored known client IP list.

## Web UI

On the user plugins page (`ScopeUser`), `clientnotify` exposes:

- **Known client IPs** panel: lists up to the 50 most recently seen client IP
  addresses and their last-seen UTC timestamps, with a **Forget** row action to
  remove a single IP.
- **Forget all** action (destructive, with confirmation): clears the entire
  known client IP list.

## Behaviour and caveats

- **Known IP persistence**: the 50 most recently seen IPs (with last-seen
  timestamps) are persisted per user in `Host.Store()` (`PluginData`). IPv4-mapped
  IPv6 addresses (such as `::ffff:203.0.113.10`) are normalized to canonical IPv4
  before comparison.
- **Notification format**: sends `NOTICE` from `BouncerServ` with text
  `client connected from <ip> (network <name>)` (or without `(network ...)` for
  unbound clients), and `client disconnected from <ip> ...` when
  `notify-disconnect` is enabled.
- **Target clients**: when only one client is connected, no connect notice is
  sent. When clients are attached to different networks (or unbound), only the
  other networks/unbound clients receive the notice. Because `Host.SendToDownstreams`
  broadcasts to all clients bound to a network without per-client exclusion, if
  two clients are attached to the *same* network, the newly connected client on
  that network also receives the notice alongside the existing client(s).
