# Agent instructions for Nubbe

Nubbe is an IRC bouncer in Go (module `github.com/klppl/nubbe`). The bouncer
core is `internal/bouncer/`; binaries are in `cmd/`. Keep the repository root
for project files only: new Go code goes in a package directory.

## Before calling work done

- `gofmt -l .` prints nothing.
- `go build ./... && go vet ./... && go test -race ./...` pass.
- Every `docs/man/*.scd` renders with `scdoc` (CI checks this). In scdoc,
  `_` and `*` start formatting: escape a literal one as `\*`, and don't put
  `_..._` inside a word.

## Documentation: keep it current in the same change

Every user-visible change (features, commands, config directives, plugins, web
admin pages, install steps) updates the docs in the same commit.

- **`README.md`**: short and concise. What Nubbe is, a feature list, quick
  start, build, license. Link to the site for everything else; don't grow it
  into a manual.
- **`docs/`**: the user documentation site, published with GitHub Pages
  (Jekyll, Just the Docs theme, `docs/_config.yml`). Clear and complete, but
  not wordy: short pages, tables and examples over long prose. Update the
  page for what changed:
  - `getting-started.md`, `clients.md`, `deployment.md`: install and connect
  - `commands.md`: `/msg *nubbe` (BouncerServ) commands
  - `web-admin.md`: web admin pages
  - `configuration.md`: config directives
  - `nubbectl.md`: CLI and JSON API
  - `plugins/<name>.md` and the table in `plugins/index.md`: one page per
    bundled plugin (what it does, turn it on, settings, commands, web admin)
  - `from-znc.md`: ZNC mapping
  - `dev/`: developer docs (architecture, plugin API, web admin internals,
    IRC extension specs). Update when internals or the plugin API change.
  - `man/`: `nubbed.1.scd` and `nubbectl.1.scd` man pages. Keep them
    complete: they are the full reference the site links to.

Config examples must be valid: in the config file, `#` comments only work at
the start of a line.
