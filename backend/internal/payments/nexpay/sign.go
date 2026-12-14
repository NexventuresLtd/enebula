package nexpay

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"os"
	"strings"
)

// SigningVersion is the first line of every signing string.
const SigningVersion = "nexpay-v1"

// BodyHash is the hex SHA-256 of the exact body bytes (of nothing for no body).
func BodyHash(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// SigningString is what NexPay verifies: these lines joined with "\n":
//
//	nexpay-v1
//	METHOD
//	target           path and query exactly as on the request line
//	timestamp        unix seconds
//	nonce
//	Idempotency-Key  empty when there is none
//	hex(sha256(body))
func SigningString(method, target, timestamp, nonce, idemKey string, body []byte) string {
	return strings.Join([]string{
		SigningVersion, strings.ToUpper(method), target, timestamp, nonce, idemKey, BodyHash(body),
	}, "\n")
}

// Sign is base64(Ed25519(message)).
func Sign(priv ed25519.PrivateKey, message string) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(message)))
}

// NewNonce is 16 random bytes, base64url without padding (22 characters).
func NewNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// loadPrivateKey reads an Ed25519 PKCS#8 key from inline PEM (literal "\n"
// sequences allowed, as env files carry it on one line) or from a file path.
// Errors are generic: never the key text, the file contents or the path.
func loadPrivateKey(value string) (ed25519.PrivateKey, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return nil, configError("NEXPAY_PRIVATE_KEY is not set")
	}
	var data []byte
	if strings.Contains(raw, "-----BEGIN") {
		data = []byte(strings.ReplaceAll(raw, `\n`, "\n"))
	} else {
		b, err := os.ReadFile(raw)
		if err != nil {
			return nil, configError("NEXPAY_PRIVATE_KEY: the key file could not be read")
		}
		data = b
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, configError("NEXPAY_PRIVATE_KEY is not a readable PEM private key")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, configError("NEXPAY_PRIVATE_KEY is not a readable PKCS#8 private key")
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, configError("NEXPAY_PRIVATE_KEY is not an Ed25519 key")
	}
	return priv, nil
}
