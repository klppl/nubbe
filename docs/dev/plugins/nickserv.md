---
title: "nickserv reference"
parent: "Plugin API"
grand_parent: Development
---

# nickserv: identify to NickServ and keep your nick

**Prefer SASL.** If the network supports SASL, configure it on the network
instead (BouncerServ `sasl set-plain`, or the web UI): it authenticates
during registration, before anything else. `nickserv` is the fallback for
networks without SASL.

On every (re)connect, `nickserv` holds channel joins, sends
`IDENTIFY <account> <password>` to the services bot and releases the joins when
services confirm (`900 RPL_LOGGEDIN`, or a notice such as "You are now
identified") or after 10 seconds. If the bouncer had to register on a fallback
nick (e.g. `nick_`) because your nick was taken, it ghosts the holder and
switches back. With `keep-nick`, it reclaims your nick as soon as the holder
quits or changes nick, like ZNC's keepnick module.

```scfg
plugin nickserv
```

## Settings (per network)

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `password` | secret | | NickServ password. Nothing is sent without it (keepnick still works). |
| `account` | text | desired nick | Account name for `IDENTIFY <account> <password>`. |
| `service` | text | `NickServ` | Nick of the services bot. |
| `ghost` | bool | `true` | On connect, if you're not on your desired nick, send `GHOST <nick> <password>`, then `NICK <nick>` once services confirm (or after 2 seconds). |
| `keep-nick` | bool | `true` | Send `NICK <nick>` when the holder of your desired nick quits or changes nick (rate-limited to once per 5 seconds). The previous key `keepnick` remains an alias. |
| `nick` | text | learned | Your desired nick (see below). |

### Desired nick

The plugin can't see the nick the bouncer registers with (hooks only run once
the connection is registered), so it uses the `nick` setting if set, else a
nick it learns: the nick of the first connection it sees on the network,
updated whenever one of your clients changes nick with `/nick`. If your very
first connection landed on a fallback nick, set `nick` explicitly.

## Commands

From BouncerServ, on a connection bound to the network (or with
`-network <name>`):

- `nickserv set <password>`: save the password.
- `nickserv status`: settings (the password only as "set") and the state.
- `nickserv identify`: identify now.
- `nickserv clear`: forget the password.

## Web UI

On each network's plugin page (`ScopeNetwork`), `nickserv` exposes:

- **Status** panel: shows the account, desired nick, current nick,
  identification state, and last result (with timestamp). The password is never
  shown.
- **Identify now** action: immediately sends `IDENTIFY` to the configured
  services bot on the connected network.
- **Regain nick** action: switches back to your desired nick (sending `GHOST`
  first when `ghost` is enabled and a password is set).

## Caveats

- The bouncer core already tries to regain your nick: with MONITOR when the
  server supports it, otherwise periodically. `keep-nick` adds an immediate
  attempt when the holder's QUIT or NICK is visible (you share a channel).
- `GHOST` works with Atheme and Anope. Networks using other services may need
  `ghost` turned off.
- Success and failure are recognised from common Atheme/Anope wording; on
  other services the joins are released by the timeout.
- `IDENTIFY` and `GHOST` messages echoed back by the server (echo-message)
  are dropped so the password never reaches clients or history.
