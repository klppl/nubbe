---
title: "highlight reference"
parent: "Plugin API"
grand_parent: Development
---

# highlight

Server-wide keyword alerts, and the smallest bundled plugin: read it as a
worked example of `Configurable`, `ServerSettings` and `UpstreamMessageHook`
(`plugins/highlight/highlight.go`).

When an upstream `PRIVMSG` contains one of the server's keywords, the plugin
sends a `NOTICE` from `BouncerServ` to the user's clients on that network.

## Enabling

```scfg
plugin highlight {
	keyword urgent
	keyword "production down"
}
```

or, live, `server plugin load highlight keyword=urgent keyword=outage`
(BouncerServ) or `nubbectl api server plugin load highlight -config FILE`.
Once loaded it is enabled for every user; users can turn it off for all
their networks or one network.

## Settings

| Key | Scope | Type | Description |
| --- | --- | --- | --- |
| `keyword` | server | list | Keywords to look for. Repeat for more; empty values are rejected. |

Keywords are server options (`ServerSettings`), set by an admin. There are no
per-user settings, so every user gets the same keywords. Any other key fails
`Configure` with `unknown config key`.

## Hooks

- `OnUpstreamMessage`: only `PRIVMSG` with a target and text. Skipped:
  - the user's own messages (sender equals `MessageEvent.Nick`, which covers
    `echo-message`);
  - CTCP other than `ACTION`. `ACTION` framing (`\x01ACTION ...\x01`) is
    stripped before matching.

  Matching is a case-insensitive substring search (`strings.ToLower` and
  `strings.Contains`), so `ai` matches inside `said`. The first matching
  keyword wins. The hook always returns `plugin.Continue`: the message is
  delivered as usual.

## Notice format

```
highlight (<keyword>) in <target> from <nick>: <text>
highlight (<keyword>) in <target>: * <nick> <action text>
```

The notice target is `*`: the plugin doesn't track each client's nick, and
`Host.SendToDownstreams` routes it to the user's clients on the network. A
send error is logged at warn level.

## Commands, web UI and storage

None. The web admin shows the `keyword` list on the server plugin page,
where admins can edit it. The plugin keeps no data in the plugin store.

## Caveats

- Substring matching, no word boundaries or regular expressions.
- Keywords are shared by every user. For personal keywords, use
  [webhook](webhook.md).
- Notices are not stored in chat history; a client that connects later does
  not see them.
