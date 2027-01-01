---
title: Go with pgx
description: Connect a Go application using pgxpool to Loom without changing its SQL.
---

# Go with pgx

Use the normal `pgxpool` connection string and change only the host and port so
that they point at Loom. In direct mode the username, password and database name
remain the PostgreSQL credentials.

## Loom configuration

```yaml
listen: "127.0.0.1:5433"
backend:
  dsn: "${LOOM_BACKEND_DSN}"
```

Start Loom after validating the configuration:

```sh
loom validate-config -config config.yaml
loom readiness -config config.yaml
loom run -config config.yaml
```

## Application example

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// The host and port point at Loom; credentials stay database credentials.
	dsn := os.Getenv("LOOM_DATABASE_URL")
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	var value int
	if err := pool.QueryRow(ctx, "SELECT 1").Scan(&value); err != nil {
		log.Fatal(err)
	}

	fmt.Println("SELECT 1 through Loom:", value)
}
```

Run it with a connection string aimed at Loom:

```sh
export LOOM_DATABASE_URL="postgres://app:secret@127.0.0.1:5433/app?sslmode=disable"
go run ./cmd/app
```

Set `sslmode=require` or `sslmode=verify-full` when `client_tls` is enabled on
Loom's SQL listener.

## Pooling and session behavior

Direct mode works with pgx's normal prepared-statement behavior and preserves
session state. If you enable Loom's pooled mode, connect with the configured DSN
identity and password; Loom verifies SCRAM-SHA-256 and currently supports one
shared identity. Test pgx's query execution settings and transaction patterns
against the documented session limits. See [Connection pooling](/guide/pooling)
and [Consistency & limits](/operations/limits).

## Verify the integration

Open the [dashboard](/guide/dashboard) after sending a few queries and confirm
that the normalized `SELECT 1` shape appears in the live stream or history.
