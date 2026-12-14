// Package intouchpaytest is an in-process fake of the IntouchPay HTTP
// gateway for tests: POST /requestpayment/ (form) and POST
// /gettransactionstatus/ (JSON), answered with IntouchPay's response codes
// and recorded for assertions. It checks the auth password the way the
// gateway does (sha256(username+accountno+partnerpassword+timestamp)).
package intouchpaytest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"

	"github.com/enebula/charge/internal/config"
)

// Credentials the fake accepts (the legacy tests' values).
const (
	Username        = "bob"
	AccountNo       = "250160000011"
	PartnerPassword = "secretpw"
)

// Request is one recorded call: Form for requestpayment, JSON for status.
type Request struct {
	Path        string
	ContentType string
	Form        url.Values
	JSON        map[string]any
}

// Server is the fake gateway.
type Server struct {
	srv *httptest.Server

	mu          sync.Mutex
	reqs        []Request
	states      map[string]string // requesttransactionid -> responsecode
	txnIDs      map[string]int
	nextTxn     int
	collectCode []string // one-shot requestpayment answers (default 1000)
	drop        int      // close the next n connections without an answer
	dropAfter   int      // process the next n requests, then close without an answer
	statusHTTP  int      // a non-200 status for every gettransactionstatus
	blindByRef  bool     // a status read without transactionid answers 3100
	byTxnOnly   bool     // a status read is looked up by transactionid alone
	echoReq     *string  // requesttransactionid to put in status answers
	echoTxn     *string  // transactionid to put in status answers
	raw         map[string]string
}

// New starts a fake gateway closed at the end of t.
func New(t testing.TB) *Server {
	s := &Server{states: map[string]string{}, txnIDs: map[string]int{}, nextTxn: 1424, raw: map[string]string{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

// URL is the gateway's base URL (IntouchPay's ".../api").
func (s *Server) URL() string { return s.srv.URL + "/api" }

// Config is a complete IntouchPay configuration for this fake.
func (s *Server) Config() config.IntouchPay {
	return config.IntouchPay{
		Username: Username, AccountNo: AccountNo, PartnerPassword: PartnerPassword, BaseURL: s.URL(),
		CallbackURL: "https://enebula.example/api/v1/webhooks/intouchpay",
	}
}

// NextCollect queues requestpayment answer codes (one per call).
func (s *Server) NextCollect(codes ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.collectCode = append(s.collectCode, codes...)
}

// RawReply answers every call to path with body (HTTP 200), verbatim.
func (s *Server) RawReply(path, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raw[path] = body
}

// StatusHTTP makes every status read answer with HTTP code.
func (s *Server) StatusHTTP(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusHTTP = code
}

// BlindWithoutTransactionID makes a status read that names only the request
// transaction id answer 3100 (does not exist) even for an existing payment:
// the unverified gateway behaviour a re-submission probe must not trust.
func (s *Server) BlindWithoutTransactionID() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blindByRef = true
}

// LookupByTransactionIDOnly makes status reads ignore requesttransactionid
// and look the payment up by transactionid alone (3100 when it is empty): a
// gateway that does not bind the two ids.
func (s *Server) LookupByTransactionIDOnly() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byTxnOnly = true
}

// EchoInStatus puts these ids in every status answer (verbatim).
func (s *Server) EchoInStatus(requestTxnID, transactionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.echoReq, s.echoTxn = &requestTxnID, &transactionID
}

// DropNext closes the next n connections before processing them.
func (s *Server) DropNext(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.drop = n
}

// DropAfterProcessing processes the next n requests, then closes the
// connection without answering (the payment exists; the caller cannot know).
func (s *Server) DropAfterProcessing(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropAfter = n
}

// Settle sets the status code the gateway reports for requestTxnID.
func (s *Server) Settle(requestTxnID, code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states[requestTxnID] = code
	if _, ok := s.txnIDs[requestTxnID]; !ok {
		s.nextTxn++
		s.txnIDs[requestTxnID] = s.nextTxn
	}
}

// TransactionID is the gateway's id for requestTxnID ("" if unknown).
func (s *Server) TransactionID(requestTxnID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.txnIDs[requestTxnID]; ok {
		return strconv.Itoa(n)
	}
	return ""
}

// Requests returns the recorded calls.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.reqs...)
}

