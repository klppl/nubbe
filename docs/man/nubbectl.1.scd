nubbectl(1)

# NAME

nubbectl - Manage a running instance of the Nubbe IRC bouncer

# SYNOPSIS

*nubbectl* [options...] <command...>++
*nubbectl* [options...] *api* <subcommand> [args...]++
*nubbectl* [options...] *engine* [-socket <path>] list|close <session> [quit...]

# DESCRIPTION

nubbectl manages a running *nubbed*(1) instance in two ways:

- By default, nubbectl sends a _BouncerServ_ command over the _unix+admin://_
  socket. See the _IRC SERVICE_ section in *nubbed*(1) for available commands.
- Under the *api* subcommand, nubbectl talks to the JSON administration API
  over the _unix+adminapi://_ socket (default path: _/run/nubbe/adminapi_).
- Under the *engine* subcommand, nubbectl talks to the *nubbe-engine*(1)
  socket directly, without *nubbed*. See *ENGINE SUBCOMMANDS*.

Both modes require the corresponding _listen_ directive in the Nubbe
configuration file (unless *-socket* is specified for *api*) and read/write
permissions on the Unix domain socket.

# OPTIONS

*-h, -help*
	Show help message and quit.

*-config* <path>
	Path to the config file. If unset, the default config file path is used,
	if any.

*-socket* <path>
	Path to the _unix+adminapi://_ socket. Overrides socket discovery from the
	config file (used by *api* subcommands).

*-o* text|json
	Output format for *api* and *engine* subcommands. _text_ (default) prints aligned
	human-readable tables and summaries; _json_ prints indented JSON suitable
	for scripting.

# API SUBCOMMANDS

The *api* subcommand requires a _listen unix+adminapi://_ directive in the
Nubbe configuration file (or an explicit *-socket* path). Passwords for user
accounts are never accepted as command-line flag values; they are read either
from standard input with *-password-stdin* or via an interactive no-echo prompt.

*api status*
	Show server identity, uptime and connection totals.

*api users*
	List all users and their live connection counts.

*api user show* <name>
	Show details and networks for a single user.

*api user create* <name> [options...]
	Create a new user account. Prompts interactively for a password when
	standard input is a terminal, unless *-password-stdin* is given.

	Options:

	*-password-stdin*
		Read the user password from the first line of standard input. The
	line limit is 4,096 bytes, including the line ending. The same
	limit applies to SASL secrets read from standard input.

	*-admin* [true|false]
		Grant administrator privileges.

	*-enabled* true|false
		Enable or disable the user (default: true).

	*-nick* <nick>
		Default nickname for the user.

	*-realname* <realname>
		Default realname for the user.

	*-away-message* <message>
		Default auto-away reason when all clients disconnect (empty resets to
		"Auto away").

	*-away-delay* <duration|seconds>
		Default delay before going away after the last client detaches (for
		example _2m_, _30s_, or _0_ for immediate).

	*-away-nick* <nick>
		Optional default away nickname (supports _%nick%_, e.g. _%nick%\_away_;
		empty clears).

	*-buffextras* [true|false]
		Opt in to replaying stored channel events as _\*buffextras_ notices for
		clients without _draft/event-playback_ (default: false).

	*-max-networks* <limit>
		Maximum number of enabled networks (-1 for the server default).

*api user update* <name> [options...]
	Update an existing user account. Accepts the same flags as *api user
	create*, plus *-password-prompt* to prompt interactively for a new
	password, and *-disable-password* to clear the password so the user can
	only log in with other mechanisms such as client certificates.
	Password changes revoke browser and IRC sessions. Use
	*-revoke-all-sessions* to explicitly request revocation with a password
	change. Use this command or the web admin for live password resets.
	Use *nubbedb change-password* while the daemon is stopped.

*api user uploads* <name>
	List filesystem uploads and storage usage for an account.

*api user delete-upload* <name> <upload-id>
	Delete a filesystem upload and withdraw its download URL.

*api user export-config* <name> [*-include-secrets*]
	Output a versioned account configuration document with networks, saved
	channels, away settings and plugin settings. Add *-include-secrets* to
	include upstream credentials, perform commands and sensitive settings.

*api user import-config* <name> <file|-> [*-dry-run*] [*-include-secrets*]
	Add an account configuration from JSON in a file or from standard
	input. Conflicts abort the transaction. Use *-dry-run* to validate and
	preview without applying. Both export and import require an explicit
	*-include-secrets* flag to transfer sensitive settings.

