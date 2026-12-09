---
title: webhook
parent: Plugins
nav_order: 10
---

# webhook

Push notifications for highlights and private messages, sent to ntfy, Discord, Slack or any URL, with optional per-network and per-channel routing, custom HTTP headers (such as `Authorization: Bearer …` for private ntfy/Gotify), and time-zone-aware quiet hours. By default notifications are sent only while no client is connected.

## Turn it on

Admin: `/msg *nubbe server plugin load webhook` or *Server → Plugins*. Then it's on for every user. To send to an address on your LAN or VPN (a self-hosted ntfy, say), the admin must allow it:

```
/msg *nubbe server plugin set webhook allow-private-targets true
```

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `url` | user |  | Default webhook URL (write-only). |
| `format` | user | `generic` | Default payload format: `ntfy`, `discord`, `slack` or `generic` JSON. |
| `when` | user | `detached` | `detached` (no client connected) or `always`. |
| `highlights` | user | `true` | Notify when your nick or a keyword is mentioned. |
| `private` | user | `true` | Notify on private messages. |
| `keywords` | user |  | Extra words to notify on, one per line. |
| `quiet-hours` | user |  | Daily quiet window in 24-hour `HH:MM-HH:MM` format (e.g. `22:00-08:00`; empty disables). |
| `quiet-timezone` | user | `UTC` | IANA time zone for quiet hours (e.g. `Europe/Stockholm`, `America/New_York`). |
| `network-url` | network |  | Optional webhook URL override for this network (write-only). |
| `network-format` | network | `default` | Optional payload format override for this network (`default` inherits user format). |

Routing precedence is **channel route > network override > user default**. Custom HTTP headers merge in the same order (more specific headers override less specific ones).

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
plugin webhook set format ntfy
plugin webhook set url https://ntfy.example/my-topic
webhook header set Authorization Bearer my-secret-token
webhook header set -network work X-Gotify-Key my-work-key
webhook header list [-network name]
webhook header del [-network name] Authorization
webhook route set [-network name] [-format slack] [-header "Authorization: Bearer tok"] #ops https://hooks.example/ops
webhook route list [-network name]
webhook route del [-network name] #ops
webhook quiet 22:00-08:00 Europe/Stockholm
webhook quiet off
webhook test [-network name] [-channel #chan]
```

## In the web admin

- User *Plugins → webhook*: delivery counters and last error, **Custom HTTP headers** (names only; values are write-only), and **Send test notification**.
- Network *Plugins → webhook*: **Channel routes** (redacted target host, format, header names) and **Custom HTTP headers**, plus **Set channel route**, **Set network HTTP header**, and **Send test notification**.
