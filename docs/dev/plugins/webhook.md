---
title: "webhook reference"
parent: "Plugin API"
grand_parent: Development
---

# `webhook` plugin

Sends push notifications to external HTTP/HTTPS webhooks (Discord, Slack, ntfy,
or generic JSON) when you are highlighted in a channel or receive a private
message, with per-network and per-channel routing, write-only custom HTTP
headers, and IANA time-zone quiet hours.

## Server configuration

Enable the plugin in `nubbed.conf`:

```scfg
plugin webhook
```

By default, the webhook HTTP client enforces dial-time SSRF protection and
refuses targets resolving to loopback, private, link-local, unspecified, or
multicast addresses. To deliver to a self-hosted homelab target (such as a local
ntfy server), opt in explicitly:

```scfg
plugin webhook {
	allow-private-targets true
}
```

Only `http://` and `https://` URLs are accepted.

## User and network settings

Settings can be edited via the web admin UI, `BouncerServ`
(`plugin set webhook <key> <value>`), or `nubbectl api plugin`:

| Key | Scope | Type | Default | Description |
| --- | --- | --- | --- | --- |
| `url` | user | `secret` | *(empty)* | Default target `http://` or `https://` webhook URL (write-only; never echoed or logged). |
| `format` | user | `select` | `generic` | Default payload format: `discord`, `slack`, `ntfy`, or `generic`. |
| `when` | user | `select` | `detached` | `detached` (only when `ClientCount(user, network) == 0`) or `always`. |
| `highlights` | user | `bool` | `true` | Notify when your current nick or a keyword is mentioned in a channel. |
| `private` | user | `bool` | `true` | Notify on private `PRIVMSG` and `NOTICE` messages addressed to your nick. |
| `keywords` | user | `list` | *(empty)* | Extra highlight words or phrases (one per line, case-insensitive, word boundary). |
| `quiet-hours` | user | `text` | *(empty)* | Daily quiet window in 24-hour `HH:MM-HH:MM` format (supports overnight wrap-around such as `22:00-08:00`). |
| `quiet-timezone` | user | `text` | `UTC` | IANA time zone name (embedded via `time/tzdata` for static builds). |
| `network-url` | network | `secret` | *(empty)* | Optional webhook URL override for this network (write-only). |
| `network-format` | network | `select` | `default` | Optional payload format override for this network (`default` inherits `format`). |

### Routing and custom HTTP headers

- **Precedence**: exact channel route → glob channel route (e.g. `#prod-*`,
  sorted deterministically) → network override (`network-url`, `network-format`)
  → user default (`url`, `format`).
- **Custom HTTP headers**: stored in `Host.Store()` under `header:<Canonical-Name>`
  (user-wide and per-network) and inside channel route JSON under
  `route:<folded-channel>`. Headers merge in precedence order (route > network >
  user). Hop-by-hop and framing headers (`Host`, `Content-Length`,
  `Transfer-Encoding`, `Connection`, `Te`, `Trailer`, `Upgrade`) and control
  characters are rejected. Header values and full route URLs are write-only and
  never shown in UI panels, command output, or error logs.

### Payload formats

- **`generic`** (`application/json`):
  `{"network": "...", "target": "...", "sender": "...", "text": "...", "time": "RFC3339", "kind": "highlight|private|test|summary"}`
- **`discord`** (`application/json`): `{"content": "...", "allowed_mentions": {"parse": []}}`
- **`slack`** (`application/json`): `{"text": "..."}` (with `&`, `<`, and `>` escaped)
- **`ntfy`** (`text/plain; charset=utf-8`): message text in the body with a `Title` HTTP header.

## BouncerServ commands

- `webhook test [-network name] [-channel #chan]`: queues a test notification to
  the resolved destination in the background (still sends during quiet hours and
  notes when quiet hours are active).
- `webhook route list|set|del`: manage per-channel routes on a network.
- `webhook header list|set|del`: manage user-wide or per-network custom HTTP headers.
- `webhook quiet [HH:MM-HH:MM [timezone] | off]`: inspect, set, or disable quiet hours.

## Web UI

- **`ScopeUser`**: **Delivery** panel (sent/failed/dropped/rate-limited counters
  and sanitized last error), **Custom HTTP headers** panel, and `test`,
  `set-header`, `del-header` actions.
- **`ScopeNetwork`**: **Channel routes** panel (showing redacted `scheme://host/…`,
  format, and header names), **Custom HTTP headers** panel, and `test`,
  `set-route`, `del-route`, `set-header`, `del-header` actions.

## Delivery behaviour and caveats

- **Matching**: tracks your current nick per network (including `NICK` changes)
  using case-insensitive word-boundary matching safe for IRC nick metacharacters.
  Skips own messages, CTCP except `ACTION`, and service/server notices.
- **Quiet hours**: notifications and rate-limit summary flushes are suppressed
  when the current time in `quiet-timezone` is within `[start, end)`.
- **Asynchronous delivery**: hooks never block. Notifications are queued in a
  bounded buffer (256 entries; excess entries are dropped and counted) and
  delivered by a background worker with 10 s timeouts and up to 2 retries on
  transient transport errors, HTTP 429, or 5xx responses.
- **Rate limiting**: limited to 20 notifications per minute per user. Excess
  notifications within the window are coalesced into a single `"N more messages"`
  summary once the rate window opens.
- **SSRF protection**: target IP addresses are verified at dial time (not only
  when saving the setting) and dialed by resolved IP literal to prevent DNS
  rebinding. Redirects to non-HTTP(S) schemes or disallowed IP ranges are
  refused.

## Prometheus metrics

Registered via `Host.Counter` in `Init`:

- `nubbe_plugin_webhook_sent_total`: total webhook notifications delivered successfully.
- `nubbe_plugin_webhook_failed_total`: total failed webhook notification deliveries.
- `nubbe_plugin_webhook_dropped_total`: total notifications dropped because a queue was full.
- `nubbe_plugin_webhook_rate_limited_total`: total notifications suppressed by per-user rate limiting.
- `nubbe_plugin_webhook_quiet_suppressed_total`: total notifications suppressed during quiet hours.
