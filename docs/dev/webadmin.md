---
title: "Web admin and admin API"
parent: Development
nav_order: 4
---

# Nubbe web admin

Nubbe includes a self-contained, server-rendered web administration interface
implemented in package `github.com/klppl/nubbe/webadmin` on top of the
transport-neutral `github.com/klppl/nubbe/adminapi` contract.

## What it provides

- **Dashboard (`/`)**: displays daemon identity, version, uptime, and live
  per-user / per-network upstream connection state. The status table polls
  `/fragments/status` every 5 seconds using vendored htmx 2.0.4 (no external
  CDN or JavaScript build step).
- **User management (`/users`)** *(admins only)*: list, create, edit, and
  delete Nubbe user accounts, including nick, realname, password, admin flag,
  enabled state, and per-user `MaxNetworks` limit (`-1` for server default).
- **Self-service account editing (`/users/{username}/edit`)**: non-admin users
  can update their own nick, realname, and password without access to admin,
  enabled, or `MaxNetworks` fields.
- **Network management (`/users/{username}/networks`)**: list, create, edit,
  and delete upstream IRC networks (address, identity, server password,
  per-line connect commands, CertFP, auto-away, enabled state, and an
  explicitly warned `TLSInsecureSkipVerify` toggle).
- **Channel management (`/users/{username}/networks/{id}/channels`)**: see
  *Channels* below.
- **Plugins (`/users/{username}/plugins`, `/users/{username}/networks/{id}/plugins`)**:
  see *Plugins* below.
- **Daemon logs (`/logs`)** *(admins only)*: view recent structured logs with
  minimum level filtering (`DEBUG`, `INFO`, `WARN`, `ERROR`) and htmx refresh.
- **Server operations (`/server`)** *(admins only)*: tabbed overview of daemon
  operations corresponding to ZNC's global settings, modules, traffic, and
  broadcast pages:
  - **Info (`/server`)**: edit the title, MOTD and max networks per user.
    Overrides are stored in the database and take effect immediately. Each
    setting shows its source and can be reset to the current file value.
    Listeners, TLS configuration, database and message-store settings are
    read-only. Authentication and upstream TLS policy also follow the file.
  - **Plugins (`/server/plugins`)**: browse compiled-in modules, confirm loads
    and unloads, and edit options for admin-managed modules. Modules loaded
    from the configuration file are read-only and take precedence over a
    database entry with the same name.
  - **Plugin page (`/server/plugins/{name}`)**: the plugin's server-wide
    panels and actions (see *Plugin panels and actions* below).
  - **Traffic (`/server/traffic`)**: per-user totals and per-network upstream
    IRC byte and message counters (human-readable sizes) measured since each
    network's current upstream connection was established, with user filtering
    and htmx refresh (`/fragments/server/traffic`). Disconnected or disabled
    networks report zero counters.
  - **Broadcast (`/server/broadcast`)**: sends a bouncer-wide `NOTICE` from
    BouncerServ to every connected downstream IRC client across all users
    (sharing the same core path as BouncerServ `server notice`), protected by
    CSRF tokens and displaying a confirmation banner after delivery.

  The same operations are exposed over the `unix+adminapi://` JSON API
  (`GET /v1/server/info`, `GET /v1/server/plugins`,
  `GET /v1/server/traffic[?username=]`, `POST /v1/server/broadcast`) and via
  `nubbectl api server info|plugins|traffic|broadcast`.

### Server plugin and setting commands

| Method | Path | Purpose |
| --- | --- | --- |
| GET | `/v1/server/plugins/catalog` | List compiled-in plugins and effective configuration |
| POST | `/v1/server/plugins` | Load with `{"name":"highlight","config":{"keyword":["alert"]}}` |
| PUT | `/v1/server/plugins/{name}` | Replace options with a JSON object mapping keys to arrays of strings |
| DELETE | `/v1/server/plugins/{name}` | Unload an admin-managed plugin |
| GET | `/v1/server/settings` | List editable settings with effective values and sources |
| PUT | `/v1/server/settings/{key}` | Set an override with `{"value":"..."}` |
| DELETE | `/v1/server/settings/{key}` | Reset a setting to the config file |

