---
title: "flooddetach reference"
parent: "Plugin API"
grand_parent: Development
---

# flooddetach

Opt-in channel flood protection plugin (`plugins/flooddetach/flooddetach.go`).

## Enabling

```scfg
plugin flooddetach
```

Implements `plugin.OptIn` (`true`). No server-wide options.

## How it works

- `OnUpstreamMessage` tracks incoming non-self `PRIVMSG`, `NOTICE`, and
  `TAGMSG` timestamps per `(user, network, foldedChannel)` in a sliding window
  of `window` seconds.
- When count reaches `lines` (and the channel does not match `exclude`), the
  channel is marked flood-paused for `duration` seconds, a resume timer is
  armed, and one `BouncerServ` `NOTICE` is sent to downstreams.
- `OnDownstreamSend` returns `plugin.Drop` for live `PRIVMSG`, `NOTICE`, and
  `TAGMSG` targeted at a paused channel (ignoring messages carrying a `batch`
  tag and `BouncerServ` notices), incrementing the suppressed count. The
  bouncer remains joined upstream so channel state stays intact.
- When the timer expires, if recent traffic in the last `window` still meets
  `lines`, the pause extends by `duration`; otherwise the channel resumes and
  `BouncerServ` reports the suppressed message count.

## Settings, commands and UI

- **Settings (`ScopeNetwork`)**: `lines` (default `20`), `window` (default `5`),
  `duration` (default `60`), `exclude` (`list`).
- **Commands**: `flooddetach list [-network name]`,
  `flooddetach reattach <#channel|all> [-network name]`.
- **Web UI (`ScopeNetwork`)**: **Flood-paused channels** panel (`paused`) with
  per-row `reattach`, plus `reattach` action.
