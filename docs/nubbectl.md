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

Network output shows whether an upstream password or connect commands are set,
and the SOCKS5 proxy (`-proxy`) with its password shown as `xxxxx`.
On update, omit `-pass` and `-connect-command` to keep their saved values.
Repeat `-connect-command` for each command in the replacement list. Pass an
empty string to either flag to clear the corresponding value.

## Engine sessions

`nubbectl engine` talks to the `nubbe-engine` socket directly, even while
`nubbed` is stopped:

```sh
nubbectl engine list
nubbectl engine -socket /run/nubbe-engine/engine.sock list
nubbectl engine close u1/n2 "Moving servers"
```

The list shows the engine version and looks up the running `nubbed` version
through the configured admin API socket. Use the global `-socket` option
before `engine` to override the admin API socket. If the lookup fails,
the sessions still appear and the `nubbed` version is unknown.
List JSON is an object containing `engine_version`, `nubbed_version`,
`sessions`, and an optional `version_note`.

`nubbectl api server info` shows both versions and the same update note when
the engine is older. In its JSON output, see `version`, `engine.version`,
and `engine.version_note`.

See [Restart without disconnecting](engine#inspecting-sessions).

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

Network status has `last_connect` once the network has connected since
`nubbed` started: `engine` (through `nubbe-engine`), `resumed`, `replayed`
(buffered lines), `recovered` (saved messages recovered after the engine lost
the connection), `gap` (messages may have been missed), `detached_at`, `at`
and a readable `summary`.

`proxy` is the SOCKS5 proxy URL (`socks5://[user:pass@]host:port`, empty for
a direct connection). Responses redact its password as `xxxxx`; sending the
redacted value back in an update keeps the stored password.

## Account sessions

Run `nubbectl api user sessions <name>` to list sessions and
`nubbectl api user revoke-session <name> <session-id|all>` to revoke them.
The JSON API uses `GET /v1/users/{username}/sessions` and
`DELETE /v1/users/{username}/sessions/{session}`. Use `all` as the session
ID for bulk revocation. The DELETE response contains a `revoked` count.
A password update through the API disconnects existing IRC and browser
sessions. The optional CLI flag `-revoke-all-sessions` and JSON field
`revoke_all_sessions` explicitly request this when changing the password.

## Client certificate rotation

```sh
nubbectl api cert import alex 1 < client.pem           # use an existing CertFP identity
nubbectl api cert stage alex 1 -key-type ed25519       # new pending certificate
nubbectl api cert status alex 1                        # active and pending fingerprints
nubbectl api cert activate alex 1                      # switch; run again to roll back
nubbectl api cert discard alex 1                       # delete the pending one
```

`import` reads a PEM with the certificate and its unencrypted private key
from stdin; `-pending` stages it instead of using it right away. The JSON
routes are under `/v1/users/{username}/networks/{id}/certs`: `GET` for the
status (`active` and `pending`, each with `sha1`, `sha256`, `sha512`,
`subject` and `not_after`), `POST …/import` (`{"pem": …, "pending": true}`),
`POST …/stage` (`key_type`, `bits`), `POST …/activate` and
`DELETE …/pending`.

## Traffic inspector

`nubbectl api traffic <user> [-network ID]` prints a user's live IRC traffic,
redacted like the [web admin inspector](web-admin#traffic-inspector), until
you press Ctrl-C. `-o json` prints one JSON object per line. The endpoint is
`GET /v1/users/{username}/traffic[?network=ID]`, which streams
newline-delimited JSON with the fields `time`, `network_id`, `side`
(`upstream` or `downstream`), `conn`, `dir` (`in` or `out`), `line` and
`dropped`.

## History

Read an account's stored history from the operator socket:

```sh
nubbectl api history targets alex 1
nubbectl api history show alex 1 '#nubbe' -limit 50 -before 2026-12-01T10:00:00Z
nubbectl api history search alex 1 -in '#nubbe' -from bob deploy
nubbectl api history export alex 1 '#nubbe' -format json > nubbe.json
```

`show` and `search` return up to 1,000 messages, oldest first; `export` pages
through up to 50,000. The JSON endpoints are
`GET /v1/users/{username}/networks/{id}/history/targets` and
`GET /v1/users/{username}/networks/{id}/history` with the query parameters
`target`, `text`, `from`, `before`, `after` (RFC 3339), `cursor` and `limit`.
Without `text` and `from`, `target` is required and the call returns the
newest messages before `before`.

Each message has an opaque `cursor`. To page back, pass the oldest message's
cursor as `cursor` (or `-cursor`). Unlike `before`, it never skips messages
that share a timestamp. After a full page in text output, `show` and `search`
print the next cursor on standard error.

## Uploads

- `nubbectl api user uploads <name>` lists the account's filesystem uploads,
  size and quota. The JSON endpoint is `GET /v1/users/{username}/uploads`.
- `nubbectl api user delete-upload <name> <upload-id>` removes one upload.
  The JSON endpoint is `DELETE /v1/users/{username}/uploads/{upload}`.
- `nubbectl api server uploads` shows total filesystem usage and quota.
  The JSON endpoint is `GET /v1/server/uploads`.

### History usage and retention

Use `nubbectl api server history-usage -expiry 30d` to preview a proposed
server-wide policy, or `nubbectl api user history-usage <name> -expiry 30d`
to inspect one account. Omit `-expiry` to preview the configured policy, or
pass `-expiry 0` to preview disabling expiry. The equivalent JSON routes are
`GET /v1/server/history-usage` and `GET /v1/users/{username}/history-usage`,
with optional `?expiry=30d`.

### Administrative audit log

`nubbectl api server audit [-limit n]` shows recent administrative changes.
The equivalent JSON route is `GET /v1/server/audit?limit=n`. The default limit
is 100 entries. On supported platforms, Unix-socket entries include the
operator's peer UID.

`nubbectl api user reset-totp <name>` removes the account's web admin
authenticator and recovery codes and revokes browser sessions. The JSON
equivalent is `DELETE /v1/users/{username}/browser-totp`.

### App passwords

- `nubbectl api user create-app-password <name> <device-name>` prints the
  generated credential once.
- `nubbectl api user app-passwords <name>` lists device names and IDs.
- `nubbectl api user revoke-app-password <name> <id>` invalidates the app
  password and disconnects its IRC sessions.

On the Unix JSON API, list or create credentials with
`GET /v1/users/{username}/app-passwords` and
`POST /v1/users/{username}/app-passwords` (body `{"name":"phone"}`).
Delete one with `DELETE /v1/users/{username}/app-passwords/{id}`.
The existing `POST /v1/authenticate` accepts app passwords for verification.

### Account configuration

```sh
nubbectl api user export-config alice > alice.json
nubbectl api user import-config alice-copy alice.json -dry-run
nubbectl api user import-config alice-copy alice.json
```

The versioned JSON contains networks, saved channels, plugin settings, and
away settings. Add `-include-secrets` to both export and import for channel
keys, network PASS and SASL credentials, proxy authentication, perform
commands, and secret or unclassified plugin settings. Store that document
as a credential. Account passwords, app passwords, authenticators, plugin
runtime data, and chat history are outside the format.

Import adds networks and settings to an existing account. It rejects
conflicts and applies the entire document in one transaction. Use `-` for
stdin in place of a filename.

The Unix API uses `GET /v1/users/{username}/config` (optional
`?include_secrets=true`) and `POST /v1/users/{username}/config`. Send an
import as `{"config": {...}, "dry_run": true, "include_secrets": false}`.