Use `nubbectl api server plugin list|load|unload|config` with `-config FILE`
to read plugin options in scfg format. For example, run
`nubbectl api server plugin load highlight -config highlight.scfg`.
Use `nubbectl api server settings show|set|reset` with the keys `title`,
`motd` and `max-user-networks`. The limit applies when users add networks.
A value of `-1` allows unlimited networks. Settings that affect who can
authenticate or connect insecurely require configuration-file changes.

## Channels

Each network has a channel list, linked from the networks list and the
network edit page (like ZNC's per-network channel list):

- A table of saved channels with their live state: *joined* / *not joined*
  and *detached* badges, topic and member count. It refreshes every 10
  seconds via htmx (`/fragments/users/{username}/networks/{id}/channels`).
- An add form (name, optional key, join detached). The channel is saved and
  joined right away if the network is connected, otherwise on the next
  connection. Names are validated like client JOINs (channel prefix from the
  server's `CHANTYPES`, or `#&+!` when disconnected) and matched with the
  network's casemapping.
- An edit page for the channel key, detached state, the
  *relay detached* / *reattach on* / *detach on* message filters
  (`default`, `none`, `highlight`, `message`) and the *detach after*
  duration (Go duration syntax, e.g. `30m`, `0` to disable).
- Quick *Detach* / *Attach* buttons, which take effect immediately for
  connected clients, and *Delete*, which parts the channel.

Saved channel keys are never echoed back: pages only show that a key is set,
and the edit form keeps the key unless a new one is entered or *Clear* is
checked.

The same operations are available as BouncerServ `channel status|create|update|delete`
(which go through the same code), as JSON API routes on the admin socket and
as `nubbectl api channel list|show|create|update|delete`:

| Method | Path | |
| --- | --- | --- |
| `GET` | `/v1/users/{u}/networks/{id}/channels` | list with live state |
| `POST` | `/v1/users/{u}/networks/{id}/channels` | create: `{"name": "#chan", "key": "…", "detached": false, "relay_detached": "default", "reattach_on": "default", "detach_on": "default", "detach_after": "30m"}` (all but `name` optional) |
| `GET` | `/v1/users/{u}/networks/{id}/channels/{name}` | show |
| `PATCH` | `/v1/users/{u}/networks/{id}/channels/{name}` | update, same optional fields |
| `DELETE` | `/v1/users/{u}/networks/{id}/channels/{name}` | part and forget |

Channel names in paths must be URL-escaped (`#chan` is `%23chan`). Responses
report `has_key` instead of the key. Channels of users that are in the
database but not loaded by the running bouncer can be listed but not changed.

## Plugins

The *Plugins* page (top navigation, and linked from the account page) lists
the plugins loaded on the server for the user's networks as a whole; each
network has its own page, linked from the network edit page, like ZNC's user
and network modules. One card per plugin shows its description, its effective
state and a selector: *inherit* (the plugin default for the user-wide page,
the user-wide choice for a network page), *enabled* or *disabled*.

Below it, a form generated from the plugin's declared settings of that scope:
text and number inputs, a checkbox for booleans, a select for choices (with a
*Default* entry), a textarea for lists (one entry per line) and a password
input for secrets. Secrets are never sent back to the browser: the page only
shows whether one is set, an empty field keeps the stored value and *Clear*
removes it. Untouched fields are not stored, so settings keep following the
plugin defaults until changed.

The same operations are available as BouncerServ `plugin
list|show|enable|disable|inherit|set|reset`, as `nubbectl api plugin
list|enable|disable|inherit|set`, and in the JSON API:

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/v1/users/{u}/plugins[?network=ID]` | plugins with effective state, override and settings of the scope |
| `PUT` | `/v1/users/{u}/plugins/{name}/enabled[?network=ID]` | `{"enabled": true}`, `false` or `null` (inherit) |
| `PATCH` | `/v1/users/{u}/plugins/{name}/settings[?network=ID]` | `{"key": "value", ...}`; `""` resets; all or none are stored |

Secret settings are returned with an empty `value` and `is_set`. When no
plugins are loaded, the API answers `400 invalid` and the page says so.

The admin *Users* list links each user's *Plugins* page, and the networks
list each network's.

### Plugin panels and actions

Plugins implementing `PanelProvider` / `ActionProvider` (see
[plugins.md](plugin-api.md)) get ZNC-style module pages without any template of
their own. On each enabled plugin's card, below its settings:

- **Panels** are read-only tables (*Empty* text when there are no rows).
  Row buttons are small POST forms carrying the row's preset values.
- **Actions** are forms generated from the action's fields, typed like the
  settings form; secret fields are never prefilled. *Danger* actions use a
  red button.
- **Confirmation**: there are no JavaScript dialogs under the strict CSP.
  Action forms carry a required "confirm" checkbox showing the plugin's
  *Confirm* text; row buttons of such actions open a confirmation page that
  re-posts the preset values (never secret ones). The server rejects an
  unconfirmed run either way.
- After a run, the browser is redirected back to the card with the result
  (or the error) as a one-shot message kept server-side per session, never
  in the URL.

Server-wide panels and actions are on the admin-only page
`/server/plugins/{name}`. Non-admins only see and run their own user and
network scopes; every POST needs the session's CSRF token.

The same is available as BouncerServ `plugin ui|run` (with `-server` for
admins; actions with a confirmation need `-yes`), as `nubbectl api plugin
ui|run`, and in the JSON API:

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/v1/plugins/{name}/ui` | server-wide panels and actions |
| `POST` | `/v1/plugins/{name}/actions/{action}` | run a server-wide action: `{"field": "value", ...}` → `{"message": "..."}` |
| `GET` | `/v1/users/{u}/plugins/{name}/ui[?network=ID]` | panels and actions of the user or network scope |
| `POST` | `/v1/users/{u}/plugins/{name}/actions/{action}[?network=ID]` | run an action of that scope |

Disabled plugins answer `400 invalid`; unknown plugins and actions `404`;
invalid field values and plugin failures `400` with the plugin's message.

## Security model

- **Disabled by default**: the web admin interface is only exposed when an
  explicit admin listener is configured (see *Configuration* below).
- **Sessions**: backed by an in-memory store keyed by 32-byte `crypto/rand`
  tokens with configurable TTL (default `12h`). Session cookies are set with
  `HttpOnly`, `SameSite=Strict`, `Path=<BasePath>`, and `Secure` when
  `Options.SecureCookies` is enabled (required on TLS listeners). Session IDs
  are rotated on login and destroyed server-side on logout. Every authenticated
  request re-fetches the user from `adminapi.Service` and checks its account ID,
  credential digest, and in-memory session generation. Password changes,
  account disablement, and deletion revoke that account’s sessions. Permission
  checks use the current admin flag.
- **CSRF and cross-origin protection**:
  - Every state-changing request (`POST`, `PUT`, `PATCH`, `DELETE`) requires a
    valid CSRF token matched in constant time via hidden `csrf_token` form
    field or `X-CSRF-Token` header (`hx-headers` on `<body>` supplies it
    automatically for htmx requests). Missing or mismatched tokens return
    `403 Forbidden`.
  - Requests carrying an `Origin` header whose host does not match the request
    `Host` (including `Origin: null`) are rejected with `403 Forbidden`.
- **Login rate limiting**: failed login attempts are rate-limited per remote
  IP and per username (10 attempts per 5 minutes each), returning
  `429 Too Many Requests` before invoking password verification.
- **Authorization**: enforced server-side on every route. Admins may manage
  all users, networks, and daemon logs; non-admins can only view and edit
  their own user profile (non-privileged fields) and their own networks, and
  only see their own status on the dashboard.
- **Defense-in-depth headers**: all responses include
  `Content-Security-Policy: default-src 'self'`, `X-Frame-Options: DENY`,
  `X-Content-Type-Options: nosniff`, and `Referrer-Policy: same-origin`.
  Templates rely solely on `html/template` auto-escaping with no inline
  `<script>` tags or inline styles (`htmx.config.includeIndicatorStyles=false`).
  Saved network passwords are never echoed back into edit forms.

The admin service serializes demotions and disables with the last enabled
administrator check. A deletion reserves the account before stopping its user
goroutine, so simultaneous removals cannot count that administrator.

## Configuration

`nubbed` exposes the web admin through `listen` directives (see
`nubbed(1)`):

```scfg
# Plaintext HTTP, only allowed on loopback addresses (default port 8080):
listen http+admin://localhost:8080

# HTTPS reusing the server's `tls` certificate (default port 8443):
listen https+admin://0.0.0.0:8443

# Plaintext HTTP on a Unix socket, for a TLS-terminating reverse proxy:
listen http+admin+unix:///run/nubbe/webadmin.sock

# Plaintext HTTP on any address, for a TLS-terminating proxy on another
# host or container (e.g. Cloudflare Tunnel, see contrib/cloudflare-tunnel.md):
listen http+admin+insecure://0.0.0.0:8080
```

Unless one of these listeners is configured, the web admin UI is completely
disabled. `http+admin://` refuses non-loopback hosts so credentials and
session cookies are not sent unencrypted over the network; remote exposure
should use `https+admin://` or a reverse proxy in front of a loopback or Unix
socket listener. `SecureCookies` is enabled for `https+admin://`, `http+admin+insecure://` and
`http+admin+unix://` (the proxy must serve HTTPS and preserve the `Host`
header, which the Origin check compares against). When the proxy's address is
listed in `accept-proxy-ip` (or `accept-proxy-unix` is enabled), the client IP
used for rate limiting is taken from the last `X-Forwarded-For` entry.

Logins are checked against the configured `auth` backend, and the account must
exist in the database and be enabled. Admin rights come from the user's admin
flag (`user update <name> -admin true`, or `nubbedb create-user -admin`);
non-admins can only manage their own account and networks.

The core implementation of `adminapi.Service` lives in `internal/bouncer/admin_service.go`.
Reads of live state and changes to running users are executed on the user's
goroutine through an `eventUserCall`; users that are not loaded are served
from the database.

## Network authentication and device certificates

Open a network's **Edit → Authentication** page to see its SASL mechanism, set
a username and password for PLAIN, SCRAM-SHA-256 or SCRAM-SHA-512, or clear the configuration with **Reset SASL**. The client
certificate form enables SASL EXTERNAL and displays SHA-1, SHA-256, and SHA-512
fingerprints. Register the fingerprint your IRC network supports with NickServ.
Generating a new certificate replaces the stored certificate. SASL changes take
effect on the next upstream connection. Select **Reconnect** on the networks
page to start that connection immediately for an enabled network.

Open **Account → Device certificates** to review certificates registered for
logging in to Nubbe and delete certificates you no longer use. Administrators
can also reach these pages from another user's account or network settings.

The Unix-socket API provides these routes:

| Method | Path | Purpose |
|---|---|---|
| GET | `/v1/users/{u}/networks/{id}/sasl` | Read the mechanism, username (`plain_username`, also for SCRAM), and certificate status |
| PUT | `/v1/users/{u}/networks/{id}/sasl` | Set JSON fields `username` and `password`, and optionally `mechanism`: `PLAIN` (default), `SCRAM-SHA-256` or `SCRAM-SHA-512` |
| DELETE | `/v1/users/{u}/networks/{id}/sasl` | Clear the SASL configuration |
| GET | `/v1/users/{u}/networks/{id}/cert` | Read stored certificate fingerprints |
| POST | `/v1/users/{u}/networks/{id}/cert` | Generate a certificate with optional JSON fields `key_type` and `bits` |
| POST | `/v1/users/{u}/networks/{id}/reconnect` | Reconnect an enabled network |
| GET | `/v1/users/{u}/device-certificates` | List a user's registered devices |
| DELETE | `/v1/users/{u}/device-certificates/{id}` | Delete a device certificate by ID |

`adminapi.CertRotationService` adds import and staged rotation. The pending
certificate and key are stored in the `sasl_external_pending_cert` and
`sasl_external_pending_key` columns of `Network`, read and written only by
`Database.GetPendingNetworkCert` and `StorePendingNetworkCert` (not by
`ListNetworks`/`StoreNetwork`), so they never reach the upstream connection
until `ActivateNetworkCert` swaps them with the active pair. Imports go
through `certfp.ParsePEM` (`tls.X509KeyPair`, stored as DER and PKCS#8).

| Method | Path | Purpose |
|---|---|---|
| GET | `/v1/users/{u}/networks/{id}/certs` | Active and pending certificate info |
| POST | `/v1/users/{u}/networks/{id}/certs/import` | Import `pem`, optionally as `pending` |
| POST | `/v1/users/{u}/networks/{id}/certs/stage` | Generate a pending certificate (`key_type`, `bits`) |
| POST | `/v1/users/{u}/networks/{id}/certs/activate` | Swap pending and active |
| DELETE | `/v1/users/{u}/networks/{id}/certs/pending` | Delete the pending certificate |

Use an empty JSON object for certificate defaults (RSA, 3072 bits). The other
key types are `ecdsa` and `ed25519`. Responses expose status, fingerprints, and
device metadata without returning SASL passwords or private keys.

```sh
nubbectl api sasl status alice 1
nubbectl api sasl set-plain alice 1 nickserv-account
nubbectl api sasl set-scram alice 1 nickserv-account -sha512
nubbectl api sasl reset alice 1
nubbectl api cert generate alice 1 -key-type ed25519
nubbectl api cert fingerprint alice 1 -o json
nubbectl api network reconnect alice 1
nubbectl api device-cert list alice
nubbectl api device-cert delete alice 7
```

`sasl set-plain` and `sasl set-scram` prompt for the password. Use `-password-stdin` when calling it
from a script. All of these commands accept `-o json`.

## Local dev preview

You can preview the UI against an in-memory backend without running `nubbed`:

```sh
go run ./webadmin/cmd/webadmin-preview -password <admin-password>
```

By default it listens on `127.0.0.1:8099` with an `admin` account and sample
users, networks, and log entries.

## Traffic inspector

`adminapi.InspectorService.InspectTraffic` returns a channel of
`adminapi.TrafficLine`. In the core (`internal/bouncer/inspector.go`) every
`conn` has an `inspectSource` (user, network, side, downstream ID), set when
an upstream connection is created and when a downstream is welcomed. The
reader and writer call `conn.inspect`, which returns after one atomic load
when no inspector is open. Otherwise the line is redacted once with
`xirc.RedactMessage` and offered to each matching watcher without blocking;
a full buffer (512 lines) counts drops, reported in the next line's
`dropped`.

The web page (`webadmin/inspector.go`, `static/traffic.js`) uses
server-sent events and inserts lines with `textContent`. Streaming handlers
clear the listener's write deadline with `http.ResponseController`. The JSON
API streams NDJSON; `httpapi.Client.InspectTraffic` reads it without the
client's 30-second timeout.

## History

`adminapi.HistoryService` (`adminapi/history.go`) has two calls:
`ListHistoryTargets` and `QueryHistory`. Both browse (one target) and search
(`Text`/`From`, in one target or all of them, up to 200) load pages through
`msgstore.HistoryPager.LoadPage` per target and merge by (time, target,
sequence number). The core reads the store on the user goroutine
(`internal/bouncer/admin_service_history.go`), like `CHATHISTORY`. The memory store
returns `ErrHistoryUnavailable`.

Paging uses a stable cursor, never a bare time, so messages that share a
timestamp are not skipped at a page boundary. `msgstore.PageCursor` is a time
plus a sequence number: the row ID in the db store
(`Database.ListMessagePage`, ordered by time then ID), the line offset in the
day file in the fs store (which only keeps seconds). Each
`HistoryMessage.Cursor` is `FormatPageCursor(cursor, target)`; a query with
`Cursor` loads what comes before it in (time, target, sequence) order. Clients
treat it as opaque. `Before` (a time) still works for jumping to a date.

`adminapi.ExportHistory` pages a query backwards through `QueryHistory` with
the oldest message's cursor and writes text or JSON; the web export,
BouncerServ `history export` and `nubbectl api history export` all use it.

Authorization differs from the other per-user pages: `canReadHistory`
allows only the account itself, never an administrator. The JSON API has no
such check because it is the operator's socket. BouncerServ `history export`
stores uploads with `fileupload.Store`, under the account's upload quota.

## Session inventory

Each embedded web listener registers its in-memory session store with the
admin service. Session IDs shown by the admin interfaces are digests of the
browser tokens. Inventory filters by the current account and credential
generation. The bouncer inspects or closes IRC connections on the owning
user goroutine.

## Browser second factor

The web login applies browser TOTP after password authentication, within the
same rate limit. Enrollment starts in a password-confirmed browser session
and expires after ten minutes. The database stores the TOTP key and hashed
recovery codes. A compare-and-update consumes a TOTP time step or recovery
code before the login issues a session. Enrollment and reset invalidate the
session generation under the same lock used for password changes.
