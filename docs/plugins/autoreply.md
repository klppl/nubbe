---
title: autoreply
parent: Plugins
nav_order: 1
---

# autoreply

Sends a one-time NOTICE reply to people who message you privately while no client is connected. Nubbe already sets you away automatically; this adds the reply.

## Turn it on

Admin: `/msg *nubbe server plugin load autoreply` or *Server → Plugins*. Then it's on for every user. It does nothing until you write a message.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `default-message` | user |  | Reply text for all networks. Empty disables replies. |
| `message` | network |  | Reply text for one network, overrides the default. |
| `only-detached` | user | `true` | Only reply while no client is connected. |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
plugin autoreply set default-message "Away, I'll read this later."
```

## In the web admin

Network plugin page: who already got a reply this away period, and **Reset**.

## Good to know

- Each sender gets one reply per away period; connecting a client starts a new period.
- Never replies to NOTICEs, channels, CTCPs or services. At most 5 replies a minute per network.
