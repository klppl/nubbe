---
title: "watch reference"
parent: "Plugin API"
grand_parent: Development
---

# watch: last seen and alerts for chosen nicks

`watch` keeps a "last seen" record for the nicks you watch on a network and
tells your connected clients (BouncerServ notice) when one of them joins,
parts, is kicked, quits or changes nick. The bouncer stays connected, so the
records also cover the time no client is attached: `seen <nick>` answers when
and where they were last active.

```scfg
plugin watch
```

## Settings (per network)

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `nicks` | list | | Watched nicks, one per line (case-insensitive). |
| `notify` | bool | `true` | Send a notice to your clients on join/part/kick/quit/nick. |

## Commands

From BouncerServ, on a connection bound to the network (or with
`-network <name>`):

- `watch list`: watched nicks and when they were last seen.
- `watch add <nick>...`: watch nicks (updates the `nicks` setting).
- `watch del <nick>...`: stop watching and forget their records.
- `seen <nick>`: when and where a watched nick was last seen, e.g.
  `bob was last seen 1h30m ago (2026-12-07 14:03 UTC), talking in #go`.

## Web UI

On each network's plugin page (`ScopeNetwork`), `watch` exposes:

- **Watched nicks** panel: lists each watched nick, when it was last seen, and
  where/what it was last doing, with a **Remove** row action that stops watching
  the nick and clears its last-seen record.
- **Watch nick** action: add one or more nicks (one per line) to the watched
  list for the network.

## Notes

- Only watched nicks are tracked, and message texts are never stored: a
  record holds the time, the event (message, join, part, kick, quit, nick)
  and the channel or the other nick.
- Messages count as activity but don't trigger alerts.
- Records are written at most once per minute per nick; the latest is kept in
  memory and flushed when the network disconnects or the bouncer shuts down.
  A crash can lose up to a minute of updates.
- Notices go to the clients connected at the time; they are not stored in
  chat history.
