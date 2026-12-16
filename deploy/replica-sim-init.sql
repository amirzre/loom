-- Independent routing fixture only: read-only defaults, not replication.
-- Schema/data setup must explicitly opt out on its administrative connection.
ALTER DATABASE loomdev SET default_transaction_read_only = on;
