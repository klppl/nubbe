---
title: Plugins
nav_order: 6
has_children: true
permalink: /plugins/
---

# Plugins

Plugins add features inside the bouncer, so they work with every client,
including phones, and keep working while you're offline.

## How they work

1. **An admin loads a plugin** for the server: *Server → Plugins → Load* in the
   web admin, `/msg *nubbe server plugin load <name>`, or a `plugin <name>` block
   in the config file. No restart needed.
2. **Each user turns it on or off** and fills in their own settings, for all
   networks or per network: *Plugins* in the web admin, or `/msg *nubbe <name>`.
   Most plugins are on once loaded; *opt-in* ones stay off until a user enables them.

Users' settings are kept if a plugin is unloaded and come back when it's loaded
again.

## Bundled plugins

| Plugin | What it does | Like ZNC's |
|---|---|---|
| [autoop](autoop) | Auto-op (`+o`) and auto-voice (`+v`) for trusted `nick!user@host` masks | `autoop`, `autovoice` |
| [autoreply](autoreply) | Replies once to private messages while you're away | `autoreply` |
| [clientnotify](clientnotify) | Tells you when someone logs in from a new IP | `clientnotify` |
| [fail2ban](fail2ban) | Blocks IPs after repeated failed logins | `fail2ban` |
| [fish](fish) | FiSH (Blowfish) encrypted chats, for every client | `crypt` |
| [flooddetach](flooddetach) | Pauses forwarding flooding channels to clients until traffic calms down *(opt-in)* | `flooddetach` |
| [highlight](highlight) | Personal highlight rules (keywords, regex, channels) and persistent highlight inbox | |
| [ignore](ignore) | Drops messages from ignored people before they reach you (timed, per-channel, `SILENCE`) | |
| [kickrejoin](kickrejoin) | Rejoins channels automatically after a kick with delay and max attempts *(opt-in)* | `kickrejoin` |
| [nickserv](nickserv) | Identifies to NickServ and keeps your nick | `nickserv`, `keepnick` |
| [qauth](qauth) | Logs in to QuakeNet's Q and hides your host | `q` |
| [watch](watch) | "Last seen" and join/quit alerts for chosen nicks | `watch`, `seen` |
| [webhook](webhook) | Push notifications to ntfy, Discord, Slack or any URL (routing, headers, quiet hours) | `push` |

## Quick reference

```
/msg *nubbe plugins                       list plugins
/msg *nubbe fish                          everything about one plugin
/msg *nubbe plugin fish on|off|default    turn it on or off
/msg *nubbe plugin fish set <key> <value> change a setting
/msg *nubbe qauth username alx            short form: plugin name, setting, value
/msg *nubbe plugin fish run <action> …    run an action
```

Writing your own plugin? See the
[Plugin API](../dev/plugin-api).