*api user app-passwords* <name>
	List the account's app password IDs and device names.

*api user create-app-password* <name> <device-name>
	Create a per-device IRC credential and print it once.

*api user revoke-app-password* <name> <id>
	Invalidate the credential and disconnect its IRC sessions.

*api user reset-totp* <name>
	Remove web admin two-factor authentication and recovery codes for an
	account and revoke its browser sessions.

*api server audit* [*-limit* <n>]
	List recent administrative changes and the actor, target and outcome.
	The default limit is 100 and the maximum is 1000.

*api server history-usage* [*-expiry* <duration>]
	Show message counts and storage by network. With *-expiry 30d*, preview
	which stored messages would expire under that policy. Use *-expiry 0*
	to preview disabling expiry.

*api user history-usage* <name> [*-expiry* <duration>]
	Show history usage and expiry preview for one account.

*api server uploads*
	Show total filesystem upload usage and quota.

*api user sessions* <name>
	List active IRC clients and browser sessions.

*api user revoke-session* <name> <session-id|all>
	Revoke one session or all sessions for the account and report the count.

*api traffic* <user> [-network ID]
	Stream the user's live IRC traffic, upstream and client connections, with
	credentials redacted, until interrupted. With *-o json*, print one JSON
	object per line. Nothing is logged.

*api history targets* <user> <network-id>
	List the channels and nicks with stored history, newest first.

*api history show* <user> <network-id> <target> [-before time] [-cursor cursor] [-limit N]
	Show the newest messages of a target before _time_ (RFC 3339, default
	now), oldest first. _N_ is 1-1000 (default 100). After a full page, the
	cursor of the next older page is printed on standard error; pass it with
	_-cursor_ to page back without skipping messages that share a timestamp.
	JSON output has a _cursor_ field on each message.

*api history search* <user> <network-id> [-in target] [-from nick] [-cursor cursor] [-limit N] <text...>
	Search stored messages in one target, or all of them, and show the newest
	matches. _-cursor_ pages back as with *api history show*.

*api history export* <user> <network-id> <target> [-format text|json] [-limit N]
	Write a target's history to standard output, up to 50000 messages.

*api user delete* <name>
	Delete a user account.

*api networks* <user>
	List all upstream IRC networks configured for _user_.

*api network show* <user> <id>
	Show details and live status for network _id_ belonging to _user_.
	_LastConnect_ (JSON: _last_connect_) says how the last connection since
	*nubbed* started was set up: directly, newly through *nubbe-engine*(1),
	or resumed from a detached engine session, with the number of buffered
	lines replayed (or saved messages recovered after the engine lost the
	connection) and whether a gap occurred.

