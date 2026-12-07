---
title: webhook
parent: Plugins
nav_order: 10
---

# webhook

Push notifications for highlights and private messages, sent to ntfy, Discord, Slack or any URL, by default only while no client is connected.

## Turn it on

Admin: `/msg *nubbe server plugin load webhook` or *Server → Plugins*. Then it's on for every user. To send to an address on your LAN or VPN (a self-hosted ntfy, say), the admin must allow it:

```
/msg *nubbe server plugin set webhook allow-private-targets true
```

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `url` | user |  | Webhook URL (never shown). |
| `format` | user | `generic` | `ntfy`, `discord`, `slack` or `generic` JSON. |
| `when` | user | `detached` | `detached` (no client connected) or `always`. |
| `highlights` | user | `true` | Notify when your nick or a keyword is mentioned. |
| `private` | user | `true` | Notify on private messages. |
| `keywords` | user |  | Extra words to notify on, one per line. |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
plugin webhook set format ntfy
plugin webhook set url https://ntfy.sh/my-secret-topic
webhook test
```

## In the web admin

Plugins page: delivery counters and last error, and **Send test notification**.
