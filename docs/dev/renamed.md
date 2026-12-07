---
title: "Renamed from soju"
parent: Development
nav_order: 9
---

# Renamed from soju

Nubbe started as a fork of soju. This is what was renamed, and what was
deliberately kept.

## Renamed

| soju | Nubbe |
| --- | --- |
| Go module `codeberg.org/emersion/soju` | `github.com/klppl/nubbe` |
| root package `soju` | `internal/bouncer` (package `bouncer`) |
| `soju` daemon (`cmd/soju`) | `nubbed` (`cmd/nubbed`) |
| `sojuctl` (`cmd/sojuctl`) | `nubbectl` (`cmd/nubbectl`) |
| `sojudb` (`cmd/sojudb`) | `nubbedb` (`cmd/nubbedb`) |
| `/etc/soju/config` | `/etc/nubbe/config` |
| `/var/lib/soju` | `/var/lib/nubbe` |
| `/run/soju/admin` | `/run/nubbe/admin` |
| default DB file `soju.db` | `nubbe.db` |
| `contrib/soju.service`, user/group `soju` | `contrib/nubbed.service`, user/group `nubbe` |
| PAM service `soju` (`/etc/pam.d/soju`) | `nubbe` |
| man pages `soju(1)`, `sojuctl(1)` | `nubbed(1)`, `nubbectl(1)` |
| Prometheus metrics `soju_*` | `nubbe_*` |
| server version in `004`/`WHOIS`, welcome text | `nubbe` |
| HTTP User-Agent `soju` | `nubbe` |
| file-upload HTTP header `Soju-Username` | `Nubbe-Username` |
| BouncerServ realname, auto-generated cert CN | `nubbe …` |
| internal msgid token prefix `soju-msgid-` | `nubbe-msgid-` |
| test env var `SOJU_TEST_POSTGRES` | `NUBBE_TEST_POSTGRES` |

## Kept on purpose

- **`soju.im/*` IRCv3 vendor capabilities, tags and ISUPPORT tokens**
  (`soju.im/bouncer-networks`, `soju.im/search`, `soju.im/read`,
  `soju.im/webpush`, …) and their specs in `docs/dev/ext/`. Clients such as
  goguma, gamja, senpai and Halloy look for these exact names; renaming
  them would break bouncer features in every client.
- `LICENSE`, copyright headers, and links to the original soju
  repository and issue tracker where they serve as credit or history
  (see `NOTICE`).

## Removed

- `.build.yml` (sourcehut CI).
