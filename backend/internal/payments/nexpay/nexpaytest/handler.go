package nexpaytest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/enebula/charge/internal/payments/nexpay"
)

type reply struct {
	status   int
	body     []byte
	replayed bool
	drop     bool // close the connection without answering (the answer is lost)
}

type apiError struct {
	status        int
	code, message string
}

func errReply(status int, code, message string) reply {
	b, _ := json.Marshal(map[string]any{"error": map[string]string{
		"code": code, "message": message, "request_id": "req_" + randomHex(6),
	}})
	return reply{status: status, body: b}
}

func jsonReply(status int, v any) reply {
	b, _ := json.Marshal(v)
	return reply{status: status, body: b}
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		write(w, errReply(400, "invalid_request", "The request body could not be read."))
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, Request{Method: r.Method, Target: r.RequestURI, Header: r.Header.Clone(), Body: body})
	if s.dropNext > 0 {
		s.dropNext--
		s.mu.Unlock()
		hangUp(w)
		return
	}
	out, notify := s.handleLocked(r, body)
	s.mu.Unlock()
	if out.drop {
		hangUp(w)
	} else {
		write(w, out)
	}
	if notify != nil {
		s.notify(*notify)
	}
}

// hangUp closes the connection with no response: a network error for the client.
func hangUp(w http.ResponseWriter) {
	if hj, ok := w.(http.Hijacker); ok {
		if conn, _, err := hj.Hijack(); err == nil {
			_ = conn.Close()
			return
		}
	}
	panic(http.ErrAbortHandler)
}

func write(w http.ResponseWriter, out reply) {
	w.Header().Set("Content-Type", "application/json")
	var env struct {
		Error struct {
			RequestID string `json:"request_id"`
		} `json:"error"`
	}
	if json.Unmarshal(out.body, &env) == nil && env.Error.RequestID != "" {
		w.Header().Set("X-Request-Id", env.Error.RequestID)
	}
	if out.replayed {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	w.WriteHeader(out.status)
	_, _ = w.Write(out.body)
}

// handleLocked answers one request; s.mu is held. notify is a status change
// to report once the lock is released.
func (s *Server) handleLocked(r *http.Request, body []byte) (reply, *nexpay.Transaction) {
	if r.Method == http.MethodGet && r.URL.Path == nexpay.WebhookKeyPath {
		// Unauthenticated at NexPay; a signature, when sent, is still checked here
		// so the client's signing of this call is tested too.
		if r.Header.Get("X-NexPay-Signature") != "" {
			if e := s.authenticateLocked(r, body); e != nil {
				return errReply(e.status, e.code, e.message), nil
			}
		}
		return jsonReply(200, map[string]string{
			"algorithm": "Ed25519", "public_key": base64.StdEncoding.EncodeToString(s.webhook.Public().(ed25519.PublicKey)),
		}), nil
	}
	if e := s.authenticateLocked(r, body); e != nil {
		return errReply(e.status, e.code, e.message), nil
	}
	if len(s.failNext) > 0 {
		st := s.failNext[0]
		s.failNext = s.failNext[1:]
		code := "fault"
		switch {
		case st == 429:
			code = "rate_limited"
		case st >= 500:
			code = "unavailable"
		}
		return errReply(st, code, "Injected fault."), nil
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == nexpay.PaymentsPath:
		return s.idempotentLocked(r, body, s.createPaymentLocked)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, nexpay.PaymentsPath+"/"):
		if len(body) > 0 {
			return errReply(400, "invalid_request", "A GET has no body."), nil
		}
		t, ok := s.txs[strings.TrimPrefix(r.URL.Path, nexpay.PaymentsPath+"/")]
		if !ok {
			return errReply(404, "not_found", "No such transaction."), nil
		}
		return jsonReply(200, txJSON(t)), nil
	}
	return errReply(404, "not_found", "No such route."), nil
}

var digitsRe = regexp.MustCompile(`^[0-9]{1,18}$`)

// authenticateLocked checks the request like NexPay: key id, timestamp, nonce
// format and signature over the signing string built here independently from
// the raw request line and body, then nonce replay.
func (s *Server) authenticateLocked(r *http.Request, body []byte) *apiError {
	if r.Header.Get("X-NexPay-Key") != s.keyID {
		return &apiError{401, "unknown_key", "Unknown API key."}
	}
	ts := r.Header.Get("X-NexPay-Timestamp")
	now := s.opts.clk.Now()
	n, err := strconv.ParseInt(ts, 10, 64)
	if !digitsRe.MatchString(ts) || err != nil || now.Unix()-n > 300 || n-now.Unix() > 300 {
		return &apiError{401, "stale_timestamp", "X-NexPay-Timestamp must be unix seconds within 5 minutes of the current time."}
	}
	nonce := r.Header.Get("X-NexPay-Nonce")
	nb, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(nonce, "="))
	if err != nil || len(nb) != 16 {
		return &apiError{401, "bad_signature", "The request signature does not verify."}
	}
	sig, err := base64.StdEncoding.DecodeString(r.Header.Get("X-NexPay-Signature"))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return &apiError{401, "bad_signature", "The request signature does not verify."}
	}
	sum := sha256.Sum256(body)
	message := strings.Join([]string{
		"nexpay-v1", r.Method, r.RequestURI, ts, nonce, r.Header.Get("Idempotency-Key"), hex.EncodeToString(sum[:]),
	}, "\n")
	if !ed25519.Verify(s.pub, []byte(message), sig) {
		return &apiError{401, "bad_signature", "The request signature does not verify."}
	}
	for k, at := range s.nonces {
		if now.Sub(at) >= nonceTTL {
			delete(s.nonces, k)
		}
	}
	if _, seen := s.nonces[nonce]; seen {
		return &apiError{401, "replay", "This X-NexPay-Nonce was already used."}
	}
	s.nonces[nonce] = now
	return nil
}

