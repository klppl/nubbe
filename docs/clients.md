---
title: Connecting clients
nav_order: 3
---

# Connecting clients

Every client logs in with your **Nubbe username and password**. What you put in
the username decides which network the connection is for.

| Username | Meaning |
|---|---|
| `alex` | All networks at once, for clients that support `soju.im/bouncer-networks` |
| `alex/libera` | Only the network named `libera` |
| `alex/irc.libera.chat` | Only that server; Nubbe adds it as a network if it's new |
| `alex/libera@laptop` | Same, with a client name, so each device keeps its own read position |

## Recommended clients

These understand Nubbe's extensions: one connection for all networks, history
on scroll-back, and network management inside the client.

| Client | Platform | History | All networks in one connection | Push notifications |
|---|---|---|---|---|
| [goguma](https://codeberg.org/emersion/goguma) | Android, iOS | ✓ | ✓ | ✓ |
| [gamja](https://codeberg.org/emersion/gamja) | Web | ✓ | ✓ | |
| [senpai](https://sr.ht/~delthas/senpai/) | Terminal | ✓ | ✓ | |
| [Halloy](https://halloy.chat) | Desktop | ✓ | ✓ | |

Any other IRC client works too (WeeChat, irssi, HexChat, mIRC, Textual…).
Set up one server entry per network with `alex/<network>` as the username.

## Multiple devices

Connect as many clients as you like. They all see the same channels. Add
`@devicename` to the username (`alex/libera@phone`) so each device remembers
what it has already read.

## Managing networks from the client

If your client has no network manager, use chat commands:

```
/msg *nubbe network create -addr irc.libera.chat -name libera
/msg *nubbe network status
/msg *nubbe sasl set-plain -network libera myaccount mypassword
```

See [Chat commands](commands), or use the [web admin](web-admin).
