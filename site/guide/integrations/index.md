---
title: Integrations
description: Connect Go, Django, Rails, or Prisma to Loom by changing only the database host and port.
---

# Integrations

Loom speaks the PostgreSQL wire protocol, so an application keeps its driver,
SQL, migrations and direct-mode authentication. Point the connection host and
port at Loom instead of the database.

## Start with direct mode

Direct mode needs only a listen address and a backend DSN:

```yaml
listen: "127.0.0.1:5433"
backend:
  dsn: "${LOOM_BACKEND_DSN}"
```

```sh
export LOOM_BACKEND_DSN="postgres://app:secret@127.0.0.1:5432/app?sslmode=disable"

loom validate-config -config config.yaml
loom readiness -config config.yaml
loom run -config config.yaml
```

In direct mode Loom relays PostgreSQL authentication and preserves session
semantics, including prepared statements and `SET` commands. Each client
connection maps to one backend connection.

## Pooled mode is opt-in and limited

Pooled mode is useful for experiments, but v0.1 requires
`pool.allow_unauthenticated_clients: true` and one fixed database identity.
Session state and prepared statements are not guaranteed to survive a lease
return. Use direct mode for production traffic and review
[Connection pooling](/guide/pooling) and [Consistency & limits](/operations/limits)
before changing the application's connection behavior.

## Verify the integration

After starting the application through Loom:

- Send a simple read such as `SELECT 1` and check that it succeeds.
- Open the [dashboard](/guide/dashboard) or query history to confirm that Loom
  is observing the application's queries.
- Keep the database credentials and pool settings in environment variables
  rather than committing them to the repository.

## Framework and driver guides

- [Go with pgx](/guide/integrations/go-pgx)
- [Django](/guide/integrations/django)
- [Ruby on Rails](/guide/integrations/rails)
- [Prisma](/guide/integrations/prisma)

For TLS between the application and Loom, configure `client_tls` and connect
with `sslmode=require` or `sslmode=verify-full` according to your certificate
setup. See [TLS](/guide/tls).
