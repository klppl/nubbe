# Nubbe

An IRC bouncer: it stays connected for you, keeps your chat history, and lets
all your devices share one IRC identity. Built on [soju]'s modern IRCv3 core,
with the admin comfort of ZNC.

**Documentation: <https://klppl.github.io/nubbe/>**

- Multiple users and networks, SQLite or PostgreSQL
- Chat history for clients (IRCv3 `chathistory`), detached channels, push
- Web admin for users, networks, channels, plugins, logs and traffic
- Plugins loaded live: FiSH, NickServ, QuakeNet Q, ignore, webhooks, fail2ban, …
- Control from any client with `/msg *nubbe`, or from scripts with `nubbectl`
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

Builds `nubbed` (daemon), `nubbectl` and `nubbedb`. Needs Go; scdoc for man
pages. `GOFLAGS=-tags=moderncsqlite` builds without cgo. Developer notes are in
[doc/](doc/), starting with [doc/dev-setup.md](doc/dev-setup.md).

## Contributing

Report bugs and send patches on [GitHub][issues].

## Credits and license

Nubbe is an independent fork of [soju] by Simon Ser and the soju contributors,
not affiliated with or endorsed by the soju project (see NOTICE). AGPLv3, see
LICENSE.

Copyright (C) 2020 The soju Contributors

[soju]: https://codeberg.org/emersion/soju
[Getting started]: https://klppl.github.io/nubbe/getting-started
[releases page]: https://github.com/klppl/nubbe/releases
[issues]: https://github.com/klppl/nubbe/issues
