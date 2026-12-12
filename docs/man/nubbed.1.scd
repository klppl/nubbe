nubbed(1)

# NAME

nubbed - Nubbe IRC bouncer daemon

# SYNOPSIS

*nubbed* [options...]

# DESCRIPTION

nubbed is the Nubbe IRC bouncer. It connects to upstream IRC servers on
behalf of the user to provide extra features.

- Multiple separate users sharing the same bouncer, each with their own
  upstream servers
- Sending the backlog (messages received while the user was disconnected from
  the bouncer), with per-client buffers

To connect to the bouncer, use the bouncer username and password. To use a
client which doesn't support the _soju.im/bouncer-networks_ IRC extension,
setup one connection per server configured in Nubbe, and indicate the network
name in the username: "<username>/<network>". Then channels can be joined and
parted as if you were directly connected to the upstream server.

For per-client history to work on clients which don't support the IRCv3
_chathistory_ extension, clients need to indicate their name. This can be done
by adding a "@<client>" suffix to the username.

When the upstream server supports the _draft/multiline_ extension, it is
offered to clients with the server's limits and multiline messages are passed
through both ways; clients without it receive the separate lines, without
blank lines. History stores one row per line and replays a complete multiline
message as a _draft/multiline_ batch.

IRCv3 bot mode is passed through: the upstream _BOT_ ISUPPORT token, the
_bot_ message tag, WHO flags and RPL_WHOISBOT. BouncerServ messages carry the
_bot_ tag.

When the upstream server renames a channel (_draft/channel-rename_), the
saved channel and its history are renamed too. Clients with the capability
receive the RENAME; others receive a PART of the old name and a JOIN of the
new one.

Clients that enable the _znc.in/playback_ capability get no backlog on
connection and request it from the *\*playback* service instead, as with ZNC's
playback module: "PLAY <buffers> [from] [to]" replays the messages and notices
between two Unix timestamps (decimals allowed, 0 for no limit) for the
comma-separated buffer names, which may use the _\*_ and _?_ wildcards; "LIST"
lists buffers with the time of their latest message; "CLEAR" is accepted and
ignored, since history is shared by all clients.

When joining a channel, the channel will be saved and automatically joined on
the next connection. When registering or authenticating with NickServ, the
credentials will be saved and automatically used on the next connection if the
server supports SASL. When parting a channel with the reason "detach", the
channel will be detached instead of being left.

If a network specified in the username doesn't exist, and the network name is a
valid hostname, the network will be automatically added.

When all clients are disconnected from the bouncer, the user is automatically
marked as away by default.

nubbed checks that each upstream server is still alive: after two minutes
without a line from the server, it sends a PING, and if nothing arrives
within one more minute it closes the connection and reconnects (the network
error reads "ping timeout"). Through *nubbe-engine*(1), the engine session is
closed too, so the reconnect dials the server again instead of resuming the
dead session.

nubbed will reload the configuration file, the TLS certificate/key and the MOTD
file when it receives the HUP signal. The configuration options _listen_, _db_,
_message-store_ and the path of _log-file_ cannot be reloaded. On HUP,
the log file is also reopened, so that it can be rotated by external tools such
as logrotate.

Administrators can override the title, MOTD and maximum user network count
while nubbed is running. Overrides are stored in the database and reapplied
on HUP. Resetting an override restores the current configuration-file value.

Administrators can broadcast a message to all bouncer users via _/notice
$<hostname> <text>_, or via _/notice $\* <text>_ if the connection isn't bound
to a particular network. All currently connected bouncer users will receive the
message from the special _BouncerServ_ service.

Nubbe closes the connection after three failed SASL logins. With the fail2ban
plugin enabled, a ban closes the connection immediately. IPv6 bans cover a /64.
SASL PLAIN impersonation requires an enabled administrator account.

# OPTIONS

*-h, -help*
	Show help message and quit.

*-config* <path>
	Path to the config file. If unset, a default config file is used.

*-debug*
	Enable debug logging (this will leak sensitive information such as
	passwords).
	This forces the _debug_ level regardless of _log-level_. It can be
	overriden at run time with the service command _server debug_.

*-listen* <uri>
	Listening URI (default: ":6697"). Can be specified multiple times.

# CONFIG FILE

The config file has one directive per line.

Example:

```
listen ircs://
tls cert.pem key.pem
hostname example.org
```

The following directives are supported:

