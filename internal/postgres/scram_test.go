package postgres

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
)

const testPoolPassword = "loom"

// authenticateTestClient runs the client half of a SCRAM-SHA-256 exchange so
// unit tests can exercise pooled client authentication without a real driver.
func authenticateTestClient(fe *pgproto3.Frontend, password string) error {
	msg, err := fe.Receive()
	if err != nil {
		return err
	}

	sasl, ok := msg.(*pgproto3.AuthenticationSASL)
	if !ok {
		return fmt.Errorf("SCRAM: expected AuthenticationSASL, got %T", msg)
	}

	scramOffered := false
	for _, mechanism := range sasl.AuthMechanisms {
		if mechanism == scramMechanism {
			scramOffered = true
			break
		}
	}
	if !scramOffered {
		return fmt.Errorf("SCRAM: mechanism not offered")
	}

	nonceBytes := make([]byte, 18)
	if _, err := rand.Read(nonceBytes); err != nil {
		return err
	}
	clientNonce := base64.RawStdEncoding.EncodeToString(nonceBytes)
	gs2Header := "n,,"
	clientFirstBare := "n=,r=" + clientNonce

	fe.Send(&pgproto3.SASLInitialResponse{
		AuthMechanism: scramMechanism,
		Data:          []byte(gs2Header + clientFirstBare),
	})
	if err := fe.Flush(); err != nil {
		return err
	}

	msg, err = fe.Receive()
	if err != nil {
		return err
	}
	continueMessage, ok := msg.(*pgproto3.AuthenticationSASLContinue)
	if !ok {
		return fmt.Errorf("SCRAM: expected AuthenticationSASLContinue, got %T", msg)
	}

	serverFirst := string(continueMessage.Data)
	attributes, err := parseSCRAMAttributes(serverFirst)
	if err != nil {
		return err
	}
	serverNonce := attributes["r"]
	if !strings.HasPrefix(serverNonce, clientNonce) {
		return fmt.Errorf("SCRAM: server nonce does not include client nonce")
	}
	salt, err := base64.StdEncoding.DecodeString(attributes["s"])
	if err != nil {
		return err
	}
	iterations, err := strconv.Atoi(attributes["i"])
	if err != nil || iterations <= 0 {
		return fmt.Errorf("SCRAM: invalid iteration count")
	}

	saltedPassword, err := pbkdf2.Key(
		sha256.New,
		normalizeSCRAMPassword(password),
		salt,
		iterations,
		sha256.Size,
	)
	if err != nil {
		return err
	}
	clientKey := scramHMAC(saltedPassword, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := scramHMAC(saltedPassword, "Server Key")
	clientFinalWithoutProof := "c=" + base64.StdEncoding.EncodeToString([]byte(gs2Header)) +
		",r=" + serverNonce
	authMessage := clientFirstBare + "," + serverFirst + "," + clientFinalWithoutProof
	clientSignature := scramHMAC(storedKey[:], authMessage)
	proof := make([]byte, len(clientKey))
	for i := range clientKey {
		proof[i] = clientKey[i] ^ clientSignature[i]
	}

	fe.Send(&pgproto3.SASLResponse{
		Data: []byte(clientFinalWithoutProof + ",p=" + base64.StdEncoding.EncodeToString(proof)),
	})
	if err := fe.Flush(); err != nil {
		return err
	}

	msg, err = fe.Receive()
	if err != nil {
		return err
	}
	finalMessage, ok := msg.(*pgproto3.AuthenticationSASLFinal)
	if !ok {
		return fmt.Errorf("SCRAM: expected AuthenticationSASLFinal, got %T", msg)
	}
	finalAttributes, err := parseSCRAMAttributes(string(finalMessage.Data))
	if err != nil {
		return err
	}
	expectedServerSignature := base64.StdEncoding.EncodeToString(scramHMAC(serverKey, authMessage))
	if subtle.ConstantTimeCompare([]byte(finalAttributes["v"]), []byte(expectedServerSignature)) != 1 {
		return fmt.Errorf("SCRAM: server signature mismatch")
	}
	return nil
}

func TestSCRAMServerAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name           string
		serverPassword string
		clientPassword string
	}{
		{"success", "loom-secret", "loom-secret"},
		{"unicode password", "pässword-λ", "pässword-λ"},
		{"wrong password", "loom-secret", "wrong-secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			_ = client.SetDeadline(time.Now().Add(time.Second))

			serverResult := make(chan error, 1)
			go func() {
				backend := pgproto3.NewBackend(server, server)
				serverResult <- authenticateClient(backend, tc.serverPassword)
				_ = server.Close()
			}()

			clientErr := authenticateTestClient(pgproto3.NewFrontend(client, client), tc.clientPassword)
			serverErr := <-serverResult

			if tc.serverPassword == tc.clientPassword {
				if clientErr != nil || serverErr != nil {
					t.Fatalf("authentication failed: client=%v server=%v", clientErr, serverErr)
				}
				return
			}
			if clientErr == nil || serverErr == nil {
				t.Fatalf("wrong password accepted: client=%v server=%v", clientErr, serverErr)
			}
		})
	}
}
