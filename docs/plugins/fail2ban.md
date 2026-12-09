---
title: fail2ban
parent: Plugins
nav_order: 3
---

# fail2ban

Refuses IRC connections from an IP address for a while after repeated failed logins. Useful when port 6697 is open to the internet.

IPv4 failures are tracked per address and IPv6 failures per /64. Active bans last until expiry or manual removal, even if a login succeeds. When the tracking table fills, new sources replace the oldest non-banned entries.

## Turn it on

Load it with its options (all optional):

```
/msg *nubbe server plugin load fail2ban count=5 timeout=15m window=15m
```

or in the config file:

```
plugin fail2ban {
	count 5
	timeout 15m
	window 15m
	allow 192.0.2.10
}
```

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `count` | server | `5` | Failed logins that trigger a ban. |
| `window` | server | `15m` | Period the failures are counted in. |
| `timeout` | server | `15m` | Ban duration. |
| `allow` | server |  | IPs or CIDRs never banned (repeatable). Loopback is always allowed. |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
fail2ban list            active bans (admins)
fail2ban unban <ip>
```

## In the web admin

*Server → Plugins → fail2ban → Manage*: active bans with **Unban**, recent failures, **Ban IP** and **Unban IP**.

## Good to know

- A successful login clears the IP's failures while preserving active bans.
- Active bans are persisted in Nubbe's database and survive restarts and `fail2ban` config changes (unless an IP is newly added to `allow` or expires).
- When a Prometheus listener is enabled, `fail2ban` exports `nubbe_plugin_fail2ban_bans_total`, `nubbe_plugin_fail2ban_blocks_total`, and `nubbe_plugin_fail2ban_failures_total`.
- Behind a proxy, set `accept-proxy-ip` so Nubbe sees real client IPs.
