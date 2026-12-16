package bench

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// postgresConnection adapts one pgx connection to the benchmark worker
// interface.
type postgresConnection struct {
	conn *pgx.Conn
}

func connectPostgres(ctx context.Context, cfg *pgx.ConnConfig) (connection, error) {
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &postgresConnection{conn: conn}, nil
}

// executeQuery runs one statement and drains all rows without decoding values.
func (c *postgresConnection) executeQuery(ctx context.Context, query string) error {
	// Explicit Exec mode avoids named prepared statements and rejects SQL
	// batches. Query rather than Exec preserves extended mode with no parameters.
	rows, err := c.conn.Query(ctx, query, pgx.QueryExecModeExec)
	if err != nil {
		return err
	}

	for rows.Next() {
		// Drain wire results without retaining row values.
	}
	rows.Close()
	return rows.Err()
}

func (c *postgresConnection) isClosed() bool { return c.conn.IsClosed() }

// close closes the connection and joins pgx's asynchronous cancellation path.
func (c *postgresConnection) close(ctx context.Context) error {
	err := c.conn.Close(ctx)

	// IsClosed/Close alone do not join pgx's asynchronous cancellation path.
	// pgx bounds that path to 15s; Run supplies a separate 20s cleanup budget,
	// excluded from measurement, rather than reusing an expired query context.
	select {
	case <-c.conn.PgConn().CleanupDone():
		return err
	default:
	}

	select {
	case <-c.conn.PgConn().CleanupDone():
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
