---
title: nubbectl
nav_order: 11
---

# nubbectl

The command-line admin tool, for scripts and for the server's shell. It talks
to the daemon over local Unix sockets, so enable them in the config:

```
listen unix+admin:///run/nubbe/admin
listen unix+adminapi:///run/nubbe/adminapi
```

Anyone who can open these sockets is a full admin. They're created with
restrictive permissions; keep it that way.

## Two modes

**Chat commands**, exactly as with `/msg *nubbe` but as an admin:

```sh
nubbectl user status
nubbectl user run alex network status
```

**`api`**, a structured interface. Add `-o json` for machine-readable output:

```sh
nubbectl api status
nubbectl api server info
nubbectl api users
nubbectl api user create alex -admin               # asks for a password
nubbectl api user update alex -away-message "AFK" -away-delay 2m -away-nick "%nick%_afk" -buffextras true
nubbectl api networks alex
nubbectl api network reconnect alex 1
nubbectl api network perform list alex 1
nubbectl api network perform add alex 1 "MODE %nick% +i"
nubbectl api plugin set alex webhook format=ntfy -stdin url
nubbectl api server plugin load fish
nubbectl api server settings set motd "Welcome!"
nubbectl api logs -n 50 -level warn
nubbectl -o json api server traffic
```

`-stdin KEY` and `-password-stdin` read secrets from standard input so they
don't end up in your shell history. Password and SASL secret input via
`-password-stdin` is limited to 4,096 bytes on the first line, including
its line ending. Run `nubbectl api help` for every command.

In Docker, prefix commands with `docker exec -it nubbe`.

Network output shows whether an upstream password or connect commands are set.
On update, omit `-pass` and `-connect-command` to keep their saved values.
Repeat `-connect-command` for each command in the replacement list. Pass an
empty string to either flag to clear the corresponding value.

## JSON API

The same operations are a REST API on the `unix+adminapi` socket, for your own
tools:

```sh
curl --unix-socket /run/nubbe/adminapi http://nubbe/v1/status
```

Network responses use the boolean fields `has_pass` and
`has_connect_commands` (plus `connect_commands_redacted` with credentials
redacted) in place of the previous fields `pass` and `connect_commands`.
Network creation and update still accept `pass` and `connect_commands`, and
`POST /v1/users/{username}/networks/{id}/connect-commands` supports ordered
`add`, `remove`, `move`, `clear` and `replace` edits. Send an empty string or
empty array, respectively, to clear them.
