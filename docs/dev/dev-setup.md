---
title: "Development setup"
parent: Development
nav_order: 2
---

# Development setup

Nubbe can be run as usual the same way as any other Go program via `go run`. To
create an admin user and start the `nubbed` daemon on port 6667 (for
unencrypted local connections):

    go run ./cmd/nubbedb create-user <nubbe username> -admin
    go run ./cmd/nubbed -listen irc://localhost

By default this uses a SQLite database at `./nubbe.db`, which requires CGO. To
build without CGO, pass `-tags moderncsqlite`:

    CGO_ENABLED=0 go run -tags moderncsqlite ./cmd/nubbed -listen irc://localhost

A custom config file can be used by passing `-config`, for instance to enable
a [pprof] server:

    listen irc://localhost
    listen http+pprof://localhost:8101

Tests which require PostgreSQL are skipped unless the `NUBBE_TEST_POSTGRES`
environment variable is set to a PostgreSQL connection string.

[pprof]: https://pkg.go.dev/net/http/pprof
