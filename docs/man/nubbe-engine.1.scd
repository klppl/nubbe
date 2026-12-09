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
	Maximum number of bytes to buffer per detached session. Defaults to
	8388608 (8 MiB).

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

*-version*
	Print the version and exit.

# METRICS

With *-metrics-listen*, nubbe-engine exports:

*nubbe_engine_sessions*{state="attached"|"detached"}
	Gauge: IRC sessions held, by state.

*nubbe_engine_buffered_lines*, *nubbe_engine_buffered_bytes*
	Gauges: lines and bytes detached sessions hold for replay.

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

Use *nubbectl engine list* and *nubbectl engine close* (see *nubbectl*(1))
to inspect and close sessions over the socket.

# SIGNALS

*SIGTERM*
	Send QUIT to every connected IRC server, close all sessions and exit.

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
