---
title: Development
nav_order: 12
has_children: true
permalink: /dev/
---

# Development

For people working on Nubbe itself or writing plugins. The code layout:

| Path | What |
|---|---|
| `cmd/` | `nubbed` (daemon), `nubbe-engine`, `nubbectl`, `nubbedb` |
| `internal/bouncer/` | The bouncer core: upstream and downstream connections, users, BouncerServ, plugin host |
| `internal/engineproto/`, `internal/engine/` | Upstream engine wire protocol and daemon |
| `adminapi/`, `webadmin/` | Admin API and the web admin |
| `plugin/`, `plugins/` | Plugin API and the bundled plugins |
| `config/`, `database/`, `msgstore/` | Config parsing, storage, chat history |
| `auth/`, `identd/`, `fileupload/`, `logging/`, `xirc/` | Smaller support packages |
| `contrib/` | Deployment guides, systemd unit, `znc-import` and other tools |
| `docs/` | This site; `docs/man/` holds the man page sources |

Before sending a change: `gofmt -l .` prints nothing and
`go build ./... && go vet ./... && go test -race ./...` pass.
