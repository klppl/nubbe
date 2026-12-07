# Clients

This page describes how to configure IRC clients to better integrate with Nubbe.

Also see the [IRCv3 support tables] for a more general list of clients.

Below is a summary support table with chathistory and Nubbe-supported IRC
extensions.

| Client       | [chathistory] | [bouncer-networks] | [filehost] | [metadata] | [search] | [webpush] |
|--------------|---------------|--------------------|------------|------------|----------|-----------|
| [gamja]      | ✓             | ✓                  | ✓          | ✗          | ✗        | ✗         |
| [goguma]     | ✓             | ✓                  | ✓          | ✓          | ✗        | ✓         |
| [Halloy]     | ✓             | ✓                  | ✗          | ✗          | ✗        | N/A       |
| [senpai]     | ✓             | ✓                  | ✓          | ✓          | ✓        | N/A       |
| [Weechat]    | ✗             | ✓ †                | ✗          | ✗          | ✗        | N/A       |

† With a third-party plugin

# catgirl

catgirl doesn't implement cap-3.2, so many capabilities will be disabled.
catgirl developers have publicly stated that supporting bouncers such as Nubbe
is a non-goal.

# [Emacs]

There are two clients provided with Emacs. They require some setup to work
properly.

## Erc

Create an interactive function for connecting:

```elisp
(defun run-erc ()
  (interactive)
  (erc-tls :server "<server>"
           :port 6697
           :nick "<nick>"
           :user "<username>/irc.libera.chat" ;; Example with Libera.Chat
           :password "<password>"))
```

Then run `M-x run-erc`.

## Rcirc

The only thing needed here is the general config:

```elisp
(setq rcirc-server-alist
      '(("<server>"
         :port 6697
         :encryption tls
         :nick "<nick>"
         :user-name "<username>/irc.libera.chat" ;; Example with Libera.Chat
         :password "<password>")))
```

Then run `M-x irc`.

## Circe

Circe is not provided with Emacs and so must be installed using a package manager, such as `use-package`.

```elisp
(use-package circe
  :custom
  (circe-network-options
   '(("Network"
      :host "<server>"
      :port 6697
      :tls t
      :nick "<nick>"
      :sasl-username "<username>/irc.libera.chat" ;; Example with Libera.Chat
      :sasl-password "<password>")))))
```

Then run `M-x circe`

# [gamja]

gamja was designed together with soju, and works well with Nubbe through its
shared `soju.im` extensions. gamja supports many IRCv3 features including chat
history. gamja also provides UI to manage Nubbe networks via the
`soju.im/bouncer-networks` extension.

# [glirc]

Although glirc has support for some IRCv3 features, it does not support the
chathistory and the `soju.im/bouncer-networks` extensions as of version 2.41.
Here's an example configuration that should make glirc work with Nubbe:

```
defaults:
  hostname: "nubbe_server_hostname"
  nick: "network_nickname"
  password: "nubbe_password"
  port: 6697

servers:
  * name: "libera"
    username: "nubbe_username/nubbe_network_name"
```

# [goguma]

Much like gamja, goguma was designed together with soju, and works well with
Nubbe through its shared `soju.im` extensions. goguma supports many IRCv3
features including chat history. goguma should seamlessly connect to all
networks configured in Nubbe via the `soju.im/bouncer-networks` extension.

# [Halloy]

Halloy has support for many IRCv3 features including chat history. As of release
2025.9, it has full support for `soju.im/bouncer-networks`. When connecting to
Nubbe as a client authenticated with sasl, all bounced servers will be
automatically added.

Below is an example configuration to connect to Nubbe:
```toml
[servers.nubbe]
nickname = "nubbe_username"
server = "nubbe_hostname"
[servers.nubbe.sasl.plain]
username = "nubbe_username"
password = "nubbe_password"
```

For more details, see Halloy's [guide on connecting to soju] (which also applies
to Nubbe) and [server chathistory] docs.

# [Hexchat]

Hexchat has support for a small set of IRCv3 capabilities. To prevent
automatically reconnecting to channels parted from Nubbe, and prevent buffering
outgoing messages:

    /set irc_reconnect_rejoin off
    /set net_throttle off

# [irssi]

To connect irssi to a network, for example Libera Chat:

    /network add -user <nubbe user>/irc.libera.chat libera
    /server add -auto -tls -network libera <nubbe ip or hostname> <nubbe port> <nubbe password>

Then, to actually connect:

    /connect libera

# [senpai]

senpai is developed with soju in mind, and works well with Nubbe through its
shared `soju.im` extensions. senpai supports many IRCv3 features including chat
history. senpai should seamlessly connect to all networks configured in Nubbe
via the `soju.im/bouncer-networks` extension.

# [Weechat]

A third-party [soju.py] Weechat script (written for soju) is available to
provide better integration via the `soju.im/bouncer-networks` extension. Once a
single connection to Nubbe is set up in Weechat, the script automatically
connects to all of your configured networks.

Additionally, [read_marker.py] can be enabled to synchronize the read marker
between multiple clients.

On WeeChat 3.2-, no IRCv3 capabilities are enabled by default. To enable them:

    /set irc.server_default.capabilities account-notify,away-notify,cap-notify,chghost,extended-join,invite-notify,multi-prefix,server-time,userhost-in-names
    /save
    /reconnect -all

See `/help cap` for more information.

[IRCv3 support tables]: https://ircv3.net/software/clients
[chathistory]: https://ircv3.net/specs/extensions/chathistory
[bouncer-networks]: ../docs/dev/ext/bouncer-networks.md
[filehost]: ../docs/dev/ext/filehost.md
[metadata]: ../docs/dev/ext/metadata.md
[search]: ../docs/dev/ext/search.md
[webpush]: ../docs/dev/ext/webpush.md
[gamja]: https://codeberg.org/emersion/gamja
[goguma]: https://codeberg.org/emersion/goguma
[senpai]: https://sr.ht/~delthas/senpai/
[Weechat]: https://weechat.org/
[soju.py]: https://weechat.org/scripts/source/soju.py.html/
[read_marker.py]: https://weechat.org/scripts/source/read_marker.py.html/
[Halloy]: https://halloy.chat/
[guide on connecting to soju]: https://halloy.chat/guides/connect-with-soju.html
[server chathistory]: https://halloy.chat/configuration/servers/#chathistory
[Hexchat]: https://hexchat.github.io/
[hexchat password length fix]: https://github.com/hexchat/hexchat/commit/778047bc65e529804c3342ee0f3a8d5d7550fde5
[Emacs]: https://www.gnu.org/software/emacs/
[irssi]: https://irssi.org/
[glirc]: https://github.com/glguy/irc-core
