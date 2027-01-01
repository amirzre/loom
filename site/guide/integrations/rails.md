---
title: Ruby on Rails
description: Route Rails ActiveRecord traffic through Loom by changing the PostgreSQL host and port.
---

# Ruby on Rails

ActiveRecord's PostgreSQL adapter connects over the standard wire protocol, so
the integration changes only the host and port in `config/database.yml`. Keep
the existing database name, credentials and SSL policy for direct mode.

## Loom configuration

```yaml
listen: "127.0.0.1:5433"
backend:
  dsn: "${LOOM_BACKEND_DSN}"
```

Start Loom after validating the configuration, then point the application at
it:

```yaml
default: &default
  adapter: postgresql
  encoding: unicode
  host: <%= ENV.fetch("LOOM_HOST", "127.0.0.1") %>
  port: <%= ENV.fetch("LOOM_PORT", "5433") %>
  username: <%= ENV.fetch("DB_USER") %>
  password: <%= ENV.fetch("DB_PASSWORD") %>
  database: <%= ENV.fetch("DB_NAME") %>
  pool: <%= ENV.fetch("RAILS_MAX_THREADS", 5) %>

development:
  <<: *default

production:
  <<: *default
```

Add `sslmode: <%= ENV.fetch("LOOM_SSLMODE", "prefer") %>` when `client_tls` is
enabled on Loom and your certificate policy requires it.

## Connections, transactions and migrations

- ActiveRecord's `pool` setting is the application-side thread pool. It is
  separate from Loom's `pool.max_size` when Loom pooling is enabled.
- Direct mode preserves prepared statements, session settings and normal
  transaction behavior, so existing Rails features work as expected.
- If you enable Loom's pooled mode, connect with the configured DSN identity
  and password. ActiveRecord's prepared statements and session state can be
  affected; try `prepared_statements: false` in the adapter configuration and
  test transactions and queries carefully. Pooled mode currently supports one
  shared database identity, not per-user pools.
- Run migrations in direct mode (or directly against the database when
  experimenting with pooled mode).

## Verify the integration

```sh
bin/rails runner 'puts ActiveRecord::Base.connection.select_value("SELECT 1")'
```

Then check the [dashboard](/guide/dashboard) for the query shape.