*listen* <uri>
	Listening URI (default: ":6697").

	The following URIs are supported:

	- _[ircs://][host][:port]_ listens with TLS over TCP (default port if
	  omitted: 6697)
	- _irc://<loopback>[:port]_ listens with plain-text over TCP (default port
	  if omitted: 6667, host must be loopback, see below)
	- _irc+insecure://[host][:port]_ listens with plain-text over TCP (default
	  port if omitted: 6667)
	- _unix://<path>_ listens on a Unix domain socket
	- _https://[host][:port]_ listens for HTTPS connections (default port: 443)
	  and handles the following requests:
		- _/socket_ for WebSocket
		- _/uploads_ (and subdirectories) for file uploads
	- _http://<loopback>[:port]_ listens for plain-text HTTP connections
	  (default port: 80, host must be loopback) and handles requests like
	  _https://_ does
	- _http+insecure://[host][:port]_ listens for plain-text HTTP connections
	  (default port: 80) and handles requests like _https://_ does
	- _http+unix://<path>_ listens for plain-text HTTP connections on a Unix
	  domain socket and handles requests like _https://_ does
	- _wss://[host][:port]_ listens for WebSocket connections over TLS (default
	  port: 443)
	- _ws://<loopback>[:port]_ listens for plain-text WebSocket connections
	  (default port: 80, host must be loopback)
	- _ws+insecure://[host][:port]_ listens for plain-text WebSocket
	  connections (default port: 80)
	- _ws+unix://<path>_ listens for plain-text WebSocket connections on a Unix
	  domain socket
	- _ident://[host][:port]_ listens for plain-text ident connections (default
	  port: 113). When NAT preserves the source port but the ident request
	  arrives on a different local address, Nubbe answers only if there is
	  exactly one matching upstream connection.
	- _http+prometheus://<loopback>:<port>_ listens for plain-text HTTP
	  connections and serves Prometheus metrics (host must be loopback)
	- _http+insecure+prometheus://[host]:<port>_ listens for plain-text HTTP
	  connections and serves Prometheus metrics
	- _http+pprof://<loopback>:<port>_ listens for plain-text HTTP connections
	  and serves pprof runtime profiling data (host must be loopback). For
	  more information, see: <https://pkg.go.dev/net/http/pprof>.
	- _unix+admin://[path]_ listens on a Unix domain socket for administrative
	  connections, such as nubbectl (default path: /run/nubbe/admin)
	- _unix+adminapi://[path]_ listens on a Unix domain socket (mode 0600) and
	  serves the JSON administration REST API used by _nubbectl api_ (default
	  path: /run/nubbe/adminapi). There is no authentication layer: anyone who
	  can open the socket is a full administrator. TCP schemes are refused.
	- _http+admin://<loopback>[:port]_ serves the web administration UI over
	  plain-text HTTP (default port: 8080, host must be loopback)
	- _http+admin+insecure://[host][:port]_ serves the web administration UI
	  over plain-text HTTP on any address (default port: 8080), for a
	  TLS-terminating reverse proxy that reaches nubbed over a network, such
	  as Cloudflare Tunnel running in another container. Session cookies are
	  marked Secure, so browsers must reach the proxy over HTTPS.
	- _https+admin://[host][:port]_ serves the web administration UI over
	  HTTPS using the certificate from the *tls* directive (default port:
	  8443, requires *tls*)
	- _http+admin+unix://<path>_ serves the web administration UI over
	  plain-text HTTP on a Unix domain socket (mode 0660), for use behind a
	  TLS-terminating reverse proxy

	If the scheme is omitted, "ircs" is assumed. If multiple *listen*
	directives are specified, nubbed will listen on each of them.

	A loopback host is "localhost", an IPv4 address in 127.0.0.0/8 or the
	IPv6 address ::1 (written _[::1]_ in a URI). nubbed refuses to start if a
	plain-text listener without the _+insecure_ suffix uses another host.

	The _+insecure_ variants accept any host. nubbed logs a warning at
	startup for each _irc+insecure_, _ws+insecure_, _http+insecure_ and
	_http+insecure+prometheus_ listener bound to a non-loopback address
	(including an empty host, which means all interfaces). Unix domain sockets
	are not affected.

	The web administration UI is only served if one of the _+admin_ HTTP
	listeners above is configured. Users log in with their bouncer username
	and password, checked by the configured *auth* backend; disabled users
	cannot log in. Accounts can enroll an authenticator on the web admin
	two-factor page. Save the one-use recovery codes when enabling it. An
	administrator can reset enrollment. The account configuration page
	exports JSON and previews an additive import into an existing account.
	Users with the admin flag can manage all users, their
	networks and view daemon logs; other users can only edit their own
	account and manage their own networks. Session cookies are marked
	_Secure_ on _https+admin_ and _http+admin+unix_ listeners, so the reverse
	proxy in front of a Unix socket must serve HTTPS and preserve the _Host_
	header. If the proxy is trusted via *accept-proxy-ip* or
	*accept-proxy-unix*, the client address is taken from the last
	_X-Forwarded-For_ entry (used for login rate limiting).
	Changing the password, disabling the account, or deleting it revokes
	all of its web sessions.

*hostname* <name>
	Server hostname (default: system hostname).

	This should be set to a fully qualified domain name.

*title* <title>
	Server title. This will be sent as the _ISUPPORT NETWORK_ value when clients
	don't select a specific network.

*icon* <url>
	Server icon. Can be set to either a local path (in which case an HTTP
	listener must be set up) or a full _https://_ URL. This will be sent as the
	_ISUPPORT draft/ICON_ value when clients don't select a specific network.

*tls* <cert> <key>
	Enable TLS support. The certificate and the key files must be PEM-encoded.

*db* <driver> <source>
	Set the database location for user, network and channel storage. By default,
	a _sqlite3_ database is opened in "./nubbe.db".

	Supported drivers:

	- _sqlite3_ expects _source_ to be a path to the SQLite file
	- _postgres_ expects _source_ to be a space-separated list of _key=value_
	  parameters, e.g. _db postgres "host=/run/postgresql dbname=nubbe"_. Note
	  that _sslmode_ defaults to _require_. For more information on connection
	  strings, see:
	  <https://pkg.go.dev/github.com/lib/pq#hdr-Connection_String_Parameters>.

*message-store* <driver> [source]
	Set the database location for IRC messages. By default, _db_ is used.

	Supported drivers:

	- _db_ stores messages in the database. A full-text search index is used to
	  speed up search queries. _chathistory_ requests can use _msgid=_
	  references to the message IDs sent by the IRC server. The database
	  indexes those references, including ones from existing stored history.
	- _fs_ stores messages on disk, in the same format as ZNC. _source_ is
	  required and is the root directory path for the database. This on-disk
	  format is lossy: some IRCv3 messages (e.g. TAGMSG) and all message tags
	  are discarded. History lines get message IDs local to the store, so
	  _chathistory_ requests can use _msgid=_ references to them, but not to
	  the IDs of live messages, and multiline messages are replayed as separate
	  lines. Use a dedicated directory. Retention matches regular
	  logs under _.nubbe-history@v2/<account-id>/<network-id>/_. Network
	  renames preserve history independently of the display name. Account
	  deletion quarantines history in a private directory prefixed _.nubbe-deleted@_
	  outside retention. Back up the database and history directory together
	  before upgrading. The first startup moves unambiguous legacy histories
	  using the current database mapping and logs warnings for leftovers.
	- _memory_ stores messages in memory. For each channel/user, only the
	  latest 4K messages are kept in memory, older messages are discarded. This
	  driver is very basic and doesn't support features such as the
	  _chathistory_ extension and search.

	(_log_ is a deprecated alias for this directive.)

	This directive configures chat history. Daemon logs (diagnostics) are
	configured with _log-level_, _log-format_ and _log-file_.

