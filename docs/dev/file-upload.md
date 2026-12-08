---
title: "File uploads"
parent: Development
nav_order: 6
---

# Setting up file uploads

Add the `file-upload` directive to your configuration file:

    file-upload fs ./uploads

The filesystem driver stores files in one directory per account. Account
names must be single directory names, and storage remains confined to the
configured directory even if it contains symlinks.

Ensure an HTTP listener is set up. For instance, when using an HTTP reverse
proxy:

    listen http://localhost:8080

Configure your HTTP reverse proxy to forward requests to Nubbe. In particular,
`/socket`, `/uploads` and `/uploads/*` need to be forwarded.

Ensure your hostname is correctly configured. If the `hostname` directive
matches your HTTP server hostname (ie, your HTTP server can be reached via
`https://<hostname>`), there is nothing to do. For more complex setups, the
`http-ingress` directive can be used.
