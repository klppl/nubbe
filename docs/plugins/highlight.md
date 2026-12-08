---
title: highlight
parent: Plugins
nav_order: 5
---

# highlight

Sends every user a notice when a message contains one of the server's keywords. Your own echoed messages and non-`ACTION` CTCPs are skipped. An example plugin; for personal alerts use [webhook](webhook) keywords.

## Turn it on

```
/msg *nubbe server plugin load highlight keyword=urgent keyword=outage
```

## Settings

| Key | Scope | Default | Meaning |
|---|---|---|---|
| `keyword` | server |  | Words to look for (repeatable). |
