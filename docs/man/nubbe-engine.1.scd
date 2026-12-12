nubbe-engine(1)

# NAME

nubbe-engine - Persistent upstream IRC connection daemon for Nubbe

# SYNOPSIS

*nubbe-engine* [options...]

# DESCRIPTION

nubbe-engine is a companion daemon for *nubbed*(1) that holds upstream IRC
connections across *nubbed* restarts and upgrades.

*nubbed* connects to nubbe-engine over a local Unix domain socket when the
_upstream-engine_ directive is configured. While *nubbed* is restarting or
disconnected, nubbe-engine keeps each IRC connection open, responds to server
PINGs, tracks session state and buffers incoming lines. When *nubbed* starts
again, it resumes every session without networks seeing a quit or rejoin.

Networks using _irc+unix://_ addresses are dialed directly by *nubbed* and do
not go through nubbe-engine. For networks with a SOCKS5 proxy, nubbe-engine
connects through the proxy, which resolves the server's host name.

# OPTIONS

*-config* <path>
	Read settings from this file, and re-read it on SIGHUP. See
	*CONFIGURATION FILE*.

*-listen* <path>
	Path to the Unix domain socket to listen on. Created with permissions
	0600. Defaults to _/run/nubbe-engine/engine.sock_.

*-buffer-lines* <count>
	Maximum number of incoming IRC lines to buffer per detached session.
	Defaults to 20000.

	If a detached session exceeds *-buffer-lines* or *-buffer-bytes*,
	buffered lines are dropped while IRC state continues to be tracked; on
	resume, *nubbed* notifies the user that messages may have been missed.

*-buffer-bytes* <bytes>
	Maximum memory to buffer per detached session. Each line counts its
	replayed length (with its time tag) plus an estimated 72 bytes of
	bookkeeping. Defaults to 8388608 (8 MiB).

*-buffer-total-bytes* <bytes>
	Maximum memory of the buffers of all detached sessions together,
	counted as for *-buffer-bytes*. When a line makes the total exceed it,
	the session with the largest buffer overflows, as if it had reached
	*-buffer-bytes*. _0_ means no limit. Defaults to 67108864 (64 MiB).

*-buffer-dir* <path>
	Save the buffers of detached sessions in this directory, one file per
	session, so that they survive an engine restart or crash. Off by
	default. See *BUFFER PERSISTENCE*.

*-buffer-sync* <duration>
	With *-buffer-dir*, sync buffer files to disk this often. _0_ syncs
	after every line. Defaults to _1s_.

*-max-detach* <duration>
	Maximum time to keep a detached session open before closing it (Go
	duration syntax, e.g. _24h_, _30m_). Set to _0_ to keep detached
	sessions indefinitely. Defaults to _24h_.

*-ping-interval* <duration>
	Send a PING to an IRC server after this long without a line from it,
	whether *nubbed* is attached or not. Set to _0_ to disable the liveness
	check. Defaults to _2m_.

*-ping-timeout* <duration>
	Close the IRC connection if nothing arrives this long after the liveness
	PING. An attached *nubbed* then sees the stream end and reconnects; a
	detached session is forgotten. Defaults to _1m_.

*-allow-uid* <uid>
	Also accept socket connections from processes running as this user ID.
	Can be given several times. Connections from the engine's own user are
	always accepted. See *SECURITY*.

*-metrics-listen* <host:port>
	Serve Prometheus metrics over plain HTTP at _/metrics_ on this address.
	The host must be loopback unless *-metrics-insecure* is set. The
	endpoint has no authentication. See *METRICS*.

*-metrics-insecure*
	Allow a non-loopback *-metrics-listen* address.

*-debug*
	Enable debug logging.

*-check*
	Connect to the *-listen* socket, send a list request, and exit 0 if the
	engine answers OK or 1 with a one-line reason on stderr. Does not
	create, attach to or modify any session. Times out after 5 seconds.
	Container health checks use this flag; if *-listen* is overridden,
	pass the same *-listen* path, or the same *-config* file, to *-check*.

*-version*
	Print the version and exit.

# CONFIGURATION FILE

The file given with *-config* holds one setting per line: a flag name
(without or with the leading dash) and its value, separated by a space.
Lines starting with _#_ are comments. A boolean flag without a value means
_true_. Flags given on the command line are the defaults and the file
overrides them; *allow-uid* lines in the file replace every *-allow-uid*
flag.

