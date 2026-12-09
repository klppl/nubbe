---
title: "highlight reference"
parent: "Plugin API"
grand_parent: Development
---

# highlight

Server-wide and per-user highlight rules with a persistent highlight inbox
(`plugins/highlight/highlight.go`, `plugins/highlight/inbox.go`).

When an upstream `PRIVMSG` matches the server's keywords or the user's own
rules (keywords, RE2 regular expressions, or nick mention, subject to
per-network channel include/exclude filters), the plugin records the match in
the user's persistent inbox and optionally sends a `NOTICE` from `BouncerServ`
to connected clients on that network.

## Enabling

```scfg
plugin highlight {
	keyword urgent
	keyword "production down"
}
```

or, live, `server plugin load highlight` (optionally with `keyword=...`
options). Once loaded it is enabled for every user; users can turn it off for
all their networks or one network.

## Settings

| Key | Scope | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `keyword` | server | list | | Server-wide keywords applied to every user (repeatable). |
| `keywords` | user | list | | Personal words or phrases, one per line (case-insensitive, word boundary). |
| `regex` | user | list | | Personal Go RE2 regular expressions, one per line (wrapped with `(?i:...)` so case-insensitive unless `(?-i)` is set). |
| `nick` | user | bool | `false` | Match mentions of the user's current nickname (word boundary). |
| `nick-only` | user | bool | `false` | Only match the user's current nickname, ignoring server keywords, personal keywords, and regular expressions. |
| `notice` | user | bool | `true` | Send a `BouncerServ` `NOTICE` to connected clients on match. |
| `inbox-limit` | user | number | `50` | Maximum highlights retained in `Store` (`0` disables recording; clamped to `500`). |
| `include-channels` | network | list | | Channel include filter (`*` and `?` globs; empty allows all channels). |
| `exclude-channels` | network | list | | Channel exclude filter (`*` and `?` globs; takes precedence over `include-channels`). |

## Hooks

- `Init`: captures `Host` and starts a single background writer goroutine that
  flushes dirty per-user inboxes to `Host.Store()` so `OnUpstreamMessage` never
  blocks on database I/O.
- `OnUpstreamMessage`: only `PRIVMSG` with a target and text. Skipped:
  - the user's own messages (sender equals `MessageEvent.Nick` or
    `Host.UpstreamNick`, covering `echo-message`);
  - CTCP other than `ACTION` (`\x01ACTION ...\x01` framing is stripped before
    matching);
  - channels excluded by `exclude-channels` or outside `include-channels`
    (after stripping `StatusMsg` prefixes).

  mIRC formatting codes are stripped before matching personal rules. Server
  `keyword` entries retain case-insensitive substring matching for backward
  compatibility; personal `keywords` and nick matching use word boundaries;
  compiled `regex` lists are cached in memory (bounded to 256 distinct raw
  setting values). The hook always returns `plugin.Continue`.

## Notice format

```
highlight (<match>) in <target> from <nick>: <text>
highlight (<match>) in <target>: * <nick> <action text>
```

The notice target is `*` so `Host.SendToDownstreams` rewrites it to each
connected client's nick.

## Commands, web UI and storage

- **BouncerServ commands**: `highlight list [count] [-network name]`,
  `highlight clear [-network name]`, `highlight add [-regex] <pattern...>`,
  `highlight del [-regex] <pattern...>`.
- **Web Admin / `nubbectl` (`ScopeUser`)**:
  - Panel `inbox` (**Highlight inbox**): columns `Time`, `Network`, `Channel`,
    `Sender`, `Match`, `Message`, newest first, with a per-row `dismiss` action.
  - Actions: `add-rule` (validates regexes before saving), `clear-inbox`,
    `dismiss`.
- **Storage**: per-user JSON array stored in `Host.Store()` under key `inbox`
  (`network == ""`), bounded to `inbox-limit`.
