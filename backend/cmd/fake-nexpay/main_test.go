package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments/nexpay"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

var lineRe = regexp.MustCompile(`listening on (http://\S+) .*webhook_public_key=(\S+)`)

// start runs the command until the test ends and returns its base URL and webhook key.
func start(t *testing.T, args []string, getenv func(string) string) (string, string, *syncBuffer) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	out := &syncBuffer{}
	errc := make(chan error, 1)
	go func() { errc <- run(ctx, args, getenv, out) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-errc:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("fake-nexpay did not stop")
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if m := lineRe.FindStringSubmatch(out.String()); m != nil {
			return m[1], m[2], out
		}
		select {
		case err := <-errc:
			t.Fatalf("fake-nexpay exited: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatalf("no startup line; output: %q", out.String())
	return "", "", nil
}

func keyPair(t *testing.T) (ed25519.PublicKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	return pub, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func TestRun_RefusesProduction(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"ENEBULA_ENV production": {"ENEBULA_ENV": "production"},
		"ENVIRONMENT prod":       {"ENVIRONMENT": "prod"},
		"ENEBULA_ENV wins":       {"ENEBULA_ENV": "staging", "ENVIRONMENT": "development"},
	} {
		err := run(context.Background(), []string{"--addr", "127.0.0.1:0", "--client-public-key", "x"}, env(vars), io.Discard)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "production", name)
	}
}

func TestRun_NeedsAClientKey(t *testing.T) {
	err := run(context.Background(), []string{"--addr", "127.0.0.1:0"}, env(nil), io.Discard)
	require.Error(t, err)
	err = run(context.Background(), []string{"--addr", "127.0.0.1:0", "--client-public-key", "bm90IGEga2V5"}, env(nil), io.Discard)
	require.Error(t, err)
}

func TestRun_ServesSignedAPIAndPrintsOneLine(t *testing.T) {
	pub, privPEM := keyPair(t)
	keyOut := filepath.Join(t.TempDir(), "webhook.key")
	base, whKey, out := start(t, []string{
		"--addr", "127.0.0.1:0", "--client-key-id", "pk_test_dev",
		"--client-public-key", base64.StdEncoding.EncodeToString(pub), "--webhook-key-out", keyOut,
	}, env(map[string]string{"ENEBULA_ENV": "development"}))

	assert.Equal(t, 1, strings.Count(out.String(), "\n"), "one startup line")
	assert.NotContains(t, out.String(), "PRIVATE KEY")
	written, err := os.ReadFile(keyOut)
	require.NoError(t, err)
	assert.Equal(t, whKey, strings.TrimSpace(string(written)))

	cli, err := nexpay.NewClient(nexpay.Config{BaseURL: base, KeyID: "pk_test_dev", PrivateKey: privPEM}, nil, clock.Real)
	require.NoError(t, err)
	tx, err := cli.CreatePayment(context.Background(), nexpay.CreatePaymentInput{AmountRWF: 5000, Phone: "250780000001", Reference: "EBC-dev", IdempotencyKey: "EBC-dev"})
	require.NoError(t, err)
	assert.Equal(t, "PENDING", tx.Status)
}

func TestRun_PublicKeyFromPEMFile(t *testing.T) {
	pub, privPEM := keyPair(t)
	der, err := x509.MarshalPKIXPublicKey(pub)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "client.pub.pem")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), 0o600))
	base, _, _ := start(t, []string{"--addr", "127.0.0.1:0", "--client-key-id", "pk_test_dev", "--client-public-key-file", path}, env(nil))
	cli, err := nexpay.NewClient(nexpay.Config{BaseURL: base, KeyID: "pk_test_dev", PrivateKey: privPEM}, nil, clock.Real)
	require.NoError(t, err)
	_, err = cli.GetPayment(context.Background(), "nope")
	var ne *nexpay.Error
	require.ErrorAs(t, err, &ne)
	assert.Equal(t, 404, ne.Status, "signature accepted, then not found")
}

