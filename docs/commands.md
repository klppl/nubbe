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
| `network status` | List your networks and their connection state; with [`nubbe-engine`](engine), whether the last connect was resumed, how many buffered lines were replayed or saved messages recovered, and whether messages may have been missed |
| `network create -addr <host> [-name <name>]` | Add a network |
| `network update [name] -nick <nick> …` | Change a network (including `-auto-away`, `-away-message`, `-away-delay`, `-away-nick`, `-buffextras`). With filesystem history, renaming fails if the destination already has history. |
| `network update [name] -proxy socks5://127.0.0.1:9050` | Connect through a SOCKS5 proxy (`-proxy ""` connects directly again) |
| `network delete [name]` | Remove a network |
| `network quote [name] <line>` | Send a raw IRC line |
| `network perform list\|add\|remove\|move\|clear` | View (redacted) and edit ordered post-auth perform commands (`%nick%`, `%username%`, `%realname%`, `%network%`) |
| `sasl set-plain <account> <password>` | Log in with SASL on connect |
| `sasl set-scram [-sha512] <account> <password>` | Same with SCRAM-SHA-256 (or -512): the password is never sent. The server must offer it. |
| `sasl status` / `sasl reset` | Show or remove SASL login |
| `certfp generate` / `certfp fingerprint` | Client certificate for SASL EXTERNAL |
| `certfp stage` → `certfp activate` | Rotate it: stage a new certificate, register it (`/msg NickServ CERT ADD <SHA-512>`), then switch. `activate` again rolls back. |
| `certfp status` / `certfp discard` | Show the active and pending certificates / delete the pending one |

### SOCKS5 proxy and Tor

`-proxy socks5://[user:pass@]host:port` (on `network create` or `update`)
connects that network through a SOCKS5 proxy. The proxy also looks up the IRC
server's name, so DNS doesn't leak and Tor `.onion` addresses work:

```
network create -name libera-tor -addr ircs://libera75jm6of4wxpxt4aynol3xjmbtxgfyjpu34ss4d7r7q2v5zrpyd.onion -proxy socks5://127.0.0.1:9050
```

`socks5h://` is accepted as the same thing. Interfaces show the proxy password
as `xxxxx`; sending that value back keeps it. A proxy can't be used with
`irc+unix://`, and `upstream-user-ip` doesn't apply. `network status` tags the
network `via proxy host:port`. With [`nubbe-engine`](engine), the engine dials
the proxy.

### Automatic TLS upgrade (STS)

Nubbe follows IRCv3 [STS](https://ircv3.net/specs/extensions/sts): when an
`irc+insecure://` network's server says it wants TLS, Nubbe reconnects at once
over TLS on the port the server gives. Once the server confirms its policy over
TLS, Nubbe saves it for that host and uses TLS for as long as the policy lasts,
across restarts. The certificate is verified (or checked against `-certfp`).
`network status` tags such a network `TLS via STS`. While a policy applies,
[`upstream-insecure`](configuration) treats the network as TLS. The server ends
a policy by sending it with `duration=0`. To skip STS, give the network an `ircs://`
address.

## Channels

| Command | Does |
|---|---|
| `channel status` | Saved channels on this network |
| `channel update <#chan> -detached true` | Detach: stay in the channel, hide it from clients |
| `channel update <#chan> -relay-detached highlight` | Get a notice when highlighted in a detached channel |
| `channel delete <#chan>` | Leave and forget a channel |

## History

Read your stored history (needs the `db` or `fs` message store). Add
`-network <name>` when you're not on a network connection.

| Command | Does |
|---|---|
| `history targets` | Channels and nicks with stored messages, newest first |
| `history search <text>` | Newest 20 matches across all targets; `-in <target>`, `-from <nick>`, `-limit N` (up to 100) |
| `history export <target>` | Upload the target's history and reply with a download link; `-format json`, `-limit N` |

Without [file uploads](configuration#filesystem-uploads), `history export` replies
with the message count and the newest 10 lines; use the web admin **History**
page or `nubbectl api history export` for the full export. Anyone with an
export link can download it: delete it with `user delete-upload` when done.

## Your account

| Command | Does |
|---|---|
| `user sessions [username]` | List active IRC and browser sessions |
| `user revoke-session <session-id\|all> [username]` | Disconnect one session or all sessions |
| `user update -password <new> [-revoke-all-sessions]` | Change your password and optionally disconnect the issuing IRC client |
| `user update -nick <nick> -realname <name>` | Defaults for new networks |
| `user update -away-message <msg> -away-delay <dur> -away-nick <nick>` | Auto-away reason, detach delay (e.g. `2m`) and optional away nick (`%nick%_away`) |
| `user update -buffextras true\|false` | Replay missed joins/parts/quits/kicks/topics/modes/nicks as `*buffextras` notices for clients without `draft/event-playback` |
| `device-certificate status` | Certificates that log you in without a password |
| `user uploads [username]` | List uploads with IDs, sizes and download URLs |
| `user delete-upload <upload-id> [username]` | Delete a filesystem upload |

Password changes invalidate browser sessions and disconnect other IRC clients.
Use `-revoke-all-sessions` to disconnect the client issuing the change too.
Only administrators can list or revoke another account’s sessions. If you
revoke your current session, the connection closes immediately.

## Server *(admins)*

Use `server uploads` to see global filesystem upload usage. Administrators
can also list and delete uploads for a specified account.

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
| `server debug on [user [network]]` | Debug logging (logs sensitive data). Deleting a network clears its network-specific debug target. To watch traffic without logging it, use the web admin [traffic inspector](web-admin#traffic-inspector). |

The full list with every flag is in the
[nubbed(1) man page](https://github.com/klppl/nubbe/blob/main/docs/man/nubbed.1.scd).

### History storage

`user history-usage [username]` shows the account's message counts and storage
by network, with the current expiry preview. Administrators can use
`server history-usage [duration]` to preview a server-wide policy such as
`30d`. Pass `0` to preview disabling expiry.

### App passwords

Use `app-password create <device-name> [username]` to create a named IRC
credential. Copy the password from the creation reply. Use
`app-password list [username]` to find its ID, and
`app-password revoke <id> [username]` to invalidate it and disconnect its
active sessions. Administrators can specify another account.
