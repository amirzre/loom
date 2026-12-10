package postgres

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgproto3"
)

func TestBindParametersAreOptInBoundedAndCopied(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := map[bool]string{false: "default_off", true: "opt_in"}[enabled]
		t.Run(name, func(t *testing.T) {
			adapter, _, _ := pooledFixture(t, 1, 0)
			adapter.cfg.CaptureParameters = enabled
			client := pooledClient(t, adapter)

			client.fe.Send(&pgproto3.Parse{Query: "SELECT $1,$2,$3"})
			client.fe.Send(&pgproto3.Bind{
				Parameters:           [][]byte{[]byte("private-value"), {0, 1, 2}, nil},
				ParameterFormatCodes: []int16{0, 1, 0},
			})
			client.fe.Send(&pgproto3.Execute{})
			client.fe.Send(&pgproto3.Sync{})
			if err := client.fe.Flush(); err != nil {
				t.Fatal(err)
			}

			receiveTimedQuery(t, client)
			record := <-client.records

			if !enabled {
				if len(record.Parameters) != 0 {
					t.Fatal("parameters captured by default")
				}
				return
			}

			if len(record.Parameters) != 3 ||
				record.Parameters[0].Value != "private-value" ||
				!record.Parameters[1].Binary ||
				record.Parameters[1].Value != base64.StdEncoding.EncodeToString([]byte{0, 1, 2}) ||
				!record.Parameters[2].Null {
				t.Fatalf("parameters: %+v", record.Parameters)
			}
		})
	}
}

func TestCaptureBindParametersBounds(t *testing.T) {
	values := make([][]byte, 100)
	for i := range values {
		values[i] = []byte(strings.Repeat("x", 10000))
	}

	captured := captureBindParameters(&pgproto3.Bind{Parameters: values})
	total := 0
	for _, parameter := range captured {
		total += len(parameter.Value)
	}
	if len(captured) > 32 || total > 4096 || !captured[0].Truncated {
		t.Fatal("capture is not bounded")
	}

	values[0][0] = 'y'
	if captured[0].Value[0] != 'x' {
		t.Fatal("Bind capture aliases codec data")
	}
}

func TestExtendedFailureDoesNotPairUnrelatedParameters(t *testing.T) {
	adapter, _, _ := pooledFixture(t, 1, 0)
	adapter.cfg.CaptureParameters = true
	client := pooledClient(t, adapter)

	client.fe.Send(&pgproto3.Parse{Name: "good", Query: "SELECT $1"})
	client.fe.Send(&pgproto3.Sync{})
	if err := client.fe.Flush(); err != nil {
		t.Fatal(err)
	}
	receiveTimedQuery(t, client)

	client.fe.Send(&pgproto3.Parse{Name: "bad", Query: "FAIL_PARSE"})
	client.fe.Send(&pgproto3.Bind{
		PreparedStatement: "good",
		Parameters:        [][]byte{[]byte("unrelated-value")},
	})
	client.fe.Send(&pgproto3.Execute{})
	client.fe.Send(&pgproto3.Sync{})
	if err := client.fe.Flush(); err != nil {
		t.Fatal(err)
	}

	receiveTimedQuery(t, client)
	record := <-client.records
	if record.Err == nil || record.SQL != "FAIL_PARSE" || len(record.Parameters) != 0 {
		t.Fatalf("failure paired with skipped execution: %+v", record)
	}
}
