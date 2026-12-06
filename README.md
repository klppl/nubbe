# [Nubbe]

Nubbe is an IRC bouncer forked from soju, aiming to be a more flexible,
admin-friendly bouncer in the spirit of ZNC while keeping soju's modern core:
[IRCv3], multiple users, multiple networks, chat history playback, detached
channels and SQLite/PostgreSQL storage. Nubbe connects to upstream IRC servers
on behalf of the user to provide extra functionality.

## Usage

* [Getting started]
* [Man page]
* [User-contributed resources]

## Building and installing

Dependencies:

- Go
- BSD or GNU make
- a C89 compiler (optional, for SQLite)
- scdoc (optional, for man pages)

For end users, a `Makefile` is provided:

    make
    sudo make install

This builds and installs `nubbed` (the daemon), `nubbectl` and `nubbedb`.

For development, you can use `go run ./cmd/nubbed` as usual. See the
[development setup] page.

To link with the system libsqlite3, set `GOFLAGS="-tags=libsqlite3"`. To disable
SQLite support, set `GOFLAGS="-tags=nosqlite"`. To use an alternative SQLite
library that does not require CGO, set `GOFLAGS="-tags=moderncsqlite"`. To
build with PAM authentication support, set `GOFLAGS="-tags=pam"`.

## Contributing

Send patches and report bugs on [GitHub][issue tracker].

## Credits

Nubbe is an independent fork of [soju] by Simon Ser (emersion) and the soju
contributors. It is not affiliated with or endorsed by the upstream soju
project. See NOTICE.

## License

AGPLv3, see LICENSE.

Copyright (C) 2020 The soju Contributors

[Nubbe]: https://github.com/klppl/nubbe
[soju]: https://codeberg.org/emersion/soju
[Getting started]: doc/getting-started.md
[Man page]: doc/nubbed.1.scd
[User-contributed resources]: contrib/README.md
[development setup]: doc/dev-setup.md
[issue tracker]: https://github.com/klppl/nubbe/issues
[IRCv3]: https://ircv3.net/
