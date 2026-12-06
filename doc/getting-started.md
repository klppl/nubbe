# Getting started

## Server side

Nubbe is not packaged by distributions yet: compile it from source (see the
[README]). This installs the `nubbed` daemon and the `nubbectl` and `nubbedb`
tools.

Nubbe's configuration file (located at `/etc/nubbe/config`) needs to be adjusted
to enable TLS. This can be done in several ways:

- By setting up a reverse proxy which takes care of terminating TLS
  connections, and configuring Nubbe to listen on local unencrypted connections
  on port 6667:

      listen irc://localhost

- By specifying the path to the TLS certificate in the Nubbe configuration file:

      tls <cert> <key>

  The certificate must be readable by `nubbed`, and `nubbed` needs to be
  reloaded when the certificate is renewed.

Some [user-contributed guides] are available for popular reverse proxies and
TLS certificate tools.

Next, create an initial user:

    nubbedb create-user <nubbe username> -admin

Once TLS is set up and an initial user has been created, `nubbed` can be started
(e.g. via systemd or another supervisor daemon).

If you're migrating from ZNC, a tool is available to import users, networks and
channels from a ZNC config file:

    go run ./contrib/znc-import <znc config file>

## Client side

### Client supporting `soju.im/bouncer-networks`

If you are using a client supporting the `soju.im/bouncer-networks` IRC
extension (see the [client list]), then you can just connect to Nubbe with your
username and password.

If your client doesn't provide a UI to manage IRC networks, you can talk to
`BouncerServ`. See the _IRC SERVICE_ section of the [man page] or use
`/msg BouncerServ help`.

### Other clients

You will need to setup one separate server in your client for each server you
want Nubbe to connect to.

The easiest way to get started is to specify the IRC server address directly in
the username in the client configuration. For example to connect to Libera Chat,
your username will be: `<nubbe username>/irc.libera.chat`. Also set your Nubbe
password in the password field of your client configuration.

This will autoconfigure Nubbe by adding a network with the address
`irc.libera.chat` and then autoconnect to it. You will now be able to join
any channel like you would normally do.

For more advanced configuration options, you can talk to `BouncerServ`. See the
_IRC SERVICE_ section of the [man page] or use `/msg BouncerServ help`.

If you intend to connect to the bouncer from multiple clients, you will need to
append a client name in your username. For instance, to connect from a laptop
and a workstation, you can setup each client to use the respective usernames
`<nubbe username>/irc.libera.chat@laptop` and
`<nubbe username>/irc.libera.chat@workstation`.

[README]: ../README.md
[user-contributed guides]: ../contrib/README.md
[man page]: nubbed.1.scd
[client list]: ../contrib/clients.md
