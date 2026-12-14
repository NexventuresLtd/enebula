// Command fake-nexpay serves the in-process fake NexPay (nexpaytest) on a
// local port for development: signed requests are verified for real, the
// sandbox numbers play their outcomes, settlements can be automatic and their
// signed webhooks delivered. No real money. It refuses to run in production.
//
//	fake-nexpay --addr 127.0.0.1:8099 --client-key-id pk_test_dev --client-public-key <base64|PEM> \
//	    --settle-after 3s --webhook-url http://127.0.0.1:8000/api/v1/webhooks/nexpay \
//	    --webhook-key-out .dev/nexpay-webhook.key
//
// Without a client public key it generates a key pair and writes the private
// key (PKCS#8 PEM, mode 0600) to --client-key-out. It prints one line with the
// listen address and the webhook public key; never a private key.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/payments/nexpay"
	"github.com/enebula/charge/internal/payments/nexpay/nexpaytest"
)

const defaultKeyID = "pk_test_enebula_dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "fake-nexpay:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer) error {
	envName := strings.TrimSpace(getenv("ENEBULA_ENV"))
	if envName == "" {
		envName = strings.TrimSpace(getenv("ENVIRONMENT"))
	}
	if envName == "" {
		envName = "development"
	}
	if (config.Config{Env: envName}).IsProduction() {
		return fmt.Errorf("refusing to run: environment %q looks like production (development, dev or test only)", envName)
	}

	fs := flag.NewFlagSet("fake-nexpay", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addr := fs.String("addr", "127.0.0.1:8099", "listen address")
	keyID := fs.String("client-key-id", defaultKeyID, "API key id the client signs with")
	pubFile := fs.String("client-public-key-file", "", "client Ed25519 public key file (base64 raw key or PEM)")
	pubText := fs.String("client-public-key", "", "client Ed25519 public key (base64 raw key or PEM)")
	keyOut := fs.String("client-key-out", "", "without a public key: write a generated client private key (PEM) here")
	settleAfter := fs.Duration("settle-after", 3*time.Second, "auto-settle pending transactions after this delay (0 disables)")
	webhookURL := fs.String("webhook-url", "", "deliver signed webhooks for settled transactions to this URL")
	webhookKeyOut := fs.String("webhook-key-out", "", "write the webhook public key (base64) to this file")
	if err := fs.Parse(args); err != nil {
		return err
	}

	pub, generated, err := clientKey(*pubText, *pubFile, *keyOut)
	if err != nil {
		return err
	}

	var srvRef atomic.Pointer[nexpaytest.Server]
	var deliveries sync.WaitGroup
	opts := []nexpaytest.Option{
		nexpaytest.WithAddr(*addr), nexpaytest.WithClientKey(*keyID, pub), nexpaytest.WithAutoSettle(*settleAfter),
	}
	if *webhookURL != "" {
		url := *webhookURL
		opts = append(opts, nexpaytest.WithOnSettle(func(tx nexpay.Transaction) {
			if srv := srvRef.Load(); srv != nil && ctx.Err() == nil {
				deliveries.Go(func() { deliver(ctx, srv, url, tx) })
			}
		}))
	}
	srv, err := nexpaytest.NewStandalone(opts...)
	if err != nil {
		return err
	}
	srvRef.Store(srv)
	whKey := srv.WebhookPublicKeyBase64()
	if *webhookKeyOut != "" {
		if err := writeNew(*webhookKeyOut, []byte(whKey+"\n")); err != nil {
			srv.Close()
			return fmt.Errorf("writing --webhook-key-out: %w", err)
		}
	}
	extra := ""
	if generated {
		extra = " client_private_key_file=" + *keyOut
	}
	_, _ = fmt.Fprintf(stdout, "fake-nexpay listening on %s client_key_id=%s webhook_public_key=%s%s\n", srv.URL(), *keyID, whKey, extra)

	<-ctx.Done()
	srv.Close() // no settlement (hence no new delivery) after this
	deliveries.Wait()
	return nil
}

// clientKey reads the client's public key, or generates a pair and writes the
// private half to keyOut. generated reports the latter.
func clientKey(text, file, keyOut string) (ed25519.PublicKey, bool, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, false, errors.New("the client public key file could not be read")
		}
		text = string(b)
	}
	if strings.TrimSpace(text) != "" {
		pub, err := parsePublicKey(text)
		return pub, false, err
	}
	if keyOut == "" {
		return nil, false, errors.New("give --client-public-key, --client-public-key-file or --client-key-out")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, false, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, false, err
	}
	if err := writeNew(keyOut, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})); err != nil {
		return nil, false, fmt.Errorf("writing --client-key-out: %w", err)
	}
	return pub, true, nil
}

// writeNew creates path (mode 0600) and writes data. It refuses an existing
// file and never follows a symlink: O_EXCL with O_CREATE fails on any existing
// path, a dangling symlink included.
func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("refusing to overwrite or follow an existing path: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// parsePublicKey accepts a base64 raw 32-byte key or a PKIX PEM public key.
func parsePublicKey(text string) (ed25519.PublicKey, error) {
	text = strings.TrimSpace(text)
	bad := errors.New("the client public key is not an Ed25519 public key (base64 of 32 bytes, or PEM)")
	if strings.Contains(text, "-----BEGIN") {
		block, _ := pem.Decode([]byte(strings.ReplaceAll(text, `\n`, "\n")))
		if block == nil {
			return nil, bad
		}
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, bad
		}
		pub, ok := key.(ed25519.PublicKey)
		if !ok {
			return nil, bad
		}
		return pub, nil
	}
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, bad
	}
	return ed25519.PublicKey(raw), nil
}

// deliver posts the transaction's signed webhook, up to 3 tries (re-signed
// with a fresh timestamp each time, same event id and body) until a 2xx.
func deliver(ctx context.Context, srv *nexpaytest.Server, url string, tx nexpay.Transaction) {
	h, body := srv.SignedWebhook("", tx)
	for try := range 3 {
		if try > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond << (try - 1)):
			}
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			h.Set("X-NexPay-Timestamp", ts)
			h.Set("X-NexPay-Signature", srv.SignWebhookBody(ts, body))
		}
		res, err := srv.Deliver(ctx, url, h, body)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
			_ = res.Body.Close()
			if res.StatusCode >= 200 && res.StatusCode < 300 {
				return
			}
		}
	}
	fmt.Fprintf(os.Stderr, "fake-nexpay: webhook %s for transaction %s not delivered after 3 tries\n",
		nexpaytest.EventType(tx.Status), tx.ID)
}