// Count returns how many calls were made to path ("/requestpayment/" or
// "/gettransactionstatus/").
func (s *Server) Count(path string) int {
	n := 0
	for _, r := range s.Requests() {
		if r.Path == path {
			n++
		}
	}
	return n
}

// Callback is a gateway callback body for requestTxnID with responsecode code,
// in the documented {"jsonpayload": {...}} envelope.
func Callback(requestTxnID, transactionID, code string) []byte {
	b, _ := json.Marshal(map[string]any{"jsonpayload": map[string]any{
		"requesttransactionid": requestTxnID, "transactionid": transactionID, "responsecode": code,
		"status": "Successfull", "statusdesc": "", "referenceno": "",
	}})
	return b
}

// Password is the gateway's auth hash.
func Password(timestamp string) string {
	sum := sha256.Sum256([]byte(Username + AccountNo + PartnerPassword + timestamp))
	return hex.EncodeToString(sum[:])
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.drop > 0 {
		s.drop--
		s.mu.Unlock()
		hangUp(w)
		return
	}
	s.mu.Unlock()

	body, _ := io.ReadAll(r.Body)
	path := r.URL.Path
	if len(path) > 4 && path[:4] == "/api" {
		path = path[4:]
	}
	rec := Request{Path: path, ContentType: r.Header.Get("Content-Type")}
	var user, ts, pw, ref, txn string
	switch path {
	case "/requestpayment/":
		rec.Form, _ = url.ParseQuery(string(body))
		user, ts, pw, ref = rec.Form.Get("username"), rec.Form.Get("timestamp"), rec.Form.Get("password"), rec.Form.Get("requesttransactionid")
	case "/gettransactionstatus/":
		_ = json.Unmarshal(body, &rec.JSON)
		user, _ = rec.JSON["username"].(string)
		ts, _ = rec.JSON["timestamp"].(string)
		pw, _ = rec.JSON["password"].(string)
		ref, _ = rec.JSON["requesttransactionid"].(string)
		txn, _ = rec.JSON["transactionid"].(string)
	default:
		http.NotFound(w, r)
		return
	}

	s.mu.Lock()
	s.reqs = append(s.reqs, rec)
	raw, hasRaw := s.raw[path]
	var out map[string]any
	status := http.StatusOK
	switch {
	case user != Username || pw != Password(ts):
		out = map[string]any{"success": false, "responsecode": "0005", "message": "Invalid Password"}
	case path == "/requestpayment/":
		code := "1000"
		if len(s.collectCode) > 0 {
			code, s.collectCode = s.collectCode[0], s.collectCode[1:]
		}
		if _, dup := s.states[ref]; dup {
			code = "2400"
		} else if code != "1000" && code != "01" && code != "2001" {
			// refused: nothing is created
		} else {
			s.states[ref] = code
			s.nextTxn++
			s.txnIDs[ref] = s.nextTxn
		}
		out = map[string]any{"status": "Pending", "success": code == "1000" || code == "01", "responsecode": code,
			"transactionid": s.txnIDs[ref], "requesttransactionid": ref, "message": "Transaction Pending"}
	default:
		if s.byTxnOnly {
			ref = ""
			for r, id := range s.txnIDs {
				if txn != "" && strconv.Itoa(id) == txn {
					ref = r
				}
			}
		}
		code, ok := s.states[ref]
		if !ok || (txn != "" && strconv.Itoa(s.txnIDs[ref]) != txn) || (txn == "" && s.blindByRef) {
			code = "3100"
		}
		out = map[string]any{"success": code == "01", "responsecode": code, "status": "x", "message": "status"}
		if s.echoReq != nil {
			out["requesttransactionid"] = *s.echoReq
		}
		if s.echoTxn != nil {
			out["transactionid"] = *s.echoTxn
		}
		if s.statusHTTP != 0 {
			status = s.statusHTTP
		}
	}
	dropAfter := s.dropAfter > 0
	if dropAfter {
		s.dropAfter--
	}
	s.mu.Unlock()

	if dropAfter {
		hangUp(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if hasRaw {
		_, _ = io.WriteString(w, raw)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func hangUp(w http.ResponseWriter) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		panic("intouchpaytest: cannot hijack")
	}
	conn, _, err := hj.Hijack()
	if err == nil {
		_ = conn.Close()
	}
}
