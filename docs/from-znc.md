---
title: Coming from ZNC
nav_order: 10
---

# Coming from ZNC

Most ZNC ideas map one to one. The biggest difference: clients fetch history
themselves with IRCv3 `chathistory` instead of receiving a replayed buffer, so
nothing is lost or replayed twice across devices.

| ZNC | Nubbe |
|---|---|
| `/msg *status …` | `/msg *nubbe …` (`*status` works too) |
| `/msg *status loadmod --type=global x` | `server plugin load x`, or *Server → Plugins* |
| `/msg *x …` for each module | `plugin x …`, or just `x` |
| webadmin | [Web admin](web-admin) |
| Playback buffers, `clientbuffer` | Chat history and client names (`alex/libera@phone`) |
| `buffextras` | `user update -buffextras true` (or per-network override) for clients without `draft/event-playback` |
| `playback` module (`znc.in/playback`) | Built in: `/msg *playback PLAY * <timestamp>` ([details](clients#znc-playback)) |
| `/znc jump` | *Reconnect* button, or `nubbectl api network reconnect` |
| `detach` module | `channel update #chan -detached true` |
| `log` module | `message-store fs <dir>` (ZNC's log format) |
| `nickserv`, `keepnick` | [nickserv](plugins/nickserv) plugin (or SASL) |
| `perform` | `network perform` (ordered post-auth commands with `%nick%`) |
| `q` | [qauth](plugins/qauth) |
| `crypt` | [fish](plugins/fish) |
| `fail2ban` | [fail2ban](plugins/fail2ban) |
| `autoop`, `autovoice` | [autoop](plugins/autoop) (hostmask-verified `+o`/`+v`) |
| `kickrejoin` | [kickrejoin](plugins/kickrejoin) |
| `flooddetach` | [flooddetach](plugins/flooddetach) |
| `clientnotify` | [clientnotify](plugins/clientnotify) |
| `simple_away`, `awaynick`, `autoreply` | Configurable auto-away (`-away-message`, `-away-delay`, `-away-nick`) per user or network, plus [autoreply](plugins/autoreply) |
| Restarting ZNC drops every network | [`nubbe-engine`](engine) keeps them connected while Nubbe restarts |
| `cert` | `certfp generate` (SASL EXTERNAL) |
| `FloodRate`, `FloodBurst` | `upstream-flood <delay> <burst>` in the config file (server-wide) |
| `Proxy` / SOCKS (via a module) | `network update -proxy socks5://host:port` |

## Importing your ZNC config

`znc-import` copies users, networks and channels from a `znc.conf` into
Nubbe's database. Run it from a source checkout, with Nubbe stopped, pointing
at your Nubbe config:

```sh
git clone https://github.com/klppl/nubbe && cd nubbe
go run ./contrib/znc-import -config /etc/nubbe/config ~/.znc/configs/znc.conf
```

Add `-user <name>` or `-network <name>` (repeatable) to import only some of
them. Passwords can't be converted: set each user's password afterwards in the
web admin or with `nubbectl api user update <name> -password-prompt`.

Modules aren't imported. Load the matching [plugins](plugins/) and set them up
per user.
