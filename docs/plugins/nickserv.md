---
title: nickserv
parent: Plugins
nav_order: 7
---

# nickserv

Identifies to NickServ on connect, ghosts whoever has your nick, and takes your nick back when it frees up. A connection resumed by nubbe-engine after a restart is still identified, so it is left alone.

## Turn it on

Admin: `/msg *nubbe server plugin load nickserv` or *Server → Plugins*. Then it's on for every user.

{: .tip }
If the network supports SASL, use that instead: `/msg *nubbe sasl set-plain <account> <password>`. Keep this plugin for keepnick, or for networks without SASL.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `password` | network |  | NickServ password (never shown). |
| `account` | network | your nick | Account to identify as. |
| `nick` | network | learned | The nick you want. |
| `ghost` | network | `true` | Ghost whoever uses your nick on connect. |
| `keep-nick` | network | `true` | Reclaim your nick when it frees up. The previous key `keepnick` remains an alias. |
| `service` | network | `NickServ` | Services bot nick. |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
nickserv set <password>
nickserv status
nickserv identify
nickserv clear
```

## In the web admin

Network plugin page: status, **Identify now** and **Regain nick**.

## Good to know

Channel joins wait until NickServ confirms (up to 10 seconds) and, when `ghost` is enabled on a fallback nick, until your desired nick is regained, so channels that need a registered nick work on the first try. The `service` setting must be a single nick (no spaces, commas, or channel prefixes).
