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

SQLite and PostgreSQL index IRC `msgid` tags by message target. The schema
upgrade extracts tags from stored IRC lines in batches. PostgreSQL uses a
fixed-size digest in its index and compares the full tag for equality.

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
  (network ID, target, date and byte offset of the line, the same ID
  `Append` returns), and only those resolve. They are found through the
  network's `HistoryID` directory, so they survive network renames.
- `memory`: no chat history.

## Upstream STS

`internal/bouncer/sts.go`. `upstreamConn.sts` records the host, port and
whether the connection is TLS. `handleSTS` runs after the full `CAP LS` (and
on `CAP NEW`): over plain text a `port=` value is kept in memory
(`network.stsUpgrade`, never stored, as the spec requires) and the connection
ends with `stsUpgradeError`, which `network.run` treats as an immediate
reconnect without backoff. Over TLS a `duration=` value is stored with
`Database.StoreNetworkSTS` (Network `sts_host`, `sts_port`, `sts_expires_at`;
`duration=0` clears it) and refreshed on each connection. Before dialing an
`irc+insecure://` network, `connectToUpstreamRecord` asks
`network.stsUpgradePort` and, if a policy applies to the host, dials it as
`ircs://host:port` with the network's normal TLS options. The
`upstream-insecure` check at connect time judges that TLS address, so a
`deny` policy lets an upgraded network connect; saving or creating an
`irc+insecure://` network is still judged by its address.

## Channel renames

`internal/bouncer/channel_rename.go` handles an upstream `RENAME` (the
`draft/channel-rename` capability is requested upstream and passed through
to clients). It re-keys `upstreamConn.channels` and `network.channels`,
stores the saved channel (same row ID, new name) and moves history through
the optional `msgstore.TargetRenamer`: the db store calls
`Database.RenameMessageTarget` (message target, read and delivery receipts;
merged into the new name when it has rows), the fs store moves the target
directory. Clients without the capability get `PART` + self `JOIN` +
`forwardChannel`. A channel's auto-detach timer captures its name when
armed, so a rename re-arms it.

## Multiline messages

`internal/bouncer/multiline.go`. `draft/multiline` is requested upstream and
offered to clients with the limits Nubbe enforces: the upstream's
`max-bytes`, and its `max-lines` capped at 100 (before registration,
`max-bytes=4096`, corrected by `CAP NEW`/`DEL` once the network is known).
A client batch goes upstream through the normal paced queue, in order (a
priority PONG may come between its lines). A batch that doesn't fit in the
queue's free room is refused with `FAIL BATCH MULTILINE_INVALID` rather than
blocking the user goroutine and losing its closing `BATCH`.

- Upstream to clients: lines of an upstream `draft/multiline` batch run the
  normal PRIVMSG path (plugins, highlights, detach; one push per message) up to
  `produce`, where `collectMultiline` buffers them. `BATCH -` calls
  `endMultiline`, which tags the lines and calls `produceMultiline`: one
  `appendLog` per line, then `sendMultiline` per client (a batch, or the
  fallback lines). Labels: the multiline batch's label is answered on the
  client's opening `BATCH`, or inside the forwarded `labeled-response` batch.
- Clients to upstream: `handleMultilineInput` (before plugin dispatch) buffers
  the client's batch and checks command, target, blank/concat rules and the
  limits (`FAIL BATCH MULTILINE_*`). `flushMultilineInput` runs outgoing
  plugins per line, then sends one upstream batch, or separate lines when the
  upstream lacks the cap or the target is BouncerServ, `*playback` or
  NickServ. Without upstream `echo-message`, Nubbe produces the echo.
- Storage: one row per line. Every line carries the internal tag
  `nubbe.im/multiline=<index>/<count>/<group id>` (group id: the batch msgid,
  or random); only line 0 keeps the msgid. `sendHistory` (CHATHISTORY,
  backlog, `*playback`) regroups complete, consecutive groups; anything else,
  such as a group cut by the query limit, goes out as fallback lines. The tag
  never reaches clients (search strips it). The fs store keeps no tags and
  skips blank lines.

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

## History usage and expiry preview

The admin service reports per-network payload bytes and message counts. The
database query uses the same strict timestamp cutoff as pruning. Filesystem
history uses the same date-file walker and compares calendar days, including
logs for deleted accounts and networks in server-wide totals. The memory
store takes its snapshot on the user goroutine and reports serialized payload
size. Memory retention follows ring capacity.

## Administrative audit log

The shared administration service writes audit entries after successful
mutations. The web and IRC callers supply an authenticated account, and the
Unix JSON server identifies the caller using peer credentials where available.
Entries store the action and target without command payloads or setting values.
History exports are recorded once per export: `adminapi.ExportHistory` sets
`HistoryQuery.Export` (`export=1` on the JSON API), and `QueryHistory`
records `history.export` for the first page, the one without a cursor.
Authentication and authorization remain independent of the audit database
insert. Failed inserts are reported to the daemon log. The daemon expires
entries on startup and daily afterward.

## App passwords

Nubbe stores a SHA-256 digest of each random app password and associates its
public ID with admitted IRC sessions. It rechecks the credential on the user
goroutine before admission. Revocation deletes the credential and closes
matching sessions on that same goroutine. App-authenticated connections
can manage their normal IRC networks, but lack IRC admin permissions and
cannot change the account password, create replacement credentials or delete
the account. Browser authentication uses the account password.

## Account configuration transfer

Version 1 uses a portable JSON document with settings scoped by their
position inside the account or a network. It omits local database IDs and
assigns new network and channel IDs on import. The default export excludes
credentials, raw perform commands, and secret and unclassified plugin
values. The import builds and validates a plan on the account goroutine.
It serializes with plugin setting writes, commits the plan in one database
transaction, and publishes the new networks and invalidates the settings
cache only after commit. The web session binds its preview to the document
checksum and destination account.
