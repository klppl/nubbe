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

## Outgoing queues and flood protection

Each `conn` has a writer goroutine fed by two channels. `SendMessage` queues on
the normal channel (64 lines for clients, `upstreamQueueSize` = 512 for
servers); `SendPriority` queues on a small priority channel that the writer
drains first and that skips rate limiting. For upstream connections the normal
queue is paced by a `rate.Limiter` built from `upstream-flood` (the
`soju.im/SAFERATE` ISUPPORT token clears `conn.rateLimit`, an `atomic.Bool`,
and ends a pending wait). While waiting for a token, the writer still sends
priority messages: replies to server `PING` and the liveness `PING` use it, so
a long paste can't make the server time the connection out. Priority messages
bypass `UpstreamSendHook`.

## Upstream liveness

Each upstream connection has a watchdog goroutine
(`upstreamConn.watchLiveness`). It tracks when a line was last read; after
two minutes of silence it writes `PING nubbe-liveness` straight to the
connection's writer (bypassing plugins and the user goroutine), and if no
line arrives within one more minute it closes the connection. The reader then
returns `errPingTimeout`, which becomes the network error. The matching
`PONG` is not relayed to clients. See the engine docs for the engine side.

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

## SQLite message history

SQLite message IDs are monotonic across retention purges. On upgrade, the
message table keeps its existing row IDs, and the allocator starts above both
the retained rows and any higher persisted database replay cursors.

## Backup consistency

The database and external stores have separate write paths. Stop the daemon
and all other writers before taking a [coordinated snapshot](../backup).

## Filesystem history identity

SQLite and PostgreSQL persist independent history IDs for user and network
rows. The filesystem store uses these IDs while replay cursors still use
the database network ID, date and file offset. Startup moves each
unambiguous legacy directory by rename, preserving file offsets, then
records completion under the active root.

The offline `contrib/migrate-logs` importer recognizes both layouts. For the
ID-keyed layout, it needs the account and network IDs from the database used
with that history directory.
