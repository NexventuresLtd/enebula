package nexpay_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/payments/nexpay/nexpaytest"
)

func pkcs8PEM(t testing.TB, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// pemBodyOf is the base64 between the BEGIN and END lines.
func pemBodyOf(p string) string {
	lines := strings.Split(strings.TrimSpace(p), "\n")
	return strings.Join(lines[1:len(lines)-1], "\n")
}

func fmtV(v any) string { return fmt.Sprintf("%v %+v %#v %s", v, v, v, v) }

// signsLikeVector proves the client loaded the vector key: a request it signs
// verifies at a fake that knows only the vector public key.
func signsLikeVector(t *testing.T, privateKey string) {
	t.Helper()
	fake := nexpaytest.New(t, nexpaytest.WithClientKey("pk_test_vector", vectorPublicKey(t)))
	cli, err := nexpay.NewClient(nexpay.Config{BaseURL: fake.URL(), KeyID: "pk_test_vector", PrivateKey: privateKey}, nil, clock.Real)
	require.NoError(t, err)
	_, err = cli.CreatePayment(context.Background(), payment("250780000001", "EBC-key"))
	require.NoError(t, err)
}

func TestNewClient_PrivateKeyFromPathInlinePEMAndEscapedNewlines(t *testing.T) {
	pemText := pkcs8PEM(t, vectorKey(t))
	path := filepath.Join(t.TempDir(), "nexpay.pem")
	require.NoError(t, os.WriteFile(path, []byte(pemText), 0o600))

	t.Run("path", func(t *testing.T) { signsLikeVector(t, path) })
	t.Run("inline PEM", func(t *testing.T) { signsLikeVector(t, pemText) })
	t.Run("literal backslash-n", func(t *testing.T) {
		oneLine := strings.ReplaceAll(pemText, "\n", `\n`)
		require.NotContains(t, oneLine, "\n")
		signsLikeVector(t, oneLine)
	})
	t.Run("surrounding whitespace", func(t *testing.T) { signsLikeVector(t, "  "+pemText+"\n\n") })
}

func TestNewClient_ConfigErrors(t *testing.T) {
	good := pkcs8PEM(t, vectorKey(t))
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ecPEM := pkcs8PEM(t, ecKey)
	secretPath := "/nonexistent/very-secret-file-name.pem"

	cases := map[string]struct {
		cfg     nexpay.Config
		mustNot []string
	}{
		"empty key id":      {cfg: nexpay.Config{BaseURL: "http://x", PrivateKey: good}},
		"blank key id":      {cfg: nexpay.Config{BaseURL: "http://x", KeyID: "  ", PrivateKey: good}},
		"empty private key": {cfg: nexpay.Config{BaseURL: "http://x", KeyID: "pk_test_1"}},
		"empty base url":    {cfg: nexpay.Config{KeyID: "pk_test_1", PrivateKey: good}},
		"bad base url":      {cfg: nexpay.Config{BaseURL: "ftp://x", KeyID: "pk_test_1", PrivateKey: good}},
		"wrong key type": {
			cfg:     nexpay.Config{BaseURL: "http://x", KeyID: "pk_test_1", PrivateKey: ecPEM},
			mustNot: []string{pemBodyOf(ecPEM)},
		},
		"garbage PEM": {
			cfg:     nexpay.Config{BaseURL: "http://x", KeyID: "pk_test_1", PrivateKey: "-----BEGIN PRIVATE KEY-----\nAAAAsecretish\n-----END PRIVATE KEY-----"},
			mustNot: []string{"AAAAsecretish"},
		},
		"missing file": {
			cfg:     nexpay.Config{BaseURL: "http://x", KeyID: "pk_test_1", PrivateKey: secretPath},
			mustNot: []string{"very-secret-file-name"},
		},
		"file is not a PEM": {
			cfg: nexpay.Config{BaseURL: "http://x", KeyID: "pk_test_1", PrivateKey: func() string {
				p := filepath.Join(t.TempDir(), "k.pem")
				require.NoError(t, os.WriteFile(p, []byte("FILECONTENTSECRET"), 0o600))
				return p
			}()},
			mustNot: []string{"FILECONTENTSECRET"},
		},
		"bad webhook key": {
			cfg: nexpay.Config{BaseURL: "http://x", KeyID: "pk_test_1", PrivateKey: good, WebhookKey: "not-a-key"},
		},
		"short webhook key": {
			cfg: nexpay.Config{BaseURL: "http://x", KeyID: "pk_test_1", PrivateKey: good, WebhookKey: "AAAA"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cli, err := nexpay.NewClient(tc.cfg, nil, clock.Real)
			require.Error(t, err)
			assert.Nil(t, cli)
			assert.ErrorIs(t, err, nexpay.ErrConfig)
			for _, s := range tc.mustNot {
				assert.NotContains(t, err.Error(), s)
			}
			assert.NotContains(t, err.Error(), pemBodyOf(good))
		})
	}
}

func TestKeyEnvironment(t *testing.T) {
	good := pkcs8PEM(t, vectorKey(t))
	for keyID, want := range map[string]string{"pk_test_abc": "sandbox", "pk_live_abc": "live", "other": "sandbox"} {
		cli, err := nexpay.NewClient(nexpay.Config{BaseURL: "http://127.0.0.1:1", KeyID: keyID, PrivateKey: good}, nil, clock.Real)
		require.NoError(t, err)
		assert.Equal(t, want, cli.KeyEnvironment(), keyID)
	}
}

func TestClient_FormattingHidesKey(t *testing.T) {
	priv := vectorKey(t)
	cli, err := nexpay.NewClient(nexpay.Config{BaseURL: "http://127.0.0.1:1", KeyID: "pk_test_abc", PrivateKey: pkcs8PEM(t, priv)}, nil, clock.Real)
	require.NoError(t, err)
	out := fmtV(cli) + fmtV(*cli)
	assert.NotContains(t, out, fmt.Sprint([]byte(priv)))
	assert.NotContains(t, out, fmt.Sprintf("%x", []byte(priv.Seed())))
	assert.NotContains(t, out, fmt.Sprintf("%#v", []byte(priv)[:4]))
}