```
buffer-lines 50000
max-detach 48h
allow-uid 1001
```

On SIGHUP the file is read again and *-buffer-lines*, *-buffer-bytes*,
*-buffer-total-bytes*, *-max-detach*, *-ping-interval*, *-ping-timeout*, *-buffer-sync*,
*-allow-uid* and *-debug* change without dropping any connection. New
buffer limits apply from the next buffered line; a detached session that
holds more than a lowered limit overflows, as if it had reached the limit.
*-listen*, *-buffer-dir*, *-metrics-listen* and *-metrics-insecure* only
change on restart: a reload that changes them logs a warning. If the file
cannot be read or parsed, the error is logged and the current settings stay.

# BUFFER PERSISTENCE

With *-buffer-dir*, a detached session appends what it buffers to a file
(mode 0600; the directory is created with mode 0700). The file holds at most
*-buffer-lines* lines and *-buffer-bytes* bytes; on overflow it is reduced to
a header recording the gap.

When *nubbed* connects a session the engine no longer holds (after an engine
restart or crash, or after the server closed a detached connection), the
engine dials a new connection and sends the saved lines ahead of its
traffic. *nubbed* stores the saved PRIVMSG and NOTICE lines in chat history
with their original time and relays them to clients, and tells clients that
later messages may have been missed.

Every line is written as it arrives, so a crash of the engine process loses
nothing written. Files are synced to disk every *-buffer-sync*: a power loss
or kernel crash can lose the last interval. A line cut short is dropped.

Files are removed on resume, on recovery, when the session is closed, and
once they are older than *-max-detach*. If a write fails, the session's
buffer is kept in memory only and a warning is logged.

# METRICS

With *-metrics-listen*, nubbe-engine exports:

*nubbe_engine_sessions*{state="attached"|"detached"}
	Gauge: IRC sessions held, by state.

*nubbe_engine_buffered_lines*, *nubbe_engine_buffered_bytes*
	Gauges: lines detached sessions hold for replay, and their memory,
	counted as for *-buffer-bytes*.

*nubbe_engine_sessions_with_gap*
	Gauge: detached sessions whose buffer overflowed.

*nubbe_engine_connects_total*, *nubbe_engine_dial_errors_total*
	Counters: IRC connections dialed, and failed dials.

*nubbe_engine_resumes_total*
	Counter: detached sessions resumed by *nubbed*.

*nubbe_engine_ping_timeouts_total*
	Counter: connections closed by the liveness check.

*nubbe_engine_buffer_gaps_total*
	Counter: times a session's buffer overflowed and lines were dropped.

Go runtime and process metrics are exported as well.

*nubbectl engine list*, *nubbectl api server info* and the web admin Server
page show the running engine version. Engines from 0.6 or earlier appear as
_unknown (0.6 or older)_.

Use *nubbectl engine list* and *nubbectl engine close* (see *nubbectl*(1))
to inspect and close sessions over the socket.

# SIGNALS

*SIGTERM*
	Send QUIT to every connected IRC server, close all sessions and exit.

*SIGHUP*
	Re-read the *-config* file and apply the settings that can change
	live. Without *-config*, nothing changes.

# SECURITY

Anyone able to connect to the nubbe-engine Unix socket has full control over
every IRC connection it holds (reading and injecting IRC lines, attaching to
sessions and closing them).

nubbe-engine creates the socket with mode 0600. Run nubbe-engine and
*nubbed*(1) under the same dedicated user account (for example _nubbe_,
UID 1000) and keep the socket directory private to that user.

On each connection, nubbe-engine reads the peer's user ID from the kernel
(_SO_PEERCRED_ on Linux, _LOCAL_PEERCRED_ on macOS and FreeBSD) and closes
the connection without a reply unless it is the engine's own user ID or one
given with *-allow-uid*. This holds even if the socket mode is loosened. On
other platforms the check is unavailable: nubbe-engine logs a warning at
startup and relies on the socket mode alone.

# AUTHORS

Nubbe is an independent fork of soju, originally written by Simon Ser and the
soju contributors. For more information about Nubbe development, see
<https://github.com/klppl/nubbe>.

# SEE ALSO

*nubbed*(1), *nubbectl*(1)
