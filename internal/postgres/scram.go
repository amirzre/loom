package postgres

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgproto3"
	"golang.org/x/text/secure/precis"
)

const (
	scramMechanism  = "SCRAM-SHA-256"
	scramIterations = 4096
	scramSaltSize   = 16
	scramNonceSize  = 18
)

// authenticateClient performs a server-side SCRAM-SHA-256 exchange for a
// pooled client. The password is the credential of the configured pooled
// identity, so a successful exchange proves the client knows that password.
func authenticateClient(cb *pgproto3.Backend, password string) error {
	normalized := normalizeSCRAMPassword(password)

	salt := make([]byte, scramSaltSize)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("postgres: SCRAM salt: %w", err)
	}

	saltedPassword, err := pbkdf2.Key(sha256.New, normalized, salt, scramIterations, sha256.Size)
	if err != nil {
		return fmt.Errorf("postgres: SCRAM key derivation: %w", err)
	}

	clientKey := scramHMAC(saltedPassword, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := scramHMAC(saltedPassword, "Server Key")

	cb.Send(&pgproto3.AuthenticationSASL{AuthMechanisms: []string{scramMechanism}})
	if err := cb.Flush(); err != nil {
		return fmt.Errorf("postgres: SCRAM mechanism flush: %w", err)
	}
	if err := cb.SetAuthType(pgproto3.AuthTypeSASL); err != nil {
		return fmt.Errorf("postgres: SCRAM auth type: %w", err)
	}

	initialMessage, err := cb.Receive()
	if err != nil {
		return fmt.Errorf("postgres: SCRAM initial receive: %w", err)
	}
	initial, ok := initialMessage.(*pgproto3.SASLInitialResponse)
	if !ok || initial.AuthMechanism != scramMechanism {
		return errors.New("postgres: unsupported SASL mechanism")
	}

	gs2Header, clientFirstBare, err := parseSCRAMClientFirst(string(initial.Data))
	if err != nil {
		return err
	}
	clientAttributes, err := parseSCRAMAttributes(clientFirstBare)
	if err != nil {
		return err
	}
	clientNonce := clientAttributes["r"]
	if clientNonce == "" || len(clientNonce) > 512 {
		return errors.New("postgres: invalid SCRAM client nonce")
	}

	serverNonceBytes := make([]byte, scramNonceSize)
	if _, err := rand.Read(serverNonceBytes); err != nil {
		return fmt.Errorf("postgres: SCRAM server nonce: %w", err)
	}
	serverNonce := clientNonce + base64.RawStdEncoding.EncodeToString(serverNonceBytes)
	serverFirst := fmt.Sprintf(
		"r=%s,s=%s,i=%d",
		serverNonce,
		base64.StdEncoding.EncodeToString(salt),
		scramIterations,
	)

	cb.Send(&pgproto3.AuthenticationSASLContinue{Data: []byte(serverFirst)})
	if err := cb.Flush(); err != nil {
		return fmt.Errorf("postgres: SCRAM continue flush: %w", err)
	}
	if err := cb.SetAuthType(pgproto3.AuthTypeSASLContinue); err != nil {
		return fmt.Errorf("postgres: SCRAM continue auth type: %w", err)
	}

	responseMessage, err := cb.Receive()
	if err != nil {
		return fmt.Errorf("postgres: SCRAM response receive: %w", err)
	}
	response, ok := responseMessage.(*pgproto3.SASLResponse)
	if !ok {
		return errors.New("postgres: invalid SASL response")
	}

	clientFinal := string(response.Data)
	proofIndex := strings.LastIndex(clientFinal, ",p=")
	if proofIndex < 0 {
		return errors.New("postgres: SCRAM proof missing")
	}

	clientAttributes, err = parseSCRAMAttributes(clientFinal)
	if err != nil {
		return err
	}
	if clientAttributes["r"] != serverNonce {
		return errors.New("postgres: SCRAM nonce mismatch")
	}

	expectedBinding := base64.StdEncoding.EncodeToString([]byte(gs2Header))
	if clientAttributes["c"] != expectedBinding {
		return errors.New("postgres: SCRAM channel binding mismatch")
	}

	proof, err := base64.StdEncoding.DecodeString(clientAttributes["p"])
	if err != nil || len(proof) != sha256.Size {
		return errors.New("postgres: invalid SCRAM proof")
	}

	clientFinalWithoutProof := clientFinal[:proofIndex]
	authMessage := clientFirstBare + "," + serverFirst + "," + clientFinalWithoutProof
	clientSignature := scramHMAC(storedKey[:], authMessage)
	recoveredClientKey := make([]byte, len(proof))

	for i := range proof {
		recoveredClientKey[i] = proof[i] ^ clientSignature[i]
	}
	recoveredStoredKey := sha256.Sum256(recoveredClientKey)
	if subtle.ConstantTimeCompare(recoveredStoredKey[:], storedKey[:]) != 1 {
		return errors.New("postgres: SCRAM proof mismatch")
	}

	serverSignature := scramHMAC(serverKey, authMessage)
	cb.Send(&pgproto3.AuthenticationSASLFinal{
		Data: []byte("v=" + base64.StdEncoding.EncodeToString(serverSignature)),
	})
	if err := cb.Flush(); err != nil {
		return fmt.Errorf("postgres: SCRAM final flush: %w", err)
	}
	return nil
}

// normalizeSCRAMPassword applies PostgreSQL's SASLprep treatment to a password.
// Passwords that SASLprep rejects are used unchanged, matching PostgreSQL and
// pgx behavior.
func normalizeSCRAMPassword(password string) string {
	normalized, err := precis.OpaqueString.String(password)
	if err != nil {
		return password
	}
	return normalized
}

// parseSCRAMClientFirst splits the GS2 header from the client-first-message.
// Channel binding is not advertised by Loom, so only non-binding headers are
// accepted.
func parseSCRAMClientFirst(message string) (string, string, error) {
	index := strings.Index(message, ",,")
	if index < 0 || index > 64 {
		return "", "", errors.New("postgres: invalid SCRAM GS2 header")
	}

	header := message[:index+2]
	if header != "n,," && header != "y,," {
		return "", "", errors.New("postgres: SCRAM channel binding is not supported")
	}

	bare := message[index+2:]
	if bare == "" {
		return "", "", errors.New("postgres: empty SCRAM client-first message")
	}
	return header, bare, nil
}

// parseSCRAMAttributes parses comma-separated SCRAM attributes such as
// "r=nonce,s=salt,i=4096".
func parseSCRAMAttributes(message string) (map[string]string, error) {
	attributes := make(map[string]string)

	for _, part := range strings.Split(message, ",") {
		if part == "" {
			return nil, errors.New("postgres: empty SCRAM attribute")
		}

		key, value, ok := strings.Cut(part, "=")
		if !ok || key == "" {
			return nil, errors.New("postgres: malformed SCRAM attribute")
		}
		if _, exists := attributes[key]; exists {
			return nil, errors.New("postgres: duplicate SCRAM attribute")
		}
		attributes[key] = value
	}
	return attributes, nil
}

// scramHMAC computes HMAC-SHA-256 over msg with key.
func scramHMAC(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(msg))
	return mac.Sum(nil)
}
