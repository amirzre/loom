---
title: Django
description: Point Django's PostgreSQL backend at Loom and keep the existing application configuration.
---

# Django

Django's PostgreSQL backend connects over the standard PostgreSQL protocol, so
the integration changes only the database host and port. Keep the database name,
username, password and `sslmode` policy unchanged for direct mode.

## Loom configuration

```yaml
listen: "127.0.0.1:5433"
backend:
  dsn: "${LOOM_BACKEND_DSN}"
```

Start Loom after validating the configuration, then update the Django database
settings:

```python
import os

DATABASES = {
    "default": {
        "ENGINE": "django.db.backends.postgresql",
        "NAME": os.environ["DB_NAME"],
        "USER": os.environ["DB_USER"],
        "PASSWORD": os.environ["DB_PASSWORD"],
        "HOST": os.environ.get("LOOM_HOST", "127.0.0.1"),
        "PORT": os.environ.get("LOOM_PORT", "5433"),
        "CONN_MAX_AGE": int(os.environ.get("DB_CONN_MAX_AGE", "60")),
    }
}
```

If `client_tls` is enabled on Loom, add the matching `sslmode` through
`DATABASES["default"]["OPTIONS"]`, for example
`"OPTIONS": {"sslmode": "require"}`.

## Connections, transactions and migrations

- In direct mode each Django database connection maps to one backend
  connection. `CONN_MAX_AGE` still controls how long Django reuses its side of
  the connection.
- Transactions and `ATOMIC_REQUESTS` use normal PostgreSQL transaction
  boundaries. Loom's optional pooling pins a transaction to one backend lease,
  but pooled mode uses the configured shared DSN identity and has session
  limits; see [Connection pooling](/guide/pooling).
- `manage.py migrate` works through Loom in direct mode. If you experiment with
  pooled mode, run migrations against the database directly and review the
  pooled-mode limits first.

## Verify the integration

```sh
python manage.py check --database default

python manage.py shell <<'PY'
from django.db import connection

with connection.cursor() as cursor:
    cursor.execute("SELECT 1")
    print(cursor.fetchone())
PY
```

Then check the [dashboard](/guide/dashboard) for the query shape.
