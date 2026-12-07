---
title: "Packaging"
parent: Development
nav_order: 8
---

# Packaging Nubbe

## Building

Using `make` is recommended for building. It produces the `nubbed`,
`nubbe-engine`, `nubbectl` and `nubbedb` binaries. The `GOFLAGS` variable can be used to customize flags
passed to Go. In particular:

- `GOFLAGS="-tags=libsqlite3"` links to the system's libsqlite3.
- `GOFLAGS="-tags=moderncsqlite"` uses a pure-Go SQLite library, allowing
  CGO-free builds (`CGO_ENABLED=0`).
- `GOFLAGS="-tags=nosqlite"` disables SQLite support.
- `GOFLAGS="-tags=pam"` enables PAM authentication. `make install` then also
  installs the PAM service file as `/etc/pam.d/nubbe`.

The `Makefile` will configure the binary with the default locations for the
config file (`/etc/nubbe/config`) and the admin Unix socket
(`/run/nubbe/admin`). These can be customized via the `SYSCONFDIR` and `RUNDIR`
variables.

## Default configuration file

`make install` will set up a default configuration file which:

- Uses a SQLite3 database in `/var/lib/nubbe/main.db`.
- Enables the admin Unix socket (required for `nubbectl`).

The default configuration file's template is stored in `config.in`.

## Binding to privileged ports

`nubbed` might need to bind to privileged ports: the built-in identd will need
to listen on port 113. On Linux, unless your service manager provides a way to
give extra capabilities to `nubbed`, the `CAP_NET_BIND_SERVICE` capability can
be assigned to the `nubbed` executable:

    setcap 'cap_net_bind_service=+ep' nubbed

## Service manager integration

`nubbed` is designed to be run as a system-wide service under a separate user
account (`nubbe` by convention).

SIGHUP can be sent to `nubbed` to reload the configuration file.

A template for systemd is available in `contrib/nubbed.service`.
