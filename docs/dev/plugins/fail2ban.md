---
title: "fail2ban reference"
parent: "Plugin API"
grand_parent: Development
---

# fail2ban

Nubbe can temporarily refuse IRC connections from an IP address after
repeated login failures. Enable it in the server configuration.

```scfg
plugin fail2ban {
    timeout 15m
    count 5
    window 15m
    allow 192.0.2.10
    allow 2001:db8:10::/48
}
```

`timeout` sets the ban duration (default 15 minutes). `count` sets the number of
failed logins that triggers a ban (default 5, range 1–1024). `window` sets the
sliding interval for counting failures (default 15 minutes). Repeat `allow`
to exempt individual addresses or CIDRs. Loopback is always exempt. A
successful login clears recent failures while preserving active bans.

Administrators can use `fail2ban list` in BouncerServ to see active bans and
their expiration times, or `fail2ban unban <ip>` to clear a ban and its count.

## Web UI

On the server plugins page (`ScopeServer`, administrators only), `fail2ban`
exposes:

- **Bans** panel: active IP bans, failure counts (or `manual`), and expiration
  times, with an **Unban** row action.
- **Recent failures** panel: IPs with failed logins inside the current sliding
  window, failure counts, and when the window ends.
- **Ban IP** action: temporarily ban an IP address for a given number of minutes
  (defaulting to the configured `timeout`). Loopback and allowlisted addresses
  cannot be banned.
- **Unban IP** action: clear login failures and any active ban for an IP.

The plugin uses the remote IP reported by the IRC listener. If multiple clients
share a source IPv4 address or IPv6 /64, they share the failure count and ban.
Nubbe checks bans at connection time and during pre-registration SASL. Active
bans are persisted in server-wide plugin storage (`server_plugin_data`, via
`Host.Store()` with `user == ""` and `network == ""`) so they survive daemon
restarts and `fail2ban` configuration changes; expired bans and newly
allowlisted addresses are pruned automatically on load. Recent non-banned
failure counts remain in memory. At the 4,096-entry limit, new sources replace
the oldest non-banned entries.

## Prometheus metrics

Registered via `Host.Counter` in `Init`:

- `nubbe_plugin_fail2ban_bans_total`: total IP bans created (automatic and manual).
- `nubbe_plugin_fail2ban_blocks_total`: total connection attempts blocked by an active ban.
- `nubbe_plugin_fail2ban_failures_total`: total failed authentication attempts recorded.