*log-level* <level>
	Set the minimum level of daemon log messages. Supported levels are
	_debug_, _info_, _warn_ and _error_. The default is _info_. The _debug_
	level logs raw IRC traffic and will leak sensitive information such as
	passwords.

*log-format* <format>
	Set the format of daemon log messages: _text_ (key=value pairs, the
	default) or _json_ (one JSON object per line).

*log-file* <path> [max-size-mib [max-backups]]
	Write daemon log messages to a file instead of standard error.

	When the file grows larger than _max-size-mib_ MiB (default: 100), it is
	renamed to _path.1_, existing backups are shifted (_path.1_ to _path.2_,
	and so on) and a new file is started. At most _max-backups_ (default: 5)
	rotated files are kept; 0 keeps none. The maximum size is
	8,796,093,022,207 MiB.

	The size limits can be changed by reloading the configuration, the path
	requires a restart.

*file-upload* <driver> [source]
	Set the database location for uploaded files.

	Uploads require an existing, enabled Nubbe account, including with
	external authentication. File upload requires an HTTP listener (see
	_https://_ and _http+insecure://_ URIs in the _listen_ directive).

	Supported drivers:

	- _fs_ stores uploaded files under _source_, in a directory per account.
	  New uploads are keyed by database ID and account creation time.
	  Existing download URLs remain valid. Reads and writes are confined
	  to _source_.
	- _http_ stores uploaded files through an external HTTP service. _source_ is
	  required and must be an HTTP URL. When receiving a file, nubbed will send an
	  HTTP POST request to that URL, sending the file as is in the HTTP request
	  body; additionally sending the uploader Nubbe username in the
	  _Nubbe-Username_ header. The HTTP server must respond with an HTTP 201 on
	  success, with the _Location_ header being set to the URL of the uploaded
	  file.

*http-origin* <patterns...>
	List of allowed HTTP origins for WebSocket listeners. The parameters are
	interpreted as shell patterns, see *glob*(7).

	By default, only the request host is authorized. Use this directive to
	enable cross-origin WebSockets.

*file-upload-user-quota* <bytes>
	Limit stored filesystem upload bytes per account. Default 0 (unlimited).

*file-upload-global-quota* <bytes>
	Limit total stored filesystem upload bytes, including legacy files.
	Default 0 (unlimited). Active uploads reserve capacity before writing.

*file-upload-expiry* <days>d
	Expire filesystem uploads after the given time since modification. The
	daemon removes expired uploads at startup and every minute. Default 0d
	(off). Anyone with an upload URL can download the file until deletion or
	expiry.

*http-ingress* <url>
	External URL on which HTTPS listeners are exposed.

	By default, this is _https://<hostname>_.

*accept-proxy-ip* <cidr...>
	Allow the specified IPs to act as a proxy. Proxys have the ability to
	overwrite the remote and local connection addresses (via the PROXY protocol,
	the Forwarded HTTP header field defined in RFC 7239 or the X-Forwarded-\*
	HTTP header fields). The special name "localhost" accepts the loopback
	addresses 127.0.0.0/8 and ::1/128.

	By default, all IPs are rejected.

*accept-proxy-unix* true|false
	Allow proxy connections over Unix domain sockets. This is useful when
	running nubbed behind a reverse proxy such as Nginx and using Unix domain
	sockets for the upstream connections. Note that any local user with
	write permissions on the nubbed socket will be able to forge their
	connection origin when this option is enabled.

	By default, proxy headers received over Unix domain sockets are untrusted.

*max-user-networks* <limit>
	Maximum number of enabled networks per user. By default, there is no limit.

*max-unauth-conns-per-ip* <limit>
	Maximum number of client connections from one IP address that have not
	logged in yet. Further connections from that address get an _ERROR_ and
	are closed until one of them logs in or disconnects. IPv6 addresses are
	counted by their /64 prefix. Connections over Unix domain sockets are not
	limited. 0 means no limit. Defaults to 10.

	Behind a reverse proxy, use _accept-proxy-ip_: otherwise every client
	has the proxy's address and shares its limits.

*max-conn-rate-per-ip* <limit>
	Maximum number of client connections one IP address (one /64 for IPv6)
	may open per minute, logged in or not, with bursts of up to _limit_.
	Further connections get an _ERROR_ and are closed. Connections over Unix
	domain sockets are not limited. 0 means no limit. Defaults to 30.

*motd* <path>
	Path to the MOTD file. The bouncer MOTD is sent to clients which aren't
	bound to a specific network. By default, no MOTD is sent.

*upstream-user-ip* <cidr...>
	Enable per-user IP addresses. One IPv4 range and/or one IPv6 range can be
	specified in CIDR notation. One IP address per range will be assigned to
	each user and will be used as the source address when connecting to an
	upstream network.

	This can be useful to avoid having the whole bouncer banned from an upstream
	network because of one malicious user.

*disable-inactive-user* <duration>
	Disable inactive users after the specified duration.

	A user is inactive when the last downstream connection is closed.

	The duration is a positive decimal number followed by the unit "d" (days).
	For instance, "30d" disables users 30 days after they last disconnect from
	the bouncer.

*audit-log-expiry* <duration>
	Keep administrative audit entries for a positive decimal duration with a
	"d" suffix. The default is "90d". View entries in the web admin or through
	_nubbectl api server audit_.

*message-expiry* <duration>
	Automatically delete messages older than the specified duration.

	The duration is a positive decimal number followed by the unit "d"
	(days). For instance, "30d" deletes messages with timestamps older than
	30 days. Messages are deleted once per day. Use _History usage_ in the
	web admin or _nubbectl api server history-usage -expiry 30d_ to preview
	a policy before changing it.

	Note: When using _db sqlite3_ and _message-store db_, SQLite does not
	automatically reclaim disk space after deletion. Run _VACUUM_ manually
	to reclaim space.

	By default, messages are kept indefinitely.

*enable-user-on-auth* true|false
	Enable users when they successfully authenticate.

	This can be used together with _disable-inactive-user_ to seamlessly
	disable and re-enable users during lengthy inactivity.

	When external authentication is used (e.g. _auth oauth2_), bouncer users
	are automatically created after successful authentication.

*auth* <driver> ...
	Set the authentication method. By default, internal authentication is used.

	Supported drivers:

	*auth internal*
		Use internal authentication.
	*auth http* <url>
		Use external HTTP basic authentication. An HTTP POST request is made
		against the URL, passing the user credentials in an Authorization Basic
		header. The credentials are considered valid on HTTP 200; invalid on
		HTTP 403; and any other error code means an error occured.
	*auth oauth2* <url>
		Use external OAuth 2.0 authentication. The authorization server URL must
		be provided. The client ID and client secret can be provided as username
		and password in the URL. The authorization server must support OAuth 2.0
		Authorization Server Metadata (RFC 8414) and OAuth 2.0 Token
		Introspection (RFC 7662). The issuer in discovery must exactly match
		the configured URL with client credentials removed. Discovery and
		introspection require HTTPS. Redirects must stay on the original
		HTTPS host and port. JSON responses are limited to 1 MiB.
	*auth pam*
		Use PAM authentication.

*client-cert-auth* true|false
	Enable/disable client certificate authentication. By default, client
	certificate authentication is disabled because it bypasses external
	authentication methods and because it needs additional HTTP server
	configuration.

	When used behind a TCP reverse proxy, client certification authentication
	needs the PROXY protocol to be used with _PP2_SUBTYPE_SSL_CLIENT_CERT_
	support. When used behind an HTTP reverse proxy, client certificate
	authentication needs the _Client-Cert_ header field to be populated (RFC
	9440).

	Warning, enabling this option without proper HTTP reverse proxy support
	can result in broken setups where users can login but cannot upload files.

*upstream-insecure* allow|admin-only|deny
	Control whether networks may use insecure upstream connections: plain-text
	TCP (_irc+insecure://_ addresses) or TLS without certificate verification
	(the _-tls-insecure-skip-verify_ network option). TLS with a pinned
	certificate fingerprint (_-certfp_) is not considered insecure.

	- _allow_ (default): any user may use them
	- _admin-only_: only networks belonging to admin users may use them
	- _deny_: nobody may use them

	A plain-text network upgraded by the server's STS policy connects over
	TLS and is judged as TLS when it connects.

	The policy is checked when a network is created or updated (via
	BouncerServ or the _soju.im/bouncer-networks_ extension), and again each
	time nubbed connects to the upstream server. An update which keeps a
	network's existing insecure connection type is accepted, so that such a
	network can still be edited or disabled; nubbed refuses to connect to it
	and reports the reason as the network's last error. The policy can be
	changed with the HUP signal.

	At startup, nubbed logs a warning for each saved network that uses an
	insecure upstream connection.

*upstream-engine* <path>
	Connect to upstream IRC servers through a *nubbe-engine*(1) daemon
	listening on the Unix domain socket at _path_ (an optional _unix://_
	prefix is accepted; the path must be absolute).

	When configured, *nubbe-engine*(1) holds the TCP/TLS connections to IRC
	servers so that nubbed can be restarted or upgraded without networks
	seeing a quit or rejoin. Networks using _irc+unix://_ addresses are still
	dialed directly by nubbed.

	The directive is reloaded on HUP and applies to each network's next
	connection. When a network is stopped or reconnected, its session is
	closed on the engine it was dialed through, even if _upstream-engine_
	was changed or removed since.

	While nothing answers on the socket (the engine isn't running, or is
	restarting), each network retries every 2 seconds, and clients are
	told only once that has lasted 30 seconds.

	Keep the socket private (mode 0600, owned by the same user as nubbed):
	anyone able to open it controls every upstream IRC connection.

*upstream-flood* <delay> <burst>
	Pace the lines nubbed sends to each upstream IRC server, so that a client
	paste or a plugin burst does not get the connection closed for flooding.
	Each connection has a token bucket: _burst_ lines may be sent at once,
	then one line per _delay_ (a duration such as _2s_). A _delay_ of _0_
	disables pacing. Defaults to _2s 10_.

	Up to 512 lines wait in each connection's queue without blocking the
	user's other networks and clients. Replies to the server's PING are sent
	ahead of the queue. Pacing is turned off for servers that advertise the
	_soju.im/SAFERATE_ ISUPPORT token.

	The directive is reloaded on HUP and applies to each network's next
	connection.

*plugin* <name> [{ ... }]
	Enable a compiled-in plugin. Can be specified multiple times; plugins are
	invoked in the order they appear in the configuration file. Plugin names
	must be non-empty, unique, and match a plugin compiled into nubbed.

	Child directives inside the block are passed as key-value configuration to
	the plugin. Repeated keys and multiple parameters are combined in order.

	Example:

	```
	plugin highlight {
		keyword alert
		keyword "production down"
	}
	```

	Bundled plugins (see <https://klppl.github.io/nubbe/plugins/> for each
	one's per-user settings and commands):

	- _autoop_: auto-op (+o) and auto-voice (+v) for trusted nick!user@host masks
	- _autoreply_: replies once to private messages while the user is away
	- _clientnotify_: notices when a client logs in from a new IP address
	- _fail2ban_: bans IP addresses after repeated failed logins
	- _fish_: FiSH (Blowfish) encryption of channels and private messages
	- _flooddetach_: pauses forwarding flooding channels to clients until traffic calms down (opt-in)
	- _highlight_: server-wide and per-user highlight rules with a persistent highlight inbox
	- _ignore_: drops messages from ignored masks (timed, per-channel, optional SILENCE)
	- _kickrejoin_: rejoins channels after a kick with delay and max attempts (opt-in)
	- _nickserv_: identifies to NickServ and regains the nick
	- _qauth_: logs in to QuakeNet's Q and sets the hidden host mode
	- _watch_: last-seen times and alerts for chosen nicks
	- _webhook_: push notifications to ntfy, Discord, Slack or any URL (routing, custom headers, quiet hours)

	Only these plugins take options in the block; the others accept none:

	*fail2ban*
		*count* <n>: failed logins within *window* that trigger a ban (1 to
		1024, default 5). *timeout* <duration>: ban duration (default 15m).
		*window* <duration>: period failures are counted over (default
		15m). *allow* <ip-or-cidr...>: addresses never banned; may be
		repeated. Active bans are persisted in the database across restarts
		and configuration changes.

	*highlight*
		*keyword* <text...>: a keyword that triggers a notice from
		BouncerServ when it appears in a message. Repeat for more keywords.

	*webhook*
		*allow-private-targets* true|false: allow webhook URLs that resolve
		to private or local addresses, such as a self-hosted ntfy on the LAN
		(default false).

	nubbed applies plugin directive changes on HUP. Administrators may also load
	and configure plugins from the web admin interface or with _nubbectl api
	server plugin_. These entries persist in the database and run after plugins
	from the configuration file, which take precedence over an entry with the
	same name.

# SECURITY

Prefer TLS upstream connections (the default). To connect to a server with a
self-signed or otherwise untrusted certificate, pin its fingerprint with
_-certfp_: the connection stays authenticated and fails if the certificate
changes. _-tls-insecure-skip-verify_ accepts any certificate, so traffic can
be intercepted by anyone on the network path; use it only as a last resort.
Each connection made with verification disabled, and each plain-text
connection, is logged as a warning. Administrators can restrict both with the
_upstream-insecure_ directive.

Plain-text listeners should only be bound to loopback addresses, typically
behind a TLS-terminating reverse proxy.

Lines from clients are limited to 8703 bytes (8191 bytes of IRCv3 tags plus
a 512-byte message), and lines from upstream servers to 1 MiB. A connection
that sends a longer line, or a line with tags but no command, is closed.

# IRC SERVICE

Nubbe exposes an IRC service called *BouncerServ* to manage the bouncer.
Commands can be sent via regular private messages
(_/msg BouncerServ <command> [args...]_). Commands may be written in full or
abbreviated form, for instance *network* can be abbreviated as *net* or just
*n*.

The service also answers to _\*nubbe_ and _\*status_ (for people used to
ZNC), and replies from the name it was addressed as. Mistyped commands get a
suggestion.

Commands are parsed according the POSIX shell rules. In particular, words can
be quoted (via double or single quotes) and a backslash escapes the next
character.

*help* [topic]
	Show the command topics. With a _topic_ (such as *network* or *plugin*),
	list its commands; with a full command, show its usage.

*plugin* [<plugin> [on|off|default|set|reset|run|...] [args...]]
	Short forms for working with plugins. Without arguments, list the
	plugins. With a plugin name (or just the plugin name as the command, for
	instance *fish*), show everything about it: its state, settings, data,
	actions and commands. *plugin* <plugin> *on*, *off* and *default* are
	*plugin enable*, *disable* and *inherit*; *set*, *reset* and *run* are the
	commands below. Any other word runs one of the plugin's own commands, for
	instance *plugin watch seen bob*, or, if it names a setting, sets it:
	*plugin qauth username alx* is *plugin qauth set username alx*.

	The word *plugin* can be left out: *qauth username alx*, *fish on* and
	*watch help* work too. A plugin's own command of two or more words
	takes precedence, so *qauth set* <username> <password> stays qauth's
	command. When the client is connected to a
	network, per-network settings, data and actions use that network unless
	*-network* is given.

	The _nickserv_ setting *keep-nick* also accepts *keepnick*. The
	_qauth_ setting *hide-host* also accepts *hidehost*. Both spellings
	address the same stored setting. Earlier plugin action keys still
	work in requests from open forms and scripts.

*network create* *-addr* <addr> [options...]
	Connect to a new network at _addr_. _-addr_ is mandatory.

	_addr_ supports several connection types:

	- _[ircs://]<host>[:port]_ connects with TLS over TCP
	- _irc+insecure://<host>[:port]_ connects with plain-text TCP, or with
	  TLS while the server's IRCv3 STS policy for that host applies (the
	  policy is saved per network once received over TLS)
	- _irc+unix:///<path>_ connects to a Unix socket

	For example, to connect to Libera Chat:

	```
	net create -addr irc.libera.chat
	```

	Other options are:

	*-name* <name>
		Short network name. This will be used instead of _addr_ to refer to the
		network.

	*-username* <username>
		Connect with the specified username. By default, the nickname is used.

	*-pass* <pass>
		Connect with the specified server password.

	*-realname* <realname>
		Connect with the specified real name. By default, the account's realname
		is used if set, otherwise the network's nickname is used.

	*-certfp* <fingerprint>
		Instead of using certificate authorities to check the server's TLS
		certificate, check whether the server certificate matches the provided
		fingerprint. This can be used to connect to servers using self-signed
		certificates. The fingerprint format is SHA512. An empty string
		removes any previous fingerprint.

		The following command can be used to fetch the certificate fingerprint
		of an IRC server:

		```
		openssl s_client -connect irc.example.org:6697 -verify_quiet </dev/null | openssl x509 -fingerprint -sha512 -noout -in /dev/stdin
		```

		When set, the fingerprint check takes precedence over
		_-tls-insecure-skip-verify_.

	*-tls-insecure-skip-verify* true|false
		Disable TLS certificate verification for an _ircs://_ network. This is
		insecure: anyone able to intercept the connection can impersonate the
		server and read or modify the traffic, including passwords. Prefer
		pinning the server certificate with _-certfp_, which also works with
		self-signed certificates. Ignored if _-certfp_ is set or if the address
		isn't _ircs://_. By default, certificates are verified.

		A warning is logged on every connection made with this option. The
		server administrator may forbid it with the _upstream-insecure_
		directive.

	*-proxy* <url>
		Connect through a SOCKS5 proxy, given as
		_socks5://[user:pass@]host:port_ (_socks5h://_ is accepted as an
		alias; the port defaults to 1080). The proxy resolves the server's
		host name, so DNS lookups for the IRC server go through the proxy
		too and Tor _.onion_ addresses work. An empty string connects
		directly. Not allowed with _irc+unix://_ addresses; _upstream-user-ip_
		does not apply. With _upstream-engine_, *nubbe-engine*(1) dials the
		proxy.

		Commands and the admin interfaces show the proxy password as
		_xxxxx_. Sending that redacted value back keeps the stored password.

	*-nick* <nickname>
		Connect with the specified nickname. By default, the account's username
		is used.

	*-auto-away* true|false
		Enable or disable the auto-away feature. If the feature is enabled, the
		user will be marked as away when all clients are disconnected from the
		bouncer. By default, auto-away is enabled.

	*-away-message* <message>
		Override the auto-away reason for this network. Leave empty to inherit
		the user's away message (or the default "Auto away").

	*-away-delay* <duration|seconds|inherit>
		Override how long to wait after the last client disconnects before
		marking this network away (for example _2m_, _30s_, _0_ for immediate,
		or _inherit_ / _-1_ to use the user's setting).

	*-away-nick* <nick>
		Override the nickname used while auto-away on this network. Supports
		_%nick%_ expansion (for example _%nick%\_away_), truncated to the
		server's _NICKLEN_ if advertised, and restores the previous nick when
		a client reconnects. Leave empty to inherit the user's away nick.

	*-buffextras* true|false|inherit
		Override whether stored channel events (JOIN, PART, QUIT, KICK, TOPIC,
		MODE, NICK) are replayed as _NOTICE_ lines from _\*buffextras_ for
		clients that do not negotiate _draft/event-playback_. _inherit_ uses
		the user's setting.

	*-enabled* true|false
		Enable or disable the network. If the network is disabled, the bouncer
		won't connect to it. By default, the network is enabled.

	*-ignore-limit* true|false
		Ignore the max networks limit for this command.
		Only admin users can ignore the limit.

	*-connect-command* <command>
		Add a raw IRC perform command to run in order after registration and
		authentication (including plugin join holds such as _nickserv_ and
		_qauth_), before saved channels are joined. Supports _%nick%_,
		_%username%_, _%realname%_, _%network%_, and _%%_ placeholders.

		For instance, to set a user mode after connecting:

		```
		"MODE %nick% +i"
		```

		The flag can be specified multiple times to set the full ordered list.
		To clear all commands, set it to the empty string. Use _network perform_
		to inspect (redacted) and edit individual commands without reconnecting.

*network update* [name] [options...]
	Update an existing network. The options are the same as the
	_network create_ command.

	When this command is executed, nubbed will disconnect and re-connect to the
	network.

	If _name_ is not specified, the current network is updated.

*network delete* [name]
	Disconnect and delete a network.

	If _name_ is not specified, the current network is deleted.

*network quote* [name] <command>
	Send a raw IRC line as-is to a network.

	If _name_ is not specified, the command is sent to the current network.

*network perform list* [-network name]
	List the ordered perform (connect) commands for a network with credentials
	redacted.

*network perform add* [-network name] [-index N] <command>
	Append a raw IRC perform command (or insert at 1-based position _N_).
	Placeholders _%nick%_, _%username%_, _%realname%_, _%network%_, and _%%_
	are expanded when the command runs after registration and authentication.

*network perform remove* [-network name] <N>
	Remove perform command number _N_ (1-based).

*network perform move* [-network name] <from> <to>
	Move a perform command from 1-based position _from_ to _to_.

*network perform clear* [-network name]
	Remove all perform commands for a network.

*network status*
	Show a list of saved networks and their current status. Networks not using
	certificate-verified TLS are tagged "pinned" (_-certfp_), "TLS unverified"
	(_-tls-insecure-skip-verify_) or "plain-text" (_irc+insecure://_);
	"TLS via STS" when a plain-text network was upgraded by the server's STS
	policy.
	Networks with a proxy are tagged "via proxy <host:port>". With
	_upstream-engine_, a connected network also says whether its connection
	is new or was resumed through *nubbe-engine*(1), how long it was
	detached, how many buffered lines were replayed, and whether the buffer
	overflowed so that messages may have been missed. After the engine lost
	the connection, it says how many saved messages *nubbe-engine*(1)
	recovered (_-buffer-dir_).

*channel status* [options...]
	Show a list of saved channels and their current status.

	Options:

	*-network* <name>
		Only show channels for the specified network. By default, only the
		channels in the current network are displayed.

*channel create* <name> [options...]
	Join a new channel.

	Joining a channel should usually be done with a simple join from the client,
	but this command can be used to join another user to a channel when used with
	_user run_.

	Options are:

	*-detached* true|false
		Attach or detach this channel.

		A detached channel is joined but is hidden by the bouncer. This is
		useful to e.g. collect logs and highlights in low-interest or
		high-traffic channels.

	*-key* <key>
		Set the channel key used when joining the channel. An empty value
		clears it.

	*-relay-detached* <mode>
		Set when to relay messages from detached channels to the user with a BouncerServ NOTICE.

		Modes are:

		*message*
			Relay any message from this channel when detached.

		*highlight*
			Relay only messages mentioning you when detached.

		*none*
			Don't relay any messages from this channel when detached.

		*default*
			Currently same as *highlight*. This is the default behaviour.

	*-reattach-on* <mode>
		Set when to automatically reattach to detached channels.

		Modes are:

		*message*
			Reattach to this channel when any message is received.

		*highlight*
			Reattach to this channel when any message mentioning you is received.

		*none*
			Never automatically reattach to this channel.

		*default*
			Currently same as *none*. This is the default behaviour.

	*-detach-after* <duration>
		Automatically detach this channel after the specified duration has elapsed without receving any message corresponding to *-detach-on*.

		Example duration values: *1h30m*, *30s*, *2.5h*.

		Setting this value to 0 will disable this behaviour, i.e. this channel will never be automatically detached. This is the default behaviour.

	*-detach-on* <mode>
		Set when to reset the auto-detach timer used by *-detach-after*, causing it to wait again for the auto-detach duration timer before detaching.
		Joining, reattaching, sending a message, or changing any channel option will reset the timer, in addition to the messages specified by the mode.

		Modes are:

		*message*
			Receiving any message from this channel will reset the auto-detach timer.

		*highlight*
			Receiving any message mentioning you from this channel will reset the auto-detach timer.

		*none*
			Receiving messages from this channel will not reset the auto-detach timer. Sending messages or joining the channel will still reset the timer.

		*default*
			Currently same as *message*. This is the default behaviour.

*channel update* <name> [options...]
	Update the options of an existing channel. The options are the same as the
	_channel create_ command.

*channel delete* <name>
	Leave and forget a channel.

*plugin list* [options...]
	Show the plugins loaded on this server, whether each one is enabled for
	you, and whether that is your choice or inherited. Without options, shows
	the state for all your networks.

	Options are:

	*-network* <name>
		Show the state for one network.

*plugin show* <plugin> [options...]
	Show a plugin's description, state and settings for all your networks and
	for the current network (or the one given with *-network*). Secret
	settings only show whether a value is set.

*plugin enable* <plugin> [options...]++
*plugin disable* <plugin> [options...]
	Enable or disable a plugin for all your networks, or with *-network* only
	for one network. A per-network choice overrides the choice for all
	networks, which overrides the plugin default (enabled, except for opt-in
	plugins).

*plugin inherit* <plugin> [options...]
	Remove the enable/disable choice for all your networks, or with
	*-network* for one network.

*plugin set* <plugin> <key> <value...> [options...]
	Change a plugin setting. For list settings, each value is one item (quote
	items containing spaces); for other settings, the values are joined with
	spaces. Per-network settings apply to the current network unless
	*-network* is given.

*plugin reset* <plugin> <key> [options...]
	Reset a plugin setting to its default.

*plugin ui* <plugin> [-network <name>] [-server]
	Show a plugin's panels (tables) and actions (with their fields) for all
	your networks, one network, or the whole server (*-server*, admins only).
	Row buttons are shown as the arguments of *plugin run*.

*plugin run* <plugin> <action> [key=value...] [-network <name>] [-server] [-yes]
	Run a plugin action in the same scopes. Repeating a key builds a list
	value. Actions asking for confirmation need *-yes*.

*device-certificate status*
	Show a list of saved device certificates.

*device-certificate create* [options...]
	Create a new device certificate.

	Options are:

	*-fingerprint* <fingerprint>
		The device certificate fingerprint, as a hex-encoded SHA-512 hash of the
		certificate. Optional, defaults to the current TLS client certificate,
		if any.

	*-label* <label>
		A short name for the device certificate, used for display.

*device-certificate delete* <fingerprint>
	Delete a device certificate.

*certfp generate* [options...]
	Generate self-signed certificate and use it for authentication (via SASL
	EXTERNAL).

	Generates a 3072-bit RSA private key by default.

	Note, reconnection to the upstream network is required to use the newly
	generated certificate.

	Options are:

	*-network* <name>
		Select a network. By default, the current network is selected, if any.

	*-key-type* <type>
		Private key algorithm to use. Valid values are: _rsa_, _ecdsa_ and
		_ed25519_. _ecdsa_ uses the NIST P-521 curve.

	*-bits* <bits>
		Size of RSA key to generate. Ignored for other key types.

*certfp fingerprint* [options...]
	Show SHA-1 and SHA-256 fingerprints for the certificate
	currently used with the network.

	Options are:

	*-network* <name>
		Select a network. By default, the current network is selected, if any.

*certfp stage* [options...]
	Generate a pending certificate without replacing the active one, so that
	its fingerprint can be registered with the network's services (for example
	_/msg NickServ CERT ADD <SHA-512 fingerprint>_) first. Takes the same
	options as *certfp generate*.

*certfp activate* [-network <name>]
	Make the pending certificate the active one and enable SASL EXTERNAL. The
	previous certificate becomes the pending one, so running the command again
	rolls back. Takes effect on the next connection to the network.

*certfp status* [-network <name>]
	Show the fingerprints and expiry of the active and pending certificates.

*certfp discard* [-network <name>]
	Delete the pending certificate.

	Importing an existing certificate and key needs the web admin or
	*nubbectl api cert import*.

*sasl status* [options...]
	Show current SASL status.

	Options are:

	*-network* <name>
		Select a network. By default, the current network is selected, if any.

*sasl set-plain* [options...] <username> <password>
	Set SASL PLAIN credentials.

	Note, reconnection to the upstream network is required to apply the new
	settings.

	Options are:

	*-network* <name>
		Select a network. By default, the current network is selected, if any.

*sasl set-scram* [options...] <username> <password>
	Set SASL SCRAM-SHA-256 credentials. SCRAM proves the password to the
	server without sending it. The password itself is stored, as the server
	picks the salt at each login. If the server does not offer the
	mechanism, no SASL authentication is attempted.

	Note, reconnection to the upstream network is required to apply the new
	settings.

	Options are:

	*-network* <name>
		Select a network. By default, the current network is selected, if any.

	*-sha512*
		Use SCRAM-SHA-512 instead.

*sasl reset* [options...]
	Disable SASL authentication and remove stored credentials.

	Note, reconnection to the upstream network is required to apply the new
	settings.

	Options are:

	*-network* <name>
		Select a network. By default, the current network is selected, if any.

*history targets* [-network <name>]
	List the channels and nicks with stored history, newest first. Needs the
	_db_ or _fs_ message store.

*history search* [options...] <text>
	Search stored PRIVMSG and NOTICE messages and show the newest matches,
	oldest first.

	Options are:

	*-network* <name>
		Select a network. By default, the current network is selected, if any.

	*-in* <target>
		Only search this channel or nick. By default, all targets are searched.

	*-from* <nick>
		Only match messages sent by this nick. The text may then be empty.

	*-limit* <N>
		Show at most N matches (1-100, default 20).

*history export* [options...] <target>
	Export the history of a channel or nick. With *file-upload* set, the
	export is stored as an upload of the account and the reply is its download
	link, which anyone with the link can open. Without uploads, the reply is the
	message count and the newest 10 messages.

	Options are:

	*-network* <name>
		Select a network. By default, the current network is selected, if any.

	*-format* text|json
		Export format (default text).

	*-limit* <N>
		Export only the newest N messages (default and maximum 50000).

*user uploads* [username]
	List the account's filesystem uploads and storage usage.

*user delete-upload* <upload-id> [username]
	Delete a filesystem upload. Only administrators can target other accounts.

*server history-usage* [duration]
	Show message counts and storage by network. Preview the configured
	expiry or a proposed duration such as _30d_. Use _0_ to preview disabling
	expiry.

*app-password create* <device-name> [username]
	Create a per-device password for IRC PASS or SASL PLAIN. Copy it from
	the response. It is shown once.

*app-password list* [username]
	List app password IDs and device names.

*app-password revoke* <id> [username]
	Invalidate the credential and close IRC sessions that use it.

*user history-usage* [username]
	Show history storage and the current expiry preview for an account.

*server uploads*
	Show total filesystem upload usage and quota. Administrators only.

*user sessions* [username]
	List active IRC clients and browser sessions, with the session ID, client
	name, IP and start time.

*user revoke-session* <session-id|all> [username]
	Revoke the specified session, or all sessions for the account.
	Only administrators can target other accounts.

*user status* [username]
	Show a list of users on this server. Only admins can query this information.

	If _username_ is specified, statistics are only displayed for this user.

*user create* -username <username> -password <password> [options...]
	Create a new Nubbe user. Only admin users can create new accounts.
	The _-username_ and _-password_ flags are mandatory.

	Options are:

	*-username* <username>
		The bouncer username. This cannot be changed after the user has been
		created.

	*-password* <password>
		The bouncer password.

	*-disable-password*
		Disable password authentication. The user will be unable to login.

	*-admin* true|false
		Make the new user an administrator.

	*-nick* <nick>
		Set the user's nickname. This is used as a fallback if there is no
		nickname set for a network.

	*-realname* <realname>
		Set the user's realname. This is used as a fallback if there is no
		realname set for a network.

	*-away-message* <message>
		Set the user's default auto-away reason when all clients disconnect.
		Empty uses "Auto away".

	*-away-delay* <duration|seconds>
		Set the default delay after the last client disconnects before marking
		networks away (for example _2m_, _30s_, or _0_ for immediate).

	*-away-nick* <nick>
		Set an optional default nickname while auto-away. Supports _%nick%_
		expansion (for example _%nick%\_away_). Restored when a client attaches.

	*-buffextras* true|false
		Opt in to replaying stored channel events (JOIN, PART, QUIT, KICK,
		TOPIC, MODE, NICK) as _NOTICE_ lines from _\*buffextras_ (with original
		_@time_ when _server-time_ is enabled) during backlog and _CHATHISTORY_
		replay for clients that do not negotiate _draft/event-playback_.
		Disabled by default.

	*-enabled* true|false
		Enable or disable the user. If the user is disabled, the bouncer will
		not connect to any of their networks, and downstream connections will
		be immediately closed. By default, users are enabled.

	*-max-networks* <max-networks>
		Set a limit on the number of enabled networks this user can use. A limit
		of 0 means no network, and -1 means to default to the global
		_max-user-networks_ configuration value.

*user update* [username] [options...]
	Update a user. The options are the same as the _user create_ command.

	If _username_ is omitted, the current user is updated. Only admins can
	update other users.

	A password change invalidates browser sessions and disconnects other IRC
	clients. Pass *-revoke-all-sessions* to also disconnect the issuing client.

	Not all flags are valid in all contexts:

	- The _-username_ flag is never valid, usernames are immutable.
	- The _-nick_ and _-realname_ flag are only valid when updating the current
	  user.
	- The _-admin_, _-enabled_ and _-max-networks_ flags are only valid when
	  updating another user.

*user delete* <username> [confirmation token]
	Delete a Nubbe user.

	Only admins can delete other users.

*user run* <username> <command...>
	Execute a command as another user.

	Only admins can use this command.

*server status*
	Show some bouncer statistics. Only admins can query this information.

*server notice* <message>
	Broadcast a notice. All currently connected bouncer users will receive the
	message from the special _BouncerServ_ service. Only admins can broadcast a
	notice.

*server settings*
	Show the server title, MOTD and network limit and whether each one comes
	from the configuration file or was set at runtime.

*server set* <title|motd|max-user-networks> <value...>
	Change a server setting right away. The value is stored in the database
	and overrides the configuration file.

*server reset* <title|motd|max-user-networks>
	Go back to the configuration file value of a server setting.

*server plugin list*
	List the plugins built into Nubbe, loaded or not.

*server plugin show* <plugin>
	Show a plugin's server options.

*server plugin load* <plugin> [key=value...]
	Load a plugin for everyone without a restart. The choice and options are
	stored in the database. Repeat a key to give a list.

*server plugin unload* <plugin>
	Unload a plugin. Users' settings and data are kept.

*server plugin set* <plugin> <key> <value...>++
*server plugin reset* <plugin> <key>
	Change or reset one server option of a loaded plugin.

	Plugins loaded by a *plugin* directive in the configuration file can't be
	changed with these commands. All *server* commands are for admins only.

*server debug* <on|off> [username [network]]
	Enable/disable debug logging (this will leak sensitive information).

	Without _username_, this changes the global log level and overrides any
	value passed to nubbed in _-debug_. Turning it off restores the
	configured _log-level_.

	With _username_, debug messages are logged only for that user, or only
	for the given network of that user, regardless of the global log level.
	Multiple targets can be enabled at once. Targets are saved in the
	database and restored on restart; they are removed when the user is
	deleted. A network target follows the network when it is renamed.

	To watch traffic without logging it, use the web admin traffic inspector
	or *nubbectl api traffic*, which redact credentials.

	Only admins can use this command.

*server debug status*
	Show the global log level and the enabled per-user debug targets.

# AUTHORS

Nubbe is an independent fork of soju, originally written by Simon Ser and the
soju contributors. For more information about Nubbe development, see
<https://github.com/klppl/nubbe>.

# BACKUP AND RESTORE

Stop nubbed and other writers before taking a coordinated snapshot of the
database, filesystem history, uploads and configuration. See
https://klppl.github.io/nubbe/backup for SQLite and PostgreSQL procedures.

# SEE ALSO

*nubbe-engine*(1), *nubbectl*(1)
