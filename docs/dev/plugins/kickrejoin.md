---
title: "kickrejoin reference"
parent: "Plugin API"
grand_parent: Development
---

# kickrejoin

Opt-in automatic rejoin-on-kick plugin (`plugins/kickrejoin/kickrejoin.go`).

## Enabling

```scfg
plugin kickrejoin
```

Implements `plugin.OptIn` (`true`). No server-wide options.

## How it works

- Watches upstream `KICK` targeting the user's own nick (tracked via
  `OnUpstreamConnected`, `NICK`, `ev.Nick`, and `Host.UpstreamNick`).
- Applies optional `channels` glob filter (`ScopeNetwork`).
- Increments consecutive attempts per `(user, network, foldedChannel)`. While
  `attempts <= max-attempts`, schedules a `JOIN <channel>` via
  `Host.SendToUpstream` after `delay` seconds. Once `attempts > max-attempts`,
  emits a `BouncerServ` `NOTICE` and stops retrying.
- Own `JOIN` resets the attempt counter; `471`/`473`/`474`/`475` and
  `OnUpstreamDisconnected` cancel pending timers.

## Settings and UI

- **Settings (`ScopeNetwork`)**: `delay` (default `5` s, `1`–`300`),
  `max-attempts` (default `3`, `1`–`20`), `channels` (`list`).
- **Web UI (`ScopeNetwork`)**: **Rejoin status** panel (`status`).