// idempotentLocked applies NexPay's Idempotency-Key contract: a stored answer
// (status < 500) is replayed for the same key and body, with
// Idempotent-Replayed: true; another body is 409 idempotency_conflict; a key
// still processing is 409 request_in_progress.
func (s *Server) idempotentLocked(r *http.Request, body []byte, run func([]byte) (reply, *nexpay.Transaction)) (reply, *nexpay.Transaction) {
	key := r.Header.Get("Idempotency-Key")
	if key == "" || len(key) > 255 {
		return errReply(400, "idempotency_key_required", "Send a unique Idempotency-Key header (at most 255 characters) with every POST."), nil
	}
	k := s.keyID + "|" + key
	h := bodyHash(r.Method, r.URL.Path, body)
	if st, ok := s.idem[k]; ok {
		if st.hash != h {
			return errReply(409, "idempotency_conflict", "This Idempotency-Key was already used with a different request."), nil
		}
		if st.processing {
			return errReply(409, "request_in_progress", "A request with this Idempotency-Key is still being processed."), nil
		}
		return reply{status: st.status, body: st.body, replayed: true}, nil
	}
	out, changed := run(body)
	held := s.hold[key]
	delete(s.hold, key)
	if held || (out.status < 500 && out.status != 401 && out.status != 429) {
		s.idem[k] = stored{hash: h, status: out.status, body: out.body, processing: held}
	}
	out.drop = held
	return out, changed
}

func normalisePhone(p string) (string, bool) {
	p = strings.TrimPrefix(strings.TrimSpace(p), "+")
	if !digitsRe.MatchString(p) {
		return "", false
	}
	switch {
	case len(p) == 12 && strings.HasPrefix(p, "250"):
		return p, true
	case len(p) == 10 && strings.HasPrefix(p, "0"):
		return "250" + p[1:], true
	case len(p) == 9:
		return "250" + p, true
	}
	return "", false
}

func (s *Server) createPaymentLocked(body []byte) (reply, *nexpay.Transaction) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var in map[string]any
	if err := dec.Decode(&in); err != nil || in == nil {
		return errReply(400, "invalid_request", "The body must be a JSON object."), nil
	}
	num, ok := in["amount"].(json.Number)
	amount, err := strconv.ParseInt(string(num), 10, 64)
	if !ok || err != nil || amount <= 0 {
		return errReply(422, "invalid_amount", "amount must be a positive whole number."), nil
	}
	rawPhone, _ := in["phone"].(string)
	phone, ok := normalisePhone(rawPhone)
	if !ok {
		return errReply(400, "invalid_phone", "phone must be a Rwandan mobile number."), nil
	}
	ref, _ := in["reference"].(string)
	if ref == "" || len(ref) > 100 {
		return errReply(400, "invalid_request", "reference is required (at most 100 characters)."), nil
	}
	if _, dup := s.byRef[ref]; dup {
		return errReply(409, "duplicate_reference", "A transaction with this reference already exists."), nil
	}
	desc, _ := in["description"].(string)
	t := &tx{
		Transaction: nexpay.Transaction{ID: uuid.NewString(), Reference: ref, Status: "PENDING", Amount: amount},
		phone:       phone, description: desc, created: s.opts.clk.Now().UTC(), seq: len(s.txs),
	}
	s.txs[t.ID], s.byRef[ref] = t, t.ID
	var changed *nexpay.Transaction
	if phone == rejectedAtSubmit {
		s.settleLocked(t, "")
		c := t.Transaction
		changed = &c
	} else {
		s.scheduleLocked(t.ID)
	}
	return jsonReply(201, txJSON(t)), changed
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// txJSON is the Transaction as NexPay answers it (the fields the platform reads and a few more).
func txJSON(t *tx) map[string]any {
	return map[string]any{
		"id": t.ID, "type": "collection", "environment": "sandbox", "status": t.Status, "amount": t.Amount,
		"currency": "RWF", "provider": "mtn_momo", "reference": t.Reference, "description": nullable(t.description),
		"phone": t.phone, "failure_code": nullable(t.FailureCode), "created_at": t.created.Format(time.RFC3339Nano),
	}
}
