---
title: "qauth reference"
parent: "Plugin API"
grand_parent: Development
---

# qauth: QuakeNet Q login

QuakeNet's Q doesn't support SASL, so the bouncer logs in by messaging Q
after every (re)connect. `qauth` does that, holds channel joins until the
login (and +x) has completed, so your real host never shows in a channel, and
hides the exchange with Q from your clients and chat history.

Enable it server-wide in the config file:

```scfg
plugin qauth
```

Then each user configures it per network.

## Settings (per network)

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `username` | text | | Your Q account name. |
| `password` | secret | | Your Q password (write-only, never shown back). |
| `method` | `challenge` or `plain` | `challenge` | `challenge` uses CHALLENGEAUTH: only an HMAC of your password crosses the network. `plain` sends `AUTH <user> <password>` (only if a network blocks CHALLENGEAUTH). |
| `hide-host` | bool | `true` | Set user mode `+x` after login and wait for the server to confirm the hidden host (numeric 396, or a 3 second timeout) before joining channels. The previous key `hidehost` remains an alias. |

Login only starts when both `username` and `password` are set.

## Commands

From BouncerServ, on a connection bound to the network (or with
`-network <name>`):

- `qauth set <username> <password>`: save the account (writes the settings above).
- `qauth status`: settings (the password only as "set") and the login state.
- `qauth auth`: log in now.
- `qauth clear`: forget the account.

Run `qauth set` in a query with BouncerServ: never type a password in a channel.

## Web UI

On each network's plugin page (`ScopeNetwork`), `qauth` exposes:

- **Status** panel: shows the configured/confirmed Q account, authentication
  method, whether you are logged in (and whether `+x` is applied), and the last
  result with timestamp. The password is never shown.
- **Log in now** action: immediately starts a Q login on the connected network.

## How it works

1. On connect, joins are held and `PRIVMSG Q@CServe.quakenet.org :CHALLENGE` is sent.
2. Q answers `CHALLENGE <hex> <algorithms...>`. The response is computed as
   documented by QuakeNet (<https://www.quakenet.org/development/challengeauth>):
   `key = HEX(SHA256(lower(username) + ":" + HEX(SHA256(password[:10]))))`,
   `response = HEX(HMAC-SHA256(key, challenge))`. The username is lowercased
   with RFC 1459 casemapping (`[]\~` become `{}|^`) and the password is
   truncated to 10 characters, as Q does. HMAC-SHA-256 is preferred; HMAC-SHA-1
   and HMAC-MD5 are used if Q offers only those. LEGACY-MD5 is not supported.
3. On `You are now logged in as <account>.`, `MODE <nick> +x` is sent (with
   `hide-host`) and joins are released once the hidden host is confirmed.

On failure (wrong password, no reply within 15 seconds, no supported
algorithm), joins are released and connected clients get a BouncerServ notice.
If Q later says you are not authed, the login is retried (at most once a
minute).

## Caveats

- The password is stored like other bouncer secrets: in the database, readable
  by the server admin.
- Q is recognised by nick `Q` and host `CServe.quakenet.org`; all of Q's
  notices during the login are hidden, later ones are shown as usual.
- With the `plain` method the password crosses the network (TLS protects it
  only up to the IRC server).
