# Nubbe

*Helan går.* An IRC bouncer that stays connected so you don't have to.

Nubbe sits on a server, holds your IRC connections open around the clock and
keeps the history. Your phone, laptop and web client all connect to it and
share one identity, one set of channels and one backlog, including everything
said while you were out picking chanterelles.

Not too much, not too little. Lagom.

**Documentation: <https://klppl.github.io/nubbe/>**

## Why Nubbe

- **It never hangs up.** Restart or upgrade the daemon and your networks never
  see a quit. The optional `nubbe-engine` holds the upstream sockets, answers
  `PING`s and buffers lines while `nubbed` swaps itself out. Like changing the
  tyres while the Volvo is still on the motorway.
- **IRCv3 down to the bone.** `chathistory`, `multiline`, `read-marker`,
  `message-redaction`, `channel-rename`, `account-registration`, `pre-away`,
  `extended-monitor`, bot mode, STS, plus the `soju.im/*` bouncer extensions
  (`bouncer-networks`, `webpush`, `search`, `read`, …). Modern clients get
  the good stuff; old clients still get `*playback`.
- **Comfortable to run.** A web admin for users, networks, channels, plugins,
  logs and a live traffic inspector (credentials redacted, nothing written to
  disk). Or do it all from chat with `/msg *nubbe`, or from scripts with
  `nubbectl` and its JSON API.
- **Plugins, loaded live.** FiSH, NickServ, QuakeNet Q, highlight inbox,
  ignore, webhooks (ntfy, Discord, Slack), fail2ban, autoop, kickrejoin,
  flooddetach, watch and more. No restart, no recompile, no fuss.
- **Paranoid in the right places.** Upstream SASL PLAIN, SCRAM-SHA-256/512 and
  EXTERNAL with CertFP rotation, revocable per-device app passwords, TOTP for
  the web admin, an audit log, session revocation, and SOCKS5 per network,
  `.onion` included.
- **Well-mannered on the wire.** Outgoing lines are paced so a pasted
  shopping list doesn't end in Excess Flood. Hung servers are caught by PING
  timeout and reconnected.
- **Your data, your shelf.** SQLite or PostgreSQL, full-text search,
  browse and export history anywhere, retention previews, per-account config
  export and import with a dry run, and a backup guide that actually covers
  restore.
- **Flat-packed.** Static binaries and a small container image for amd64 and
  arm64. Some assembly required; the Allen key is included.

## Quick start

Write a `config` file ([example][Getting started]), then:

```sh
docker run -d --name nubbe -p 6697:6697 \
  -v "$PWD/config:/etc/nubbe/config:ro" -v "$PWD/data:/var/lib/nubbe" \
  ghcr.io/klppl/nubbe:latest
docker exec -it nubbe nubbectl api user create alex -admin
```

Point your client at port 6697 with username `alex/irc.libera.chat`.
[Getting started] covers TLS and clients. Binaries are on the
[releases page].

## Building

```sh
make && sudo make install
```

Builds `nubbed` (daemon), `nubbe-engine`, `nubbectl` and `nubbedb`. Needs Go;
scdoc for man pages. `GOFLAGS=-tags=moderncsqlite` builds without cgo.
Developer docs are in the [Development](https://klppl.github.io/nubbe/dev/)
section of the site.

## Contributing

Bugs and patches on [GitHub][issues]. Fika is on you.

## License

AGPLv3, see LICENSE and NOTICE.

*Skål.*

[Getting started]: https://klppl.github.io/nubbe/getting-started
[releases page]: https://github.com/klppl/nubbe/releases
[issues]: https://github.com/klppl/nubbe/issues
