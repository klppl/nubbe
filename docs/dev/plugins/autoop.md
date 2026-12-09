---
title: "autoop reference"
parent: "Plugin API"
grand_parent: Development
---

# autoop

Challenge-free auto-op (`+o`) and auto-voice (`+v`) plugin that requires
concrete `nick!user@host` masks (`plugins/autoop/autoop.go`).

## Enabling

```scfg
plugin autoop
```

No server-wide options. Rules are stored per network in `Host.Store()` under
key `rules` as JSON (`[]rule{Mask, Channels, Mode}`).

## Anti-spoofing rules

- Rules must contain exactly one `!` and one `@` with non-empty `nick`, `user`,
  and `host` parts.
- The `host` component must include at least two alphanumeric characters (bare
  nicks and wildcard-only hosts like `*!*@*` or `*!*@*.*` are rejected).
- On incoming `JOIN`, the prefix must carry non-empty `User` and `Host`, and
  the bouncer's own nick must currently hold channel operator status (`@`, `&`,
  or `~`), tracked from `353` (`RPL_NAMREPLY`) and `MODE` events and cleared on
  own `PART`, `KICK`, or `OnUpstreamDisconnected`.

## Settings, commands and UI

- **Settings (`ScopeNetwork`)**: `delay` (`number`, default `0`, range `0`–`60`
  seconds).
- **Commands**: `autoop list [-network name]`, `autoop add <mask> <channels> [op|voice] [-network name]`,
  `autoop del <mask> [-network name]`.
- **Web UI (`ScopeNetwork`)**: **Auto-op and auto-voice rules** panel (`rules`)
  with per-row `remove-rule`, plus `add-rule` and `remove-rule` actions.
