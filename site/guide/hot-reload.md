---
title: Hot reload
description: Apply safe configuration changes with SIGHUP without restarting Loom.
---

# Hot reload

On Linux and macOS, sending `SIGHUP` to a running Loom process re-reads the
configuration file and applies the reloadable subset of settings.

```sh
kill -HUP <loom-pid>
```

Windows does not have `SIGHUP`; restart the process to apply configuration
changes there.

## Reloadable fields

Only these fields apply live:

- `log.level`
- `pool.max_size`
- `routing.no_healthy_replicas`
- `routing.read_after_write`

Everything else is restart-only. If any restart-only field differs from the
running configuration, the whole reload is rejected and the running
configuration remains unchanged.

## Atomic behavior

The reload flow validates the complete new file before applying anything:

1. The file is loaded and validated with the same strict rules as startup.
2. Restart-only differences are checked.
3. Pool sizes are resized first. Surplus idle connections close immediately;
   checked-out connections retire when released without interrupting an active
   transaction. If resizing fails partway, earlier pools are restored.
4. Routing policies and log level are applied.

A rejected reload leaves live configuration untouched and increments:

```text
loom_config_reload_total{result="rejected"}
```

A successful reload increments `result="success"`, logs the changed field names,
and publishes a `config_reloaded` webhook event when webhooks are configured.

## Diagnostics are safe

Reload errors render static field names and trusted parser line numbers. They do
not include expanded environment values, DSNs, tokens, or file contents.

Example log line:

```text
level=ERROR msg="configuration reload rejected" err="reload: configuration changes require a restart: listen"
```

## What requires a restart

Changes to these areas require a restart:

- `listen` address
- `backend`, `backends`, `routing` topology (target list)
- `pool` fields other than `max_size`
- `cache`
- `client_tls`
- `admin`
- `webhooks`
- `queries`
- `proxy` timeouts
- `log.format`
- TLS certificates and keys

TLS material is frozen at startup. Replace certificate files and restart during
a controlled window.

## Rollout note

Container and ConfigMap volume mounts may update the file, but do not send
`SIGHUP` by themselves. Either send the signal explicitly or roll out a new
instance when configuration changes. A failed reload never partially applies
restart-only changes.
