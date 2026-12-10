package postgres

import (
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
)

func TestPooledRecordsIncludeSafeFingerprints(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	for _, sql := range []string{"SELECT 'private-value'", "SELECT 42"} {
		if err := c.query(sql); err != nil {
			t.Fatal(err)
		}

		qr := <-c.records
		if len(qr.Fingerprints) != 1 || qr.Fingerprints[0].Text != "SELECT ?" {
			t.Fatalf("fingerprint metadata missing: %+v", qr.Fingerprints)
		}
	}
}

func TestExtendedRecordsIncludeSafeFingerprints(t *testing.T) {
	a, _, _ := pooledFixture(t, 1, 0)
	c := pooledClient(t, a)

	c.fe.Send(&pgproto3.Parse{Name: "stmt", Query: "SELECT 'private-value', $1"})
	c.fe.Send(&pgproto3.Bind{PreparedStatement: "stmt"})
	c.fe.Send(&pgproto3.Execute{})
	c.fe.Send(&pgproto3.Sync{})

	if err := c.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	for {
		msg, err := c.fe.Receive()
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := msg.(*pgproto3.ReadyForQuery); ok {
			break
		}
	}

	qr := <-c.records
	if len(qr.Fingerprints) != 1 || qr.Fingerprints[0].Text != "SELECT ? , ?" {
		t.Fatalf("fingerprint metadata missing: %+v", qr.Fingerprints)
	}
}
