// Package nexpaytest is an in-process fake NexPay for tests and for the local
// dev runner (cmd/fake-nexpay). It verifies every request's Ed25519 signature
// for real (key id, timestamp within 300 s, signature over the exact request
// line target and body bytes, nonce replay within 10 minutes), honours
// Idempotency-Key like NexPay, plays the sandbox numbers' outcomes and signs
// webhooks with its own key. No real money, no network beyond loopback.
//
// Ported from Ijwi's tests/nexpay_fake.py; where NexPay's own source differs
// (…05 is rejected at submit, idempotent replays carry Idempotent-Replayed),
// NexPay's behaviour is followed.
package nexpaytest

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments/nexpay"
)

// Outcome is a sandbox number's final status and failure code.
type Outcome struct{ Status, FailureCode string }

// SandboxOutcomes are NexPay's documented sandbox numbers. …05 is rejected at
// submit (the POST already answers FAILED); the others stay PENDING until
// settled. Any other number succeeds.
var SandboxOutcomes = map[string]Outcome{
	"250780000001": {"SUCCESSFUL", ""},
	"250780000002": {"FAILED", "payer_declined"},
	"250780000003": {"EXPIRED", "timeout"},
	"250780000004": {"FAILED", "insufficient_funds"},
	"250780000005": {"FAILED", "payer_not_found"},
}

// rejectedAtSubmit is the sandbox number NexPay refuses as it is submitted.
const rejectedAtSubmit = "250780000005"

const nonceTTL = 10 * time.Minute

// Request is one request the fake received, as it arrived.
type Request struct {
	Method string
	Target string // the request line's target (path and query, as sent)
	Header http.Header
	Body   []byte
}

type options struct {
	clk        clock.Clock
	keyID      string
	pub        ed25519.PublicKey
	autoSettle time.Duration
	onSettle   func(nexpay.Transaction)
	addr       string
}

// Option configures the fake.
type Option func(*options)

// WithClock sets the clock used to check timestamps and sign webhooks.
func WithClock(c clock.Clock) Option { return func(o *options) { o.clk = c } }

// WithClientKey registers an existing client public key instead of generating
// a key pair (ClientPrivateKeyPEM is then empty).
func WithClientKey(keyID string, pub ed25519.PublicKey) Option {
	return func(o *options) { o.keyID, o.pub = keyID, pub }
}

// WithAutoSettle settles each PENDING transaction by its sandbox outcome d
// after it is created (0, the default, waits for Settle).
func WithAutoSettle(d time.Duration) Option { return func(o *options) { o.autoSettle = d } }

// WithOnSettle is called (outside the fake's lock) after each status change
// the fake makes: Settle, auto-settle and the …05 rejection at submit.
func WithOnSettle(fn func(nexpay.Transaction)) Option { return func(o *options) { o.onSettle = fn } }

// WithAddr listens on addr (default 127.0.0.1:0).
func WithAddr(addr string) Option { return func(o *options) { o.addr = addr } }

type tx struct {
	nexpay.Transaction
	phone, description string
	created            time.Time
	seq                int
}

type stored struct {
	hash       [32]byte
	status     int
	body       []byte
	processing bool // NexPay is still working on it: same-key requests get 409 request_in_progress
}

// Server is the fake NexPay.
type Server struct {
	srv   *httptest.Server
	opts  options
	keyID string
	pub   ed25519.PublicKey
	pem   string

	mu        sync.Mutex
	webhook   ed25519.PrivateKey
	nonces    map[string]time.Time
	txs       map[string]*tx
	byRef     map[string]string
	idem      map[string]stored
	requests  []Request
	failNext  []int
	dropNext  int
	hold      map[string]bool        // Idempotency-Keys whose next request is held in progress
	timers    map[string]*time.Timer // pending auto-settlements by transaction id
	closed    bool
	settleWG  sync.WaitGroup
	closeOnce sync.Once
}

// New starts a fake for a test; it is closed when the test ends.
func New(t testing.TB, opts ...Option) *Server {
	t.Helper()
	s, err := NewStandalone(opts...)
	if err != nil {
		t.Fatalf("nexpaytest: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// NewStandalone starts a fake outside a test (cmd/fake-nexpay). Call Close.
func NewStandalone(opts ...Option) (*Server, error) {
	o := options{clk: clock.Real, addr: "127.0.0.1:0"}
	for _, fn := range opts {
		fn(&o)
	}
	s := &Server{
		opts: o, nonces: map[string]time.Time{}, txs: map[string]*tx{}, byRef: map[string]string{},
		idem: map[string]stored{}, timers: map[string]*time.Timer{}, hold: map[string]bool{},
	}
	var err error
	if _, s.webhook, err = ed25519.GenerateKey(rand.Reader); err != nil {
		return nil, err
	}
	s.keyID, s.pub = o.keyID, o.pub
	if s.keyID == "" {
		s.keyID = "pk_test_fake" + randomHex(10)
	}
	if s.pub == nil {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(priv)
		if err != nil {
			return nil, err
		}
		s.pub, s.pem = pub, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	}
	if len(s.pub) != ed25519.PublicKeySize {
		return nil, errors.New("client public key is not 32 bytes")
	}
	l, err := net.Listen("tcp", o.addr)
	if err != nil {
		return nil, err
	}
	s.srv = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	_ = s.srv.Listener.Close()
	s.srv.Listener = l
	s.srv.Start()
	return s, nil
}

// Close stops pending auto-settlements and the server. Safe to call twice.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		for _, t := range s.timers {
			if t.Stop() {
				s.settleWG.Done()
			}
		}
		s.mu.Unlock()
		s.settleWG.Wait()
		s.srv.Close()
	})
}

