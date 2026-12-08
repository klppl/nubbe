---
title: fish
parent: Plugins
nav_order: 4
---

# fish

FiSH (Blowfish) encryption done in the bouncer: every client, including phones, reads and writes encrypted channels and queries without a FiSH script. Chat history stores the decrypted text.

## Turn it on

Admin: `/msg *nubbe server plugin load fish` or *Server → Plugins*. Then it's on for every user.

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `mark` | network |  | Prefix for decrypted messages, such as `"[enc] "`. |
| `encrypt-outgoing` | network | `true` | Encrypt what you send. Off keeps decryption only. |
| `accept-keyx` | network | `new-cbc` | Unsolicited `DH1080_INIT` policy: `new-cbc` (new peers, CBC only), `replace-cbc` (allow re-keying, CBC only), `any` (allow replace and ECB), or `off`. |

## Commands

Send these to `*nubbe` (`/msg *nubbe …`):

```
fish setkey [-ecb] <#chan|nick> <key>
fish delkey <#chan|nick>
fish showkey <#chan|nick>  show the full key and its mode
fish list
fish keyx <nick>           DH1080 key exchange
```

## In the web admin

Network plugin page: keys (masked), **Set key**, **Delete key** and **Key exchange**.

## Good to know

- Covers messages, notices, actions and topics. Long messages are split and encrypted per part.
- Keys are stored in the bouncer database; send key commands in a query with `*nubbe`, never in a channel.
- DH1080 and Blowfish have no authentication: treat FiSH as privacy from casual readers, not strong security.