*api network create* <user> *-addr* <url> [options...]
	Create a new upstream IRC network for _user_.

	Options:

	*-addr* <url>
		Upstream server address (required).

	*-name* <name>
		Short network name.

	*-nick* <nick>
		Nickname for this network.

	*-username* <username>
		IRC username for this network.

	*-realname* <realname>
		IRC realname for this network.

	*-pass* <pass>
		Upstream IRC server password. Pass an empty string on update to clear it.

	*-connect-command* <command>
		Raw IRC perform command to run in order after registration and
		authentication, before saved channels join. Supports _%nick%_,
		_%username%_, _%realname%_, _%network%_, and _%%_. Repeat for each
		command in the replacement list. Pass an empty string on update to
		clear all commands.

	Network output reports only whether the password and connect commands are
	set. JSON responses use *has_pass*, *has_connect_commands*, and
	*connect_commands_redacted* (credentials redacted). Omit both flags on
	update to keep saved values.

	*-certfp* <fingerprint>
		Pinned SHA-256 or SHA-512 TLS certificate fingerprint. An empty value
		clears it.

	*-tls-insecure-skip-verify* [true|false]
		Disable TLS certificate verification (insecure; prefer *-certfp*).

	*-proxy* <url>
		SOCKS5 proxy, _socks5://[user:pass@]host:port_. The proxy also
		resolves the server name (Tor _.onion_ works). An empty value
		connects directly. Output and the JSON field *proxy* show the
		password as _xxxxx_; sending that value back keeps it.

	*-auto-away* [true|false]
		Automatically mark away when all clients disconnect.

	*-away-message* <message>
		Per-network auto-away reason override (empty string inherits user).

	*-away-delay* <duration|seconds|inherit>
		Per-network auto-away delay override (_inherit_ or _-1_ inherits user;
		_0_ goes away immediately).

	*-away-nick* <nick>
		Per-network away nick override (supports _%nick%_; empty inherits user).

	*-buffextras* true|false|inherit
		Per-network _\*buffextras_ override (_inherit_ uses the user's setting).

	*-enabled* [true|false]
		Enable or disable the network.

	*-ignore-limit*
		Skip the user's maximum enabled networks check for this request.

*api network update* <user> <id> [options...]
	Update an existing network. Accepts the same flags as *api network create*.

*api network delete* <user> <id>
	Disconnect and delete network _id_ belonging to _user_.

*api network reconnect* <user> <id>
	Drop the upstream connection of network _id_ and connect again.

*api network perform list* <user> <id>
	List ordered perform (connect) commands for network _id_ with credentials
	redacted.

*api network perform add* <user> <id> [-index N] <command>
	Append a perform command (or insert at 1-based position _N_).

*api network perform remove* <user> <id> <N>
	Remove perform command number _N_ (1-based).

*api network perform move* <user> <id> <from> <to>
	Move a perform command from 1-based position _from_ to _to_.

*api network perform clear* <user> <id>
	Clear all perform commands for network _id_.

*api sasl status* <user> <id>
	Show the SASL mechanism of a network (disabled, _PLAIN_, _SCRAM-SHA-256_
	or _SCRAM-SHA-512_ with its username, or _EXTERNAL_ and whether a client
	certificate is stored). The password is never shown.

*api sasl set-plain* <user> <id> <sasl-username> [-password-stdin]
	Save SASL PLAIN credentials for a network. The password is read from the
	first line of standard input with *-password-stdin*, or from a no-echo
	prompt.

*api sasl set-scram* <user> <id> <sasl-username> [-sha512] [-password-stdin]
	Save SASL SCRAM-SHA-256 credentials for a network, or SCRAM-SHA-512 with
	*-sha512*. The password is read as for *api sasl set-plain*.

*api sasl reset* <user> <id>
	Remove the network's SASL credentials and client certificate.

*api cert generate* <user> <id> [-key-type rsa|ecdsa|ed25519] [-bits N]
	Generate a new client certificate for SASL EXTERNAL / CertFP on a network
	and print its SHA-1, SHA-256 and SHA-512 fingerprints. *-key-type*
	defaults to _rsa_; *-bits* sets the RSA key size (default 3072).

*api cert fingerprint* <user> <id>
	Print the fingerprints of the network's stored client certificate.

*api cert import* <user> <id> [-pending]
	Read a PEM certificate and its unencrypted private key from standard input
	and use it for SASL EXTERNAL, or with *-pending* stage it.

*api cert stage* <user> <id> [-key-type rsa|ecdsa|ed25519] [-bits N]
	Generate a pending certificate; the active one stays in use.

*api cert activate* <user> <id>
	Swap the pending and active certificates. Running it again rolls back.

*api cert status* <user> <id>
	Show the active and pending certificates.

*api cert discard* <user> <id>
	Delete the pending certificate.

*api device-cert list* <user>
	List the client certificates _user_ can log in to Nubbe with: ID, label,
	SHA-512 fingerprint, last use and last IP address.

*api device-cert delete* <user> <id>
	Delete login certificate _id_ of _user_.

*api channel list* <user> <network-id>
	List the saved channels of a network with their live state (joined,
	detached, member count, topic). Channel keys are never shown, only
	whether one is set.

*api channel show* <user> <network-id> <name>
	Show the settings and live state of a saved channel. Quote channel names
	starting with *#* in the shell.

*api channel create* <user> <network-id> <name> [options...]
	Save a channel and join it if the network is connected.

	Options are:

	*-key* <key>
		Channel key used when joining (empty string clears).

	*-detached* true|false
		Detach or attach the channel.

	*-relay-detached*, *-reattach-on*, *-detach-on* default|none|highlight|message
		Message filters, as for the BouncerServ *channel* commands.

	*-detach-after* <duration>
		Automatically detach after this duration without activity (*0*
		disables).

*api channel update* <user> <network-id> <name> [options...]
	Update a saved channel. Accepts the same flags as *api channel create*;
	*-detached* takes effect immediately.

*api channel delete* <user> <network-id> <name>
	Part and forget a channel.

*api plugin list* <user> [-network <id>]
	List the plugins loaded on the server, their state for the user (all
	networks, or one network) and their settings for that scope. Secret
	settings only report whether a value is set.

*api plugin enable* <user> <plugin> [-network <id>]++
*api plugin disable* <user> <plugin> [-network <id>]++
*api plugin inherit* <user> <plugin> [-network <id>]
	Enable or disable a plugin for all the user's networks or one network, or
	remove that choice (*inherit*).

*api plugin set* <user> <plugin> [key=value...] [-stdin <key>] [-network <id>]
	Change plugin settings: user-wide settings without *-network*,
	per-network settings with it. Either all values are valid and stored, or
	none is. An empty value (_key=_) resets a setting to its default;
	repeating a key builds a list value. *-stdin* reads the value of one
	setting from the first line of standard input, to keep secrets out of
	the command line.

*api plugin ui* [<user>] <plugin> [-network <id>] [-server]
	Show a plugin's panels (tables, with the *plugin run* arguments of each
	row's buttons) and actions (with their fields) for the user, one of the
	user's networks, or the whole server (no user, or *-server*).

*api plugin run* [<user>] <plugin> <action> [key=value...] [-stdin <key>] [-network <id>] [-server]
	Run a plugin action in the same scopes and print its result. Field
	values are validated against the action's fields; empty fields use their
	defaults; repeating a key builds a list value; *-stdin* reads one field
	from standard input. Actions run without asking for confirmation.

*api logs* [options...]
	Show recent daemon log entries, newest first.

	Options:

	*-n* <count>
		Maximum number of entries to return (default: 100; 0 for all retained).

	*-level* <level>
		Minimum log level: _debug_, _info_ (default), _warn_ or _error_.

*api server info*
	Show the server configuration: hostname, title, listeners, network limit,
	upstream TLS policy, database driver, message store, *nubbed* version and
	*nubbe-engine*(1) status, version and update note when applicable.

*api server plugins*
	List the running plugins with their state, hooks and commands.

*api server plugin list*
	List every bundled plugin with its state (_loaded_, _unloaded_ or
	_disabled_), where it was loaded from (_config_ or _admin_) and a
	description.

*api server plugin load* <name> [-config <file>]
	Load a plugin for the whole server and store it in the database.
	*-config* reads plugin options from a file in the configuration file
	syntax, one _key value..._ directive per line (the body of a _plugin_
	block in *nubbed*(1)).

*api server plugin config* <name> -config <file>
	Replace the options of a plugin loaded with *server plugin load*.

*api server plugin unload* <name>
	Unload a plugin loaded with *server plugin load*.

	Plugins loaded by a _plugin_ directive in the configuration file take
	precedence and cannot be changed with these commands.

*api server settings show*
	Show the run-time server settings (_title_, _motd_, _max-user-networks_),
	their values and where each comes from (_config_ or _override_).

*api server settings set* <key> <value>
	Override a server setting. Lines of a multi-line _motd_ are separated by
	newlines in the argument; _max-user-networks_ takes _-1_ for no limit.
	Overrides are stored in the database.

*api server settings reset* <key>
	Remove an override, restoring the configuration file value.

*api server traffic* [-user <name>]
	Show per-network upstream traffic counters, for all users or one user.

*api server broadcast* <message...>
	Send a notice from BouncerServ to every connected client of every user.

*api help*
	Print a summary of every *api* subcommand.

# ENGINE SUBCOMMANDS

The *engine* subcommand connects to the *nubbe-engine*(1) socket given by
*-socket* (after *engine*), else the _upstream-engine_ directive of the
config file, else _/run/nubbe-engine/engine.sock_. It needs permission to
open the socket and must run as a user the engine accepts. It works while
*nubbed* is stopped.

*engine list*
	List the engine's sessions: session ID (_u<user ID>/n<network ID>_),
	server address, nick, state (_attached_ or _detached_, with _gap_ if the
	buffer overflowed), channels, buffered lines and bytes, and since when
	the session is connected or detached. Show the engine version and, when
	the admin API socket is available, the running *nubbed* version. The
	global *-socket* option before *engine* overrides the admin API socket.
	JSON output is an object with both versions, sessions and any update note.

*engine close* <session> [quit message...]
	Send QUIT (default message _Leaving_) and end the session. If *nubbed*
	is attached to it, the network reconnects.

# AUTHORS

Nubbe is an independent fork of soju, originally written by Simon Ser and the
soju contributors. For more information about Nubbe development, see
<https://github.com/klppl/nubbe>.

# SEE ALSO

*nubbed*(1), *nubbe-engine*(1)
