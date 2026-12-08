---
title: clientnotify
parent: Plugins
nav_order: 2
---

# clientnotify

Sends a notice to your other connected clients when someone logs in to your account from a new IP address.

## Turn it on

Admin: `/msg *nubbe server plugin load clientnotify` or *Server → Plugins*. Then it's on for every user.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `new-ip-only` | user | `true` | Only notify for IPs not among the last 50 seen. |
| `notify-disconnect` | user | `false` | Also notify when a client disconnects. |

{: .note }
The notice goes to every client on the networks your other clients use. If
the new client connects to the same network as one of them, it gets the
notice too.

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
clientnotify list        known IPs and when they were last seen
clientnotify clear       forget them
```

## In the web admin

Plugins page: known IPs with **Forget**, and **Forget all**.
