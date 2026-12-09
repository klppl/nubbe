---
title: autoop
parent: Plugins
nav_order: 11
---

# autoop

Automatically grants channel operator (`+o`) or voice (`+v`) status to trusted people when they join a channel where you have op.

To protect against nickname spoofing without needing a challenge-response protocol, every rule requires a full `nick!user@host` mask with a concrete, non-wildcard host pattern. Bare nicks (`alice`) and wildcard hosts (`*!*@*`, `alice!*@*`) are rejected.

## Turn it on

Admin: `/msg *nubbe server plugin load autoop` or *Server → Plugins*. Then it's on for every user (inactive until you add rules for a network).

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `delay` | network | `0` | Seconds to wait after a matching join before sending `MODE` (`0`–`60`; useful to let ChanServ act first). |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
autoop add *!alice@alice.example.net #ops,#dev op
autoop add *!bob@*.staff.example.net #help voice
autoop add *!carol@carol.example.org * op -network libera
autoop list
autoop del *!alice@alice.example.net
```

## In the web admin

Network *Plugins → autoop*:

- **Auto-op and auto-voice rules**: configured masks, mode (`op (+o)` or `voice (+v)`), and channel list, each with a **Remove** button.
- **Add rule**: add or update a rule (validates that the mask includes a concrete host).

## Good to know

- Nubbe tracks whether you currently hold op (`@`, `&`, or `~`) in each channel from `NAMES` and `MODE` events and only sends `MODE` when you are op.
- Prefer hostmasks tied to a cloaked/authenticated vhost or static host/IP (`*!user@user/alice`, `*!alice@2001:db8::1`).
