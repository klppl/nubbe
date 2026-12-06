# Setting up tlstunnel with Nubbe

[tlstunnel] can be used in front of Nubbe to take care of TLS.

## tlstunnel configuration

```
frontend {
	listen irc.example.org:6697
	backend tcp+proxy://localhost:6667
	protocol irc
}
```

## Nubbe configuration

```
listen irc+insecure://localhost
accept-proxy-ip localhost
```

[tlstunnel]: https://codeberg.org/emersion/tlstunnel
