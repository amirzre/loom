package postgres_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

func TestAdapterAuthenticationRelay(t *testing.T) {
	type stage struct {
		challenge pgproto3.BackendMessage
		response  pgproto3.FrontendMessage
		authType  uint32
	}
	for _, tc := range []struct {
		name   string
		stages []stage
	}{
		{"cleartext", []stage{{&pgproto3.AuthenticationCleartextPassword{}, &pgproto3.PasswordMessage{Password: "test-only"}, pgproto3.AuthTypeCleartextPassword}}},
		{"md5", []stage{{&pgproto3.AuthenticationMD5Password{Salt: [4]byte{1, 2, 3, 4}}, &pgproto3.PasswordMessage{Password: "md5opaque"}, pgproto3.AuthTypeMD5Password}}},
		{"scram", []stage{
			{&pgproto3.AuthenticationSASL{AuthMechanisms: []string{"SCRAM-SHA-256"}}, &pgproto3.SASLInitialResponse{AuthMechanism: "SCRAM-SHA-256", Data: []byte("n,,n=loom,r=nonce")}, pgproto3.AuthTypeSASL},
			{&pgproto3.AuthenticationSASLContinue{Data: []byte("r=nonce-server,s=salt,i=4096")}, &pgproto3.SASLResponse{Data: []byte("c=biws,r=nonce-server,p=proof")}, pgproto3.AuthTypeSASLContinue},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := pipeConn(t)
			backend, remote := pipeConn(t)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			deadline, _ := ctx.Deadline()
			_ = client.SetDeadline(deadline)
			_ = remote.SetDeadline(deadline)
			backendDone := make(chan error, 1)
			adapterDone := make(chan error, 1)

			go func() {
				be := pgproto3.NewBackend(remote, remote)
				if _, err := be.ReceiveStartupMessage(); err != nil {
					backendDone <- err
					return
				}

				for _, step := range tc.stages {
					if err := be.SetAuthType(step.authType); err != nil {
						backendDone <- err
						return
					}

					be.Send(step.challenge)
					if err := be.Flush(); err != nil {
						backendDone <- err
						return
					}

					got, err := be.Receive()
					if err != nil || !reflect.DeepEqual(got, step.response) {
						backendDone <- fmt.Errorf("response = %T, want %T: %w", got, step.response, err)
						return
					}
				}
				be.Send(&pgproto3.AuthenticationOk{})
				be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				backendDone <- be.Flush()
			}()

			go func() {
				s, err := newTestAdapter(backend).Accept(ctx, server)
				if err == nil {
					err = s.Close()
				}
				adapterDone <- err
			}()

			t.Cleanup(func() {
				cancel()
				_ = client.Close()
				_ = server.Close()
				_ = backend.Close()
				_ = remote.Close()
				if err := <-backendDone; err != nil {
					t.Error(err)
				}
				if err := <-adapterDone; err != nil {
					t.Error(err)
				}
			})

			fe := pgproto3.NewFrontend(client, client)
			fe.Send(&pgproto3.StartupMessage{ProtocolVersion: pgproto3.ProtocolVersionNumber, Parameters: startupParams})
			if err := fe.Flush(); err != nil {
				t.Fatal(err)
			}

			for _, step := range tc.stages {
				got, err := fe.Receive()
				if err != nil || !reflect.DeepEqual(got, step.challenge) {
					t.Fatalf("challenge = %T, want %T: %v", got, step.challenge, err)
				}
				fe.Send(step.response)
				if err := fe.Flush(); err != nil {
					t.Fatal(err)
				}
			}

			for i := 0; i < 2; i++ {
				if _, err := fe.Receive(); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
