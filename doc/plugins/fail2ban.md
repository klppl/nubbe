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
successful login clears the address's state.

Administrators can use `fail2ban list` in BouncerServ to see active bans and
their expiration times, or `fail2ban unban <ip>` to clear a ban and its count.

The plugin uses the remote IP reported by the IRC listener. If multiple clients
share a source IP, they share the failure count and ban. Bans apply to new IRC
connections. State expires in memory and is cleared on restart. At the
4,096-address tracking limit, Nubbe keeps existing entries and resumes tracking
new sources as space becomes available.
