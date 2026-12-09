---
title: highlight
parent: Plugins
nav_order: 5
---

# highlight

Watches incoming `PRIVMSG` traffic (including CTCP `ACTION`) against server-wide keywords and per-user highlight rules, alerts your connected clients with a `BouncerServ` notice, and records matches in a persistent highlight inbox. Your own echoed messages and non-`ACTION` CTCPs are skipped.

## Turn it on

Admin:

```
/msg *nubbe server plugin load highlight
```

Optionally include server-wide keywords applied to every user:

```
/msg *nubbe server plugin load highlight keyword=urgent keyword=outage
```

Once loaded it is enabled for every user; users can customize rules or disable it per network.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `keyword` | server |  | Server-wide keywords applied to every user (repeatable). |
| `keywords` | user |  | Personal keywords, one per line (case-insensitive, word boundary). |
| `regex` | user |  | Personal regular expressions (RE2 syntax), one per line (case-insensitive unless `(?-i)` is set). |
| `nick` | user | `false` | Highlight when your current nickname is mentioned. |
| `nick-only` | user | `false` | Only highlight on your current nickname (ignores server keywords, personal keywords, and regular expressions). |
| `notice` | user | `true` | Send a `BouncerServ` notice to connected clients on match. |
| `inbox-limit` | user | `50` | Maximum highlights kept in the persistent inbox (`0` disables recording, max `500`). |
| `include-channels` | network |  | Only highlight in these channels on this network, one per line (`*` and `?` wildcards; empty means all channels). |
| `exclude-channels` | network |  | Never highlight in these channels on this network, one per line (`*` and `?` wildcards; overrides `include-channels`). |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
highlight list [count] [-network name]   show recent highlights from your inbox
highlight clear [-network name]          clear your highlight inbox
highlight add <keyword...>               add a personal highlight keyword
highlight add -regex <pattern...>        add a personal regular expression
highlight del [-regex] <pattern...>      remove a personal keyword or regex
```

## In the web admin

User *Plugins → highlight*:

- **Highlight inbox**: recent highlights (newest first) with a **Dismiss** button per row.
- **Add highlight rule**: add a keyword or validated regular expression.
- **Clear inbox**: remove all recorded highlights.
