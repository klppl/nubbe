---
title: "File uploads"
parent: Development
nav_order: 6
---

# Setting up file uploads

Add the `file-upload` directive to your configuration file:

    file-upload fs ./uploads

Uploads require an existing, enabled Nubbe account, including when using an
external authentication provider. The filesystem driver stores new files
under an account-specific directory keyed by database ID and creation time.
Existing download URLs continue to work. Filesystem access is confined to the
configured directory.

Ensure an HTTP listener is set up. For instance, when using an HTTP reverse
proxy:

    listen http://localhost:8080

Configure your HTTP reverse proxy to forward requests to Nubbe. In particular,
`/socket`, `/uploads` and `/uploads/*` need to be forwarded.

Ensure your hostname is correctly configured. If the `hostname` directive
matches your HTTP server hostname (ie, your HTTP server can be reached via
`https://<hostname>`), there is nothing to do. For more complex setups, the
`http-ingress` directive can be used.

## Storage management

The existing account directory identifies upload ownership. Files in legacy
name-based directories still work and count toward global usage. They have no
account association. Account deletion leaves files subject to expiry and
global quota. Use one Nubbe writer per upload directory.

The filesystem driver reserves quota before reading the HTTP body. It stages
writes in a private directory on the same filesystem and publishes completed
files atomically. Failed requests remove staged files. The first upload after a
restart cleans up any abandoned staging files. Reservations are shared with
requests started before a config reload. Usage reports committed logical bytes.

See the [operator settings](../configuration#filesystem-uploads).