func TestRun_GeneratesClientKeyWhenAsked(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "client.pem")
	base, _, out := start(t, []string{"--addr", "127.0.0.1:0", "--client-key-out", keyFile}, env(nil))
	info, err := os.Stat(keyFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	assert.Contains(t, out.String(), keyFile)
	assert.NotContains(t, out.String(), "PRIVATE KEY")
	cli, err := nexpay.NewClient(nexpay.Config{BaseURL: base, KeyID: defaultKeyID, PrivateKey: keyFile}, nil, clock.Real)
	require.NoError(t, err)
	_, err = cli.CreatePayment(context.Background(), nexpay.CreatePaymentInput{AmountRWF: 5, Phone: "250780000001", Reference: "r", IdempotencyKey: "k"})
	require.NoError(t, err)
}

func TestRun_AutoSettlesAndDeliversSignedWebhooks(t *testing.T) {
	type delivery struct {
		hdr  http.Header
		body []byte
	}
	got := make(chan delivery, 4)
	var calls sync.Mutex
	n := 0
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls.Lock()
		n++
		first := n == 1
		calls.Unlock()
		if first { // the first try fails: the fake retries
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		got <- delivery{r.Header.Clone(), b}
	}))
	t.Cleanup(recv.Close)

	pub, privPEM := keyPair(t)
	base, whKey, _ := start(t, []string{
		"--addr", "127.0.0.1:0", "--client-key-id", "pk_test_dev", "--client-public-key", base64.StdEncoding.EncodeToString(pub),
		"--settle-after", "20ms", "--webhook-url", recv.URL + "/api/v1/webhooks/nexpay",
	}, env(nil))
	cli, err := nexpay.NewClient(nexpay.Config{BaseURL: base, KeyID: "pk_test_dev", PrivateKey: privPEM, WebhookKey: whKey}, nil, clock.Real)
	require.NoError(t, err)
	tx, err := cli.CreatePayment(context.Background(), nexpay.CreatePaymentInput{AmountRWF: 5000, Phone: "250780000002", Reference: "EBC-wh", IdempotencyKey: "EBC-wh"})
	require.NoError(t, err)

	select {
	case d := <-got:
		assert.True(t, cli.VerifyWebhook(context.Background(), d.hdr.Get("X-NexPay-Timestamp"), d.hdr.Get("X-NexPay-Signature"), d.body))
		assert.Contains(t, string(d.body), tx.ID)
		assert.Contains(t, string(d.body), `"payment.failed"`)
	case <-time.After(10 * time.Second):
		t.Fatal("no webhook delivered")
	}
	settled, err := cli.GetPayment(context.Background(), tx.ID)
	require.NoError(t, err)
	assert.Equal(t, "FAILED", settled.Status)
}

func TestRun_KeyOutputsNeverOverwriteOrFollowSymlinks(t *testing.T) {
	pub, _ := keyPair(t)
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing")
	require.NoError(t, os.WriteFile(existing, []byte("keep me"), 0o600))
	target := filepath.Join(dir, "target")
	require.NoError(t, os.WriteFile(target, []byte("target"), 0o600))
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(target, link))
	dangling := filepath.Join(dir, "dangling")
	require.NoError(t, os.Symlink(filepath.Join(dir, "nowhere"), dangling))
	pubArg := base64.StdEncoding.EncodeToString(pub)

	for name, args := range map[string][]string{
		"client key over a file":       {"--client-key-out", existing},
		"client key through a symlink": {"--client-key-out", link},
		"client key dangling symlink":  {"--client-key-out", dangling},
		"webhook key over a file":      {"--client-public-key", pubArg, "--webhook-key-out", existing},
		"webhook key through symlink":  {"--client-public-key", pubArg, "--webhook-key-out", link},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // it must fail before serving; if not, it stops at once
		err := run(ctx, append([]string{"--addr", "127.0.0.1:0"}, args...), env(nil), io.Discard)
		assert.Error(t, err, name)
	}
	b, _ := os.ReadFile(existing)
	assert.Equal(t, "keep me", string(b))
	b, _ = os.ReadFile(target)
	assert.Equal(t, "target", string(b))
	_, err := os.Stat(filepath.Join(dir, "nowhere"))
	assert.True(t, os.IsNotExist(err), "a dangling symlink is not followed")

	whOut := filepath.Join(dir, "wh.key")
	start(t, []string{"--addr", "127.0.0.1:0", "--client-public-key", pubArg, "--webhook-key-out", whOut}, env(nil))
	info, err := os.Stat(whOut)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