// URL is the fake's base URL (use it as NEXPAY_BASE_URL).
func (s *Server) URL() string { return s.srv.URL }

// ClientKeyID is the API key id registered with the fake.
func (s *Server) ClientKeyID() string { return s.keyID }

// ClientPublicKey is the registered client public key.
func (s *Server) ClientPublicKey() ed25519.PublicKey { return s.pub }

// ClientPrivateKeyPEM is the generated client key (PKCS#8 PEM), empty when
// WithClientKey supplied the public key.
func (s *Server) ClientPrivateKeyPEM() string { return s.pem }

// ClientConfig is a nexpay.Config that signs with the generated client key
// (no WebhookKey: the client fetches it from the fake).
func (s *Server) ClientConfig() nexpay.Config {
	return nexpay.Config{BaseURL: s.URL(), KeyID: s.keyID, PrivateKey: s.pem}
}

// WebhookPublicKeyBase64 is the fake's webhook public key (NEXPAY_WEBHOOK_KEY).
func (s *Server) WebhookPublicKeyBase64() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return base64.StdEncoding.EncodeToString(s.webhook.Public().(ed25519.PublicKey))
}

// RotateWebhookKey replaces the webhook signing key and returns the new public key.
func (s *Server) RotateWebhookKey() string {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	s.mu.Lock()
	s.webhook = priv
	s.mu.Unlock()
	return s.WebhookPublicKeyBase64()
}

// FailNext makes the next n authenticated requests answer status with a
// NexPay error body (429 rate_limited, 5xx unavailable, else fault).
func (s *Server) FailNext(n, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for range n {
		s.failNext = append(s.failNext, status)
	}
}

// DropNext makes the next n requests close the connection after reading the
// request, with no response (a network error for the client).
func (s *Server) DropNext(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropNext += n
}

// HoldInProgress models a request NexPay is still processing when its client
// gives up: the next request with this Idempotency-Key is processed (a
// transaction may be created) but its connection is closed without an answer,
// and the key stays "processing", so same-key requests get 409
// request_in_progress until ReleaseInProgress. NexPay never re-runs such a key
// on its own (the merchant payments route sets no Rerun).
func (s *Server) HoldInProgress(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hold[key] = true
}

// ReleaseInProgress finishes a held key: same-key requests then get the stored
// original answer, with Idempotent-Replayed: true.
func (s *Server) ReleaseInProgress(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.keyID + "|" + key
	if st, ok := s.idem[k]; ok {
		st.processing = false
		s.idem[k] = st
	}
}

// Requests is every request received, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Request, len(s.requests))
	for i, r := range s.requests {
		out[i] = Request{Method: r.Method, Target: r.Target, Header: r.Header.Clone(), Body: append([]byte(nil), r.Body...)}
	}
	return out
}

// Transactions is every transaction created, oldest first.
func (s *Server) Transactions() []nexpay.Transaction {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := make([]*tx, 0, len(s.txs))
	for _, t := range s.txs {
		all = append(all, t)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].seq < all[j].seq })
	out := make([]nexpay.Transaction, len(all))
	for i, t := range all {
		out[i] = t.Transaction
	}
	return out
}

// Settle moves a transaction to status, or to its sandbox outcome when status
// is empty (any number not in SandboxOutcomes succeeds). Settling a final
// transaction again is allowed (a late approval after EXPIRED, a refund).
func (s *Server) Settle(txID, status string) (nexpay.Transaction, error) {
	s.mu.Lock()
	t, ok := s.txs[txID]
	if !ok {
		s.mu.Unlock()
		return nexpay.Transaction{}, fmt.Errorf("nexpaytest: unknown transaction %q", txID)
	}
	s.settleLocked(t, status)
	out := t.Transaction
	s.mu.Unlock()
	s.notify(out)
	return out, nil
}

func (s *Server) settleLocked(t *tx, status string) {
	outcome, ok := SandboxOutcomes[t.phone]
	if !ok {
		outcome = Outcome{Status: "SUCCESSFUL"}
	}
	if status == "" {
		status = outcome.Status
	}
	t.Status = status
	t.FailureCode = ""
	if status != "SUCCESSFUL" && status == outcome.Status {
		t.FailureCode = outcome.FailureCode
	}
}

func (s *Server) notify(t nexpay.Transaction) {
	if s.opts.onSettle != nil {
		s.opts.onSettle(t)
	}
}

// scheduleLocked arranges the auto-settlement of a PENDING transaction.
func (s *Server) scheduleLocked(id string) {
	if s.opts.autoSettle <= 0 || s.closed {
		return
	}
	s.settleWG.Add(1)
	s.timers[id] = time.AfterFunc(s.opts.autoSettle, func() {
		defer s.settleWG.Done()
		s.mu.Lock()
		delete(s.timers, id)
		t, ok := s.txs[id]
		if s.closed || !ok || t.Status != "PENDING" {
			s.mu.Unlock()
			return
		}
		s.settleLocked(t, "")
		out := t.Transaction
		s.mu.Unlock()
		s.notify(out)
	})
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", b)
}

func bodyHash(method, path string, body []byte) [32]byte {
	return sha256.Sum256(append([]byte(method+" "+path+"\n"), body...))
}
