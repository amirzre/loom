---
title: Prisma
description: Point Prisma's PostgreSQL datasource at Loom while keeping migrations and direct connections explicit.
---

# Prisma

Change the host and port in Prisma's PostgreSQL connection URL so that the
application points at Loom. Keep credentials and database names unchanged for
direct mode.

## Loom configuration

```yaml
listen: "127.0.0.1:5433"
backend:
  dsn: "${LOOM_BACKEND_DSN}"
```

Start Loom after validating the configuration, then update the environment used
by Prisma:

```sh
DATABASE_URL="postgresql://app:secret@127.0.0.1:5433/app?schema=public"
```

```prisma
datasource db {
  provider = "postgresql"
  url      = env("DATABASE_URL")
}
```

Set `sslmode=require` or `sslmode=verify-full` in `DATABASE_URL` when
`client_tls` is enabled on Loom.

## Migrations and pooled mode

- Direct mode supports Prisma queries and migrations because it preserves the
  PostgreSQL session and authentication flow.
- If Loom pooled mode is enabled, keep migrations and introspection on a
  separate direct database connection. Prisma supports a direct URL for this:

```sh
DATABASE_URL="postgresql://app:secret@127.0.0.1:5433/app?schema=public"
DIRECT_DATABASE_URL="postgresql://app:secret@db.example.com:5432/app?schema=public"
```

```prisma
datasource db {
  provider  = "postgresql"
  url       = env("DATABASE_URL")
  directUrl = env("DIRECT_DATABASE_URL")
}
```

Pooled mode still has the session, prepared-statement and shared-identity limits
described in [Connection pooling](/guide/pooling) and
[Consistency & limits](/operations/limits); test your Prisma version carefully
before enabling it.

## Verify the integration

Run a query through the application or use Prisma Studio, then confirm in the
[dashboard](/guide/dashboard) that Loom is recording the expected query shapes.
