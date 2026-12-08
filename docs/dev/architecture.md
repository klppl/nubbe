---
title: "Architecture"
parent: Development
nav_order: 1
---

# Nubbe architecture

Nubbe manages two types of connections:

- Upstream connections: Nubbe maintains persistent connections to
  user-configured IRC servers
- Downstream connections: Nubbe accepts connections from IRC clients

On startup, Nubbe will iterate over the list of networks stored in the database
and try to open an upstream connection for each network.

## Ring buffer

In order to correctly send history to each downstream client, Nubbe maintains
for each upstream channel a single-producer multiple-consumer ring buffer. The
network's upstream connection produces messages and multiple downstream
connections consume these messages. Each downstream client may have a different
cursor in the history: for instance a client may be 10 messages late while
another has consumed all pending messages.

## Goroutines

Each type of connection has two dedicated goroutines: the first one reads
incoming messages, the second one writes outgoing messages.

Each user has a dedicated goroutine responsible for dispatching all messages.
It communicates via channels with the per-connection reader and writer
goroutines. This allows to keep the dispatching logic simple (by avoiding any
race condition or inconsistent state) and to rate-limit each user.

The user dispatcher goroutine receives from the `user.events` channel. Upstream
and downstream message handlers are called from this goroutine, thus they can
safely access both upstream and downstream state.

Reader goroutines parse with `xirc.Reader` and `xirc.ParseMessage`, never with
`irc.NewConn` or `irc.ParseMessage` directly: irc.v4 panics on a line made only
of tags, and its reader has no line length limit. Client lines are capped at
`xirc.MaxClientLineLength`, server lines at `xirc.MaxServerLineLength`.

## Upstream SASL

`database.SASL.Mechanism` is `PLAIN`, `SCRAM-SHA-256`, `SCRAM-SHA-512` or
`EXTERNAL`. PLAIN and SCRAM share the `Plain` username and password columns:
SCRAM needs the password, since the server sends the salt and iteration count
at each login. `xirc.SCRAMClient` implements go-sasl's `sasl.Client` (RFC 5802
and 7677, no channel binding, at most 2^20 PBKDF2 iterations) and checks the
server signature. SASL is only attempted when the server lists the configured
mechanism; there is no fallback to PLAIN. NickServ auto-save keeps a SCRAM
mechanism and updates its credentials.

## Chat history references

`CHATHISTORY` bounds are `timestamp=` or `msgid=`, advertised as
`MSGREFTYPES=timestamp,msgid` when the store implements
`msgstore.MsgIDStore`. A msgid is resolved to its stored message
(`FindMsgID`), then `msgstore.LoadBefore`/`LoadAfter` query by its time,
widened by 1 ms and up to 64 extra rows, and cut at the referenced message, so
other messages with the same timestamp are kept on the right side. AROUND with
a msgid includes the referenced message. An unknown msgid is
`FAIL CHATHISTORY INVALID_PARAMS`.

- `db`: the IRC server's `msgid` tag, found with `MessageOptions.MsgID` (a
  substring match on `raw` scoped to the target, newest first; no index).
- `fs`: ZNC-format logs have no tags. History lines get a store-local msgid
  (date and byte offset of the line, the same ID `Append` returns), and only
  those resolve.
- `memory`: no chat history.

## ZNC playback

`internal/bouncer/playback.go`. `znc.in/playback` is advertised with
`draft/chathistory` (db and fs stores). With it, `welcome` skips the
delivery-receipt backlog; PRIVMSG to `*playback` never reaches the IRC
server. `PLAY` lists targets whose latest message is after `from`
(`ListTargets`), filters them by mask, and sends each one's latest
`backlogLimit` messages in `(from, to)` in a `chathistory` batch.

## SQLite message history

SQLite message IDs are monotonic across retention purges. On upgrade, the
message table keeps its existing row IDs, and the allocator starts above both
the retained rows and any higher persisted database replay cursors.
