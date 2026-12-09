# Nubbe

An IRC bouncer: it stays connected for you, keeps your chat history, and lets
all your devices share one IRC identity, with the admin comfort of ZNC.

**Documentation: <https://klppl.github.io/nubbe/>**

- Multiple users and networks, SQLite or PostgreSQL
- Detects hung IRC servers (PING timeout) and reconnects
- Per-network SOCKS5 proxy, including Tor `.onion` servers
- Flood protection: lines to IRC servers are paced so pastes don't cause Excess Flood
- Chat history for clients (IRCv3 `chathistory`, by time or indexed message ID on SQL stores; ZNC `*playback`; opt-in `*buffextras` event replay), detached channels, push
- Multiline messages (IRCv3 `draft/multiline`) when the IRC server supports them
- IRCv3 bot mode passed through; BouncerServ is tagged as a bot
- Channel renames (IRCv3 `draft/channel-rename`) keep the saved channel and its history
- Plain-text networks upgrade to TLS when the IRC server asks (IRCv3 STS)
- Configurable auto-away (reason, delay, away nick) and ordered post-auth perform commands
- Upstream SASL PLAIN, SCRAM-SHA-256/512 and EXTERNAL (CertFP), with certificate import and staged rotation
- Revocable per-device IRC app passwords
- Authenticator-based two-factor sign-in for the web admin
- Per-account configuration import and export with a dry run
- Administrative audit log in the web admin and CLI
- History storage summaries and a read-only retention preview
- Filesystem history stays with the account and network across renames
- View and revoke active IRC and browser sessions
- Browse, search and export your history in the web admin, `/msg *nubbe` or `nubbectl`
- Live IRC traffic inspector with credentials redacted, nothing logged
- Filesystem uploads with storage quotas, expiry and removal
- Web admin for users, networks, channels, plugins, logs and traffic
- Plugins loaded live: FiSH, NickServ, QuakeNet Q, highlight inbox, ignore, webhooks, fail2ban, autoop, kickrejoin, flooddetach, …
- Control from any client with `/msg *nubbe`, or from scripts with `nubbectl`
- Optional `nubbe-engine` daemon to restart or upgrade without disconnecting IRC, with Prometheus metrics, resume diagnostics and optional on-disk buffers
- [Backup and restore guide](https://klppl.github.io/nubbe/backup) for SQLite, PostgreSQL, history and uploads
- Static binaries and a container image for amd64 and arm64

## Quick start

Write a `config` file ([example][Getting started]), then:

```sh
docker run -d --name nubbe -p 6697:6697 \
  -v "$PWD/config:/etc/nubbe/config:ro" -v "$PWD/data:/var/lib/nubbe" \
  ghcr.io/klppl/nubbe:latest
docker exec -it nubbe nubbectl api user create alex -admin
```

See [Getting started] for TLS and connecting clients.
Binaries are on the [releases page].

## Building

```sh
make && sudo make install
```

Builds `nubbed` (daemon), `nubbe-engine`, `nubbectl` and `nubbedb`. Needs Go; scdoc for man
pages. `GOFLAGS=-tags=moderncsqlite` builds without cgo. Developer docs are in the
[Development](https://klppl.github.io/nubbe/dev/) section of the site.

## Contributing

Report bugs and send patches on [GitHub][issues].

## License

AGPLv3, see LICENSE. Based on [soju]; see NOTICE.

[soju]: https://codeberg.org/emersion/soju
[Getting started]: https://klppl.github.io/nubbe/getting-started
[releases page]: https://github.com/klppl/nubbe/releases
[issues]: https://github.com/klppl/nubbe/issues
