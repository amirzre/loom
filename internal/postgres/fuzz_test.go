package postgres_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/amirzre/loom/internal/logging"
	"github.com/amirzre/loom/internal/postgres"
)

func FuzzClientStartup(f *testing.F) {

	f.Add([]byte{
		0, 0, 0, 16, // total length (includes this field)
		0, 3, 0, 0, // protocol version 3.0 (0x00030000)
		'u', 's', 'e', 'r', 0, // key "user\0"
		'x', 0, // value "x\0"
		0, // parameter list terminator
	})

	f.Add([]byte{0, 0, 0, 8, 4, 210, 22, 47})

	f.Add([]byte{0, 0, 0, 8, 4, 210, 22, 48})

	f.Add([]byte{0, 0, 0})

	f.Add([]byte{})

	f.Add([]byte{0, 0, 0, 4})

	f.Add([]byte{0x7f, 0xff, 0xff, 0xff})

	f.Fuzz(func(t *testing.T, data []byte) {
		clientSide, serverSide := net.Pipe()
		backendClient, backendServer := net.Pipe()

		go func() {
			clientSide.Write(data)
			clientSide.Close()
		}()

		go func() {
			backendServer.Close()
		}()

		adapter := postgres.NewAdapter(postgres.AdapterConfig{
			DialBackend:    func(context.Context) (net.Conn, error) { return backendClient, nil },
			MaxMessageSize: 64 * 1024,
		}, logging.New(logging.Config{Level: "error"}))

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		sess, _ := adapter.Accept(ctx, serverSide)
		if sess != nil {
			sess.Close()
		}

		serverSide.Close()
		backendClient.Close()
	})
}
