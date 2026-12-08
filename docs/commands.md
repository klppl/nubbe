---
title: Chat commands
nav_order: 5
---

# Chat commands
{: .no_toc }

Control Nubbe from any IRC client by messaging **`*nubbe`**. It also answers to
`BouncerServ` and, for ZNC habits, `*status`.

```
/msg *nubbe help
```

1. TOC
{:toc}

---

## Tips

- **Shorten anything:** `net st` is `network status`.
- **Typos get a hint:** `plugn` → *did you mean "plugin"?*
- **The current network is used by default.** Add `-network <name>` to act on
  another one.
- **Quote values with spaces:** `plugin fish set mark "[enc] "`.
- `help <topic>` lists a topic's commands; `help <command>` shows its options.

## Plugins

Everything about a plugin starts with its name. The word `plugin` is
optional: `fish on` is `plugin fish on`.

| Command | Does |
|---|---|
| `plugins` | List plugins and whether they're on for you |
| `fish` | Show one plugin: state, settings, data, actions and commands |
| `plugin fish on` / `off` / `default` | Turn it on or off (all networks, or `-network`) |
| `plugin fish set <key> <value>` | Change a setting |
| `qauth username alx` | Short form: the plugin name, then the setting and its value |
| `help qauth auth` | Usage of one of the plugin's own commands (`qauth` alone lists them) |
| `plugin fish reset <key>` | Back to the default |
| `plugin fish run <action> key=value…` | Run an action, for example `set-key` |
| `plugin watch seen bob` | Run one of the plugin's own commands |

See [Plugins](plugins/) for what each plugin offers.

## Networks

| Command | Does |
|---|---|
| `network status` | List your networks and their connection state |
| `network create -addr <host> [-name <name>]` | Add a network |
| `network update [name] -nick <nick> …` | Change a network (including `-auto-away`, `-away-message`, `-away-delay`, `-away-nick`, `-buffextras`). With filesystem history, renaming fails if the destination already has history. |
| `network delete [name]` | Remove a network |
| `network quote [name] <line>` | Send a raw IRC line |
| `network perform list\|add\|remove\|move\|clear` | View (redacted) and edit ordered post-auth perform commands (`%nick%`, `%username%`, `%realname%`, `%network%`) |
| `sasl set-plain <account> <password>` | Log in with SASL on connect |
| `sasl status` / `sasl reset` | Show or remove SASL login |
| `certfp generate` / `certfp fingerprint` | Client certificate for SASL EXTERNAL |

## Channels

| Command | Does |
|---|---|
| `channel status` | Saved channels on this network |
| `channel update <#chan> -detached true` | Detach: stay in the channel, hide it from clients |
| `channel update <#chan> -relay-detached highlight` | Get a notice when highlighted in a detached channel |
| `channel delete <#chan>` | Leave and forget a channel |

## Your account

| Command | Does |
|---|---|
| `user update -password <new>` | Change your password |
| `user update -nick <nick> -realname <name>` | Defaults for new networks |
| `user update -away-message <msg> -away-delay <dur> -away-nick <nick>` | Auto-away reason, detach delay (e.g. `2m`) and optional away nick (`%nick%_away`) |
| `user update -buffextras true\|false` | Replay missed joins/parts/quits/kicks/topics/modes/nicks as `*buffextras` notices for clients without `draft/event-playback` |
| `device-certificate status` | Certificates that log you in without a password |

## Server *(admins)*

| Command | Does |
|---|---|
| `server status` | Users, connections, uptime |
| `server settings` | Title, MOTD and network limit, and where each comes from |
| `server set motd <text>` / `server reset motd` | Change a setting live / back to the config file |
| `server plugin list` | Built-in plugins, loaded or not |
| `server plugin load <name> [key=value…]` | Load a plugin for everyone, no restart |
| `server plugin unload <name>` | Unload it; users' settings are kept |
| `server plugin set <name> <key> <value>` | Change a plugin's server option |
| `server notice <text>` | Message every connected user |
| `user create -username <u> -password <p>` | Create a user |
| `user run <user> <command>` | Run a command as another user |
| `server debug on [user [network]]` | Debug logging (logs sensitive data). Deleting a network clears its network-specific debug target. |

The full list with every flag is in the
[nubbed(1) man page](https://github.com/klppl/nubbe/blob/main/docs/man/nubbed.1.scd).
