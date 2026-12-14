package nexpay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	// TimestampTolerance: webhook timestamps further than this from our clock
	// (either direction) are refused.
	TimestampTolerance = 300 * time.Second
	// webhookKeyRefetch: the webhook key is fetched at most this often, so
	// forged deliveries cannot make us hammer NexPay.
	webhookKeyRefetch = time.Minute
)

// webhookKeys caches NexPay's webhook public key. A configured key
// (NEXPAY_WEBHOOK_KEY) is authoritative: it is never fetched or replaced. A
// fetched key is cached and refetched, at most once a minute, when a
// verification fails (NexPay may have rotated it).
type webhookKeys struct {
	mu         sync.Mutex
	key        ed25519.PublicKey
	configured bool
	attempted  bool      // a fetch was tried
	lastFetch  time.Time // when the last fetch was tried (success or not)
}

func newWebhookKeys(configured string) (*webhookKeys, error) {
	s := bytes.TrimSpace([]byte(configured))
	if len(s) == 0 {
		return &webhookKeys{}, nil
	}
	key, err := base64.StdEncoding.DecodeString(string(s))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return nil, configError("NEXPAY_WEBHOOK_KEY is not a base64 Ed25519 public key (32 bytes)")
	}
	return &webhookKeys{key: ed25519.PublicKey(key), configured: true}, nil
}

// VerifyWebhookSignature checks base64 Ed25519 sig over timestamp + "." + raw.
func VerifyWebhookSignature(pub ed25519.PublicKey, timestamp string, raw []byte, sig string) bool {
	s, ok := decodeSignature(sig)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(pub, webhookMessage(timestamp, raw), s)
}

func webhookMessage(timestamp string, raw []byte) []byte {
	msg := make([]byte, 0, len(timestamp)+1+len(raw))
	msg = append(msg, timestamp...)
	msg = append(msg, '.')
	return append(msg, raw...)
}

func decodeSignature(sig string) ([]byte, bool) {
	if sig == "" {
		return nil, false
	}
	s, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(s) != ed25519.SignatureSize {
		return nil, false
	}
	return s, true
}

// timestampFresh: unix seconds (digits only) within TimestampTolerance of now.
func timestampFresh(ts string, now time.Time) bool {
	if ts == "" || len(ts) > 18 {
		return false
	}
	for i := 0; i < len(ts); i++ {
		if ts[i] < '0' || ts[i] > '9' {
			return false
		}
	}
	n, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	d := now.Unix() - n
	tol := int64(TimestampTolerance / time.Second)
	return d <= tol && d >= -tol
}

// VerifyWebhook checks a delivery before anything is applied: the timestamp is
// within 300 s of our clock, and the signature verifies over timestamp + "." +
// raw body with NexPay's webhook key (configured, else fetched and cached;
// refetched at most once a minute when verification fails).
func (c *Client) VerifyWebhook(ctx context.Context, timestamp, signature string, raw []byte) bool {
	if !timestampFresh(timestamp, c.clk.Now()) {
		return false
	}
	sig, ok := decodeSignature(signature)
	if !ok {
		return false
	}
	msg := webhookMessage(timestamp, raw)

	w := c.wh
	w.mu.Lock()
	defer w.mu.Unlock()
	key := w.key
	if key == nil && !w.configured {
		key = c.fetchWebhookKeyLocked(ctx)
	}
	if key != nil && ed25519.Verify(key, msg, sig) {
		return true
	}
	if w.configured {
		return false
	}
	fresh := c.fetchWebhookKeyLocked(ctx)
	if fresh != nil && !bytes.Equal(fresh, key) {
		return ed25519.Verify(fresh, msg, sig)
	}
	return false
}

// fetchWebhookKeyLocked fetches the key unless a fetch was tried less than a
// minute ago; it returns the newly fetched key or nil. c.wh.mu must be held.
func (c *Client) fetchWebhookKeyLocked(ctx context.Context) ed25519.PublicKey {
	w := c.wh
	now := c.clk.Now()
	if w.attempted && now.Sub(w.lastFetch) < webhookKeyRefetch {
		return nil
	}
	w.attempted, w.lastFetch = true, now
	status, raw, err := c.call(ctx, http.MethodGet, WebhookKeyPath, nil, "", webhookKeyTimeout, 1)
	if err != nil {
		return nil // already logged by call
	}
	var body struct {
		PublicKey string `json:"public_key"`
	}
	key, derr := []byte(nil), json.Unmarshal(raw, &body)
	if derr == nil {
		key, derr = base64.StdEncoding.DecodeString(body.PublicKey)
	}
	if derr != nil || len(key) != ed25519.PublicKeySize {
		c.log.Warn().Int("status", status).Str("code", "invalid_response").Msg("nexpay webhook key fetch failed")
		return nil
	}
	w.key = ed25519.PublicKey(key)
	return w.key
}
