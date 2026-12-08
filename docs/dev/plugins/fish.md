---
title: "fish reference"
parent: "Plugin API"
grand_parent: Development
---

# fish

Enable FiSH in the server configuration to use the same network keys from any
client attached to Nubbe, including mobile clients.

```scfg
plugin fish
```

Run these commands in BouncerServ on the relevant network.

| Command | Effect |
| --- | --- |
| `fish setkey [-ecb] <target> <key>` | Save a 1–56 byte key for a nick or channel. CBC is the default. Quote a key that contains spaces. |
| `fish delkey <target>` | Delete the target's key. |
| `fish showkey <target>` | Display the key in the response to the requesting client. |
| `fish list` | List targets and modes on this network. |
| `fish keyx <nick>` | Begin a DH1080 key exchange in CBC mode. |

The per-network `mark` setting adds a prefix to successfully decrypted text
and defaults to empty. Set it to `"[enc] "` to mark decrypted messages.
`encrypt-outgoing` defaults to `true`. Turning it off keeps incoming decryption
active. `accept-keyx` controls unsolicited `DH1080_INIT` notices and defaults
to `new-cbc` (accept only CBC exchanges for peers without an existing key);
other values are `replace-cbc` (allow CBC re-keying), `any` (allow replacing
keys and ECB mode), and `off` (only answer exchanges you start with
`fish keyx`). All settings are available through the generic plugin controls.

## Web UI

On each network's plugin page (`ScopeNetwork`), `fish` exposes:

- **Keys** panel: lists each configured target, its cipher mode (`CBC` or `ECB`),
  and its byte length (key contents are never shown in the web UI; visible via
  `fish showkey`), with a **Delete** row action.
- **Set key** action: save a 1–56 byte key (write-only secret field) for a nick
  or channel in `cbc` or `ecb` mode.
- **Key exchange** action: start a DH1080 key exchange (CBC) with a nick.

FiSH covers PRIVMSG, NOTICE, CTCP ACTION, and topics. Private messages use the
peer's nickname. Targets use RFC 1459 case folding. Long messages are split
into independently encrypted fragments. An oversized topic is refused because
each TOPIC command replaces the previous topic. With upstream echo-message,
Nubbe decrypts the server echo. With local echo, Nubbe already has the original
plaintext.

Nubbe decrypts before delivering messages to clients and recording chat history.
Keys are stored in the bouncer database. Avoid issuing key commands while IRC
traffic debug logging or client transcript recording is active.

By default (`accept-keyx = new-cbc`), Nubbe answers valid CBC `DH1080_INIT`
notices addressed to its nick only when no key is stored for that peer, refusing
key overwrites and ECB downgrades. Incoming exchanges are rate-limited per user
and per peer. Exchange messages are hidden from clients and history, and
BouncerServ sends a confirmation. DH1080 is unauthenticated, so an intermediary
can substitute a key. FiSH's Blowfish formats also lack message authentication.

This implementation uses the requested random bytes after the NUL terminator.
Peers that only strip trailing NULs may display those padding bytes. Nubbe can
read zero-padded and random-padded messages, and accepts both `+OK` and `mcps`
prefixes.
