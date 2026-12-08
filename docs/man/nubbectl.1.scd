nubbectl(1)

# NAME

nubbectl - Manage a running instance of the Nubbe IRC bouncer

# SYNOPSIS

*nubbectl* [options...] <command...>++
*nubbectl* [options...] *api* <subcommand> [args...]

# DESCRIPTION

nubbectl manages a running *nubbed*(1) instance in two ways:

- By default, nubbectl sends a _BouncerServ_ command over the _unix+admin://_
  socket. See the _IRC SERVICE_ section in *nubbed*(1) for available commands.
- Under the *api* subcommand, nubbectl talks to the JSON administration API
  over the _unix+adminapi://_ socket (default path: _/run/nubbe/adminapi_).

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
	Output format for *api* subcommands. _text_ (default) prints aligned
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

	*-max-networks* <limit>
		Maximum number of enabled networks (-1 for the server default).

*api user update* <name> [options...]
	Update an existing user account. Accepts the same flags as *api user
	create*, plus *-password-prompt* to prompt interactively for a new
	password, and *-disable-password* to clear the password so the user can
	only log in with other mechanisms such as client certificates.
	Use this command or the web admin for live password resets.
	Use *nubbedb change-password* while the daemon is stopped.

*api user delete* <name>
	Delete a user account.

*api networks* <user>
	List all upstream IRC networks configured for _user_.

*api network show* <user> <id>
	Show details and live status for network _id_ belonging to _user_.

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
		Raw IRC command to send after connecting. Repeat for each command in
		the replacement list. Pass an empty string on update to clear all commands.

	Network output reports only whether the password and connect commands are
	set. JSON responses use *has_pass* and *has_connect_commands*. Omit both
	flags on update to keep saved values.

	*-certfp* <fingerprint>
		Pinned SHA-256 or SHA-512 TLS certificate fingerprint. An empty value
		clears it.

	*-tls-insecure-skip-verify* [true|false]
		Disable TLS certificate verification (insecure; prefer *-certfp*).

	*-auto-away* [true|false]
		Automatically mark away when all clients disconnect.

	*-enabled* [true|false]
		Enable or disable the network.

	*-ignore-limit*
		Skip the user's maximum enabled networks check for this request.

*api network update* <user> <id> [options...]
	Update an existing network. Accepts the same flags as *api network create*.

*api network delete* <user> <id>
	Disconnect and delete network _id_ belonging to _user_.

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

# AUTHORS

Nubbe is an independent fork of soju, originally written by Simon Ser and the
soju contributors. For more information about Nubbe development, see
<https://github.com/klppl/nubbe>.

# SEE ALSO

*nubbed*(1), *nubbe-engine*(1)
