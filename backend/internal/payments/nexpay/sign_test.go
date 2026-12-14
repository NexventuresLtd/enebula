package nexpay_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/payments/nexpay"
)

// NexPay's published test vector (Authentication and Webhooks pages), copied
// read-only from Ijwi's backend/tests/test_nexpay.py lines 42-62. These are
// public test constants, not secrets: the seed is the bytes 0x00..0x1f.
const (
	vectorSeed             = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	vectorPublic           = "A6EHv/POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg="
	vectorMethod           = "POST"
	vectorTarget           = "/api/v1/payments?expand=fees"
	vectorTimestamp        = "1764460800"
	vectorNonce            = "AAECAwQFBgcICQoLDA0ODw"
	vectorIdempotencyKey   = "order-10001"
	vectorBody             = `{"amount":10000,"phone":"250780000001","reference":"ORDER-10001"}`
	vectorBodyHash         = "9bdd2e94b266cc080546f6f05f6af8c78b3bd6a310434e14f4553ac7d3d56499"
	vectorSignature        = "siW2KF3ExOPtYqAig0WgJ5kSRf8l7sO42xq2l4gSbNoRFFIgD97NR9aut+i3NRkq" + "8v87dyumkGwmqKnqapQrBQ=="
	vectorWebhookBody      = `{"id":"evt","type":"ping"}`
	vectorWebhookSignature = "J52b5yajJDngN6Jm4Sp3jZJErv4Y14HD5T6+UlXAoY6sUrhI58fKTfp3qNJCvDSR" + "gz6d0HkKVEocTN3MwCQKDQ=="
)

func vectorKey(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	seed, err := base64.StdEncoding.DecodeString(vectorSeed)
	require.NoError(t, err)
	return ed25519.NewKeyFromSeed(seed)
}

func vectorPublicKey(t testing.TB) ed25519.PublicKey {
	t.Helper()
	pub, err := base64.StdEncoding.DecodeString(vectorPublic)
	require.NoError(t, err)
	return ed25519.PublicKey(pub)
}

func TestSignerReproducesPublishedVector(t *testing.T) {
	priv := vectorKey(t)
	assert.Equal(t, vectorPublic, base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey)))
	assert.Equal(t, vectorBodyHash, nexpay.BodyHash([]byte(vectorBody)))

	message := nexpay.SigningString(vectorMethod, vectorTarget, vectorTimestamp, vectorNonce, vectorIdempotencyKey, []byte(vectorBody))
	assert.Equal(t, strings.Join([]string{
		"nexpay-v1", "POST", vectorTarget, vectorTimestamp, vectorNonce, vectorIdempotencyKey, vectorBodyHash,
	}, "\n"), message)
	assert.Equal(t, vectorSignature, nexpay.Sign(priv, message))

	// The method is upper-cased, as NexPay compares it.
	lower := nexpay.SigningString("post", vectorTarget, vectorTimestamp, vectorNonce, vectorIdempotencyKey, []byte(vectorBody))
	assert.Equal(t, vectorSignature, nexpay.Sign(priv, lower))
}

func TestSigningString_GetHasEmptyIdempotencyLineAndEmptyBodyHash(t *testing.T) {
	got := nexpay.SigningString("GET", "/api/v1/payments/a%2Fb", "1", "n", "", nil)
	assert.Equal(t, "nexpay-v1\nGET\n/api/v1/payments/a%2Fb\n1\nn\n\n"+
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", got)
}

func TestNewNonce_16RandomBytesBase64URL(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		n, err := nexpay.NewNonce()
		require.NoError(t, err)
		assert.Len(t, n, 22)
		assert.NotContains(t, n, "=")
		raw, err := base64.RawURLEncoding.DecodeString(n)
		require.NoError(t, err)
		assert.Len(t, raw, 16)
		seen[n] = true
	}
	assert.Len(t, seen, 200)
}

func TestWebhookVector(t *testing.T) {
	pub := vectorPublicKey(t)
	assert.True(t, nexpay.VerifyWebhookSignature(pub, vectorTimestamp, []byte(vectorWebhookBody), vectorWebhookSignature))
	assert.False(t, nexpay.VerifyWebhookSignature(pub, vectorTimestamp, []byte(vectorWebhookBody+" "), vectorWebhookSignature), "tampered body")
	assert.False(t, nexpay.VerifyWebhookSignature(pub, "1764460801", []byte(vectorWebhookBody), vectorWebhookSignature), "other timestamp")
	assert.False(t, nexpay.VerifyWebhookSignature(pub, vectorTimestamp, []byte(vectorWebhookBody), "not base64!"), "malformed signature")
	assert.False(t, nexpay.VerifyWebhookSignature(pub[:31], vectorTimestamp, []byte(vectorWebhookBody), vectorWebhookSignature), "short key")
}
