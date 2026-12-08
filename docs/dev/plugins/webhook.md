---
title: "webhook reference"
parent: "Plugin API"
grand_parent: Development
---

# `webhook` plugin

Sends push notifications to external HTTP/HTTPS webhooks (Discord, Slack, ntfy,
or generic JSON) when you are highlighted in a channel or receive a private
message.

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

## User settings

All settings are user-scoped (`ScopeUser`) and can be edited via the web admin
UI, `BouncerServ` (`plugin set webhook <key> <value>`), or `nubbectl api plugin`:

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `url` | `secret` | *(empty)* | Target `http://` or `https://` webhook URL (write-only; never echoed or logged). |
| `format` | `select` | `generic` | Payload format: `discord`, `slack`, `ntfy`, or `generic`. |
| `when` | `select` | `detached` | `detached` (only when `ClientCount(user, network) == 0`) or `always`. |
| `highlights` | `bool` | `true` | Notify when your current nick or a keyword is mentioned in a channel. |
| `private` | `bool` | `true` | Notify on private `PRIVMSG` and `NOTICE` messages addressed to your nick. |
| `keywords` | `list` | *(empty)* | Extra highlight words or phrases (one per line, case-insensitive, word boundary). |

### Payload formats

- **`generic`** (`application/json`):
  `{"network": "...", "target": "...", "sender": "...", "text": "...", "time": "RFC3339", "kind": "highlight|private|test|summary"}`
- **`discord`** (`application/json`): `{"content": "...", "allowed_mentions": {"parse": []}}`
- **`slack`** (`application/json`): `{"text": "..."}` (with `&`, `<`, and `>` escaped)
- **`ntfy`** (`text/plain; charset=utf-8`): message text in the body with a `Title` HTTP header.

## BouncerServ commands

- `webhook test`: queues a single test notification to your configured webhook
  in the background and reports success (HTTP status) or failure via a
  `BouncerServ` notice without blocking the event loop or printing the URL.

## Web UI

On the user plugins page (`ScopeUser`), `webhook` exposes:

- **Delivery** panel: shows per-user counters for sent, failed, dropped, and
  rate-limited notifications along with the last error time and sanitized error
  message. The webhook URL is never shown.
- **Send test notification** action: sends a single test notification to your
  configured webhook and reports the HTTP status or sanitized error.

## Delivery behaviour and caveats

- **Matching**: tracks your current nick per network (including `NICK` changes)
  using case-insensitive word-boundary matching safe for IRC nick metacharacters.
  Skips own messages, CTCP except `ACTION`, and service/server notices.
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
