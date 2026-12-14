package sim

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

const (
	testID       = "DOVE-01"
	testPassword = "correct-horse-battery-staple"
	testTag      = "0123456789abcdef"
)

// frame is one CALL the simulator sent.
type frame struct {
	conn    int // which connection of the simulator carried it (1, 2, ...)
	id      string
	action  string
	payload map[string]any
}

// get walks nested keys: get("meterValue", 0, "timestamp").
func (f frame) get(path ...any) any {
	var cur any = f.payload
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := cur.(map[string]any)
			if !ok {
				return nil
			}
			cur = m[k]
		case int:
			a, ok := cur.([]any)
			if !ok || k >= len(a) {
				return nil
			}
			cur = a[k]
		}
	}
	return cur
}

func (f frame) str(path ...any) string {
	s, _ := f.get(path...).(string)
	return s
}

func (f frame) num(path ...any) int64 {
	n, _ := f.get(path...).(float64)
	return int64(n)
}

// sample is the value of a measurand in a MeterValues frame.
func (f frame) sample(measurand string) (string, string) {
	vals, _ := f.get("meterValue", 0, "sampledValue").([]any)
	for _, v := range vals {
		m, _ := v.(map[string]any)
		if m["measurand"] == measurand {
			val, _ := m["value"].(string)
			unit, _ := m["unit"].(string)
			return val, unit
		}
	}
	return "", ""
}

// callErr is a CALLERROR.
type callErr struct{ code, desc string }

// csms is a minimal OCPP 1.6J central system for the simulator's tests: it
// checks Basic auth and the subprotocol, answers every action as a gateway
// would, records every frame in order, and can misbehave on demand (refuse
// upgrades, hang up mid-request, answer with errors).
type csms struct {
	t        *testing.T
	srv      *httptest.Server
	identity string
	password string

	mu             sync.Mutex
	frames         []frame
	conns          []*csmsConn
	upgrades       int
	interval       int
	bootStatus     string
	tagStatus      string
	nextTx         int
	refuseUpgrades int // answer this many upgrades with 503
	authStatus     int // answer every upgrade with this status
	hangUp         map[string]int
	callError      map[string]int
	subprotocol    string
	userAgentPath  string
	changed        chan struct{}
	pending        map[string]chan []json.RawMessage
	callSeq        int
}

type csmsConn struct {
	n       int
	c       *csms
	ws      *websocket.Conn
	wmu     sync.Mutex
	readErr error // why the read loop ended (guarded by csms.mu)
	ended   bool
}

func newCSMS(t *testing.T) *csms { return newCSMSWith(t, false) }

// newCSMSWith can serve wss:// with a self-signed certificate.
func newCSMSWith(t *testing.T, useTLS bool) *csms {
	t.Helper()
	c := &csms{t: t, identity: testID, password: testPassword, interval: 30, bootStatus: "Accepted", tagStatus: "Accepted",
		nextTx: 100, hangUp: map[string]int{}, callError: map[string]int{}, changed: make(chan struct{}),
		pending: map[string]chan []json.RawMessage{}}
	c.srv = httptest.NewUnstartedServer(http.HandlerFunc(c.serve))
	if useTLS {
		c.srv.StartTLS()
	} else {
		c.srv.Start()
	}
	t.Cleanup(c.srv.Close)
	return c
}

func (c *csms) url() string { return "ws" + strings.TrimPrefix(c.srv.URL, "http") + "/ocpp" }

func (c *csms) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *csms) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.upgrades++
	c.notifyLocked()
	status := c.authStatus
	refuse := c.refuseUpgrades > 0
	if refuse {
		c.refuseUpgrades--
	}
	c.mu.Unlock()
	user, pass, ok := r.BasicAuth()
	switch {
	case status != 0:
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		http.Error(w, http.StatusText(status), status)
		return
	case r.URL.Path != "/ocpp/"+c.identity:
		http.NotFound(w, r)
		return
	case !ok || user != c.identity || pass != c.password:
		w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	case refuse:
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		return
	}
	up := websocket.Upgrader{Subprotocols: []string{"ocpp1.6"}, CheckOrigin: func(*http.Request) bool { return true }}
	ws, err := up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.subprotocol = ws.Subprotocol()
	cc := &csmsConn{n: len(c.conns) + 1, c: c, ws: ws}
	c.conns = append(c.conns, cc)
	c.notifyLocked()
	c.mu.Unlock()
	go cc.readLoop()
}

func (cc *csmsConn) write(v any) {
	cc.wmu.Lock()
	defer cc.wmu.Unlock()
	_ = cc.ws.WriteJSON(v)
}

func (cc *csmsConn) readLoop() {
	defer func() { _ = cc.ws.Close() }()
	for {
		_, data, err := cc.ws.ReadMessage()
		if err != nil {
			cc.c.mu.Lock()
			cc.readErr, cc.ended = err, true
			cc.c.notifyLocked()
			cc.c.mu.Unlock()
			return
		}
		var arr []json.RawMessage
		if json.Unmarshal(data, &arr) != nil || len(arr) < 3 {
			continue
		}
		var typ int
		var id string
		_ = json.Unmarshal(arr[0], &typ)
		_ = json.Unmarshal(arr[1], &id)
		switch typ {
		case 2:
			var action string
			_ = json.Unmarshal(arr[2], &action)
			var payload map[string]any
			if len(arr) > 3 {
				_ = json.Unmarshal(arr[3], &payload)
			}
			cc.c.onCall(cc, frame{conn: cc.n, id: id, action: action, payload: payload})
		case 3, 4:
			cc.c.mu.Lock()
			ch := cc.c.pending[id]
			delete(cc.c.pending, id)
			cc.c.mu.Unlock()
			if ch != nil {
				ch <- arr
			}
		}
	}
}

func (c *csms) onCall(cc *csmsConn, f frame) {
	c.mu.Lock()
	c.frames = append(c.frames, f)
	c.notifyLocked()
	hang := c.hangUp[f.action] > 0
	if hang {
		c.hangUp[f.action]--
	}
	fail := c.callError[f.action] > 0
	if fail {
		c.callError[f.action]--
	}
	interval, bootStatus, tagStatus := c.interval, c.bootStatus, c.tagStatus
	var txID int
	if f.action == "StartTransaction" && !hang && !fail {
		c.nextTx++
		txID = c.nextTx
	}
	c.mu.Unlock()

	if hang { // the message arrived, the answer never will
		_ = cc.ws.UnderlyingConn().Close()
		return
	}
	if fail {
		cc.write([]any{4, f.id, "InternalError", "temporary failure, retry later", map[string]any{}})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	var res any = map[string]any{}
	switch f.action {
	case "BootNotification":
		res = map[string]any{"status": bootStatus, "currentTime": now, "interval": interval}
	case "Heartbeat":
		res = map[string]any{"currentTime": now}
	case "StartTransaction":
		res = map[string]any{"transactionId": txID, "idTagInfo": map[string]any{"status": tagStatus}}
	case "StopTransaction":
		res = map[string]any{"idTagInfo": map[string]any{"status": "Accepted"}}
	}
	cc.write([]any{3, f.id, res})
}

// current is the latest connection (nil before the first).
func (c *csms) current() *csmsConn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.conns) == 0 {
		return nil
	}
	return c.conns[len(c.conns)-1]
}

// call sends a request to the simulator and waits for its answer: the result
// object, or the CALLERROR.
func (c *csms) call(action string, payload any) (map[string]any, *callErr) {
	c.t.Helper()
	cc := c.current()
	require.NotNil(c.t, cc, "the simulator is not connected")
	c.mu.Lock()
	c.callSeq++
	id := fmt.Sprintf("csms-%d", c.callSeq)
	ch := make(chan []json.RawMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	cc.write([]any{2, id, action, payload})
	select {
	case arr := <-ch:
		var typ int
		_ = json.Unmarshal(arr[0], &typ)
		if typ == 4 {
			var code, desc string
			_ = json.Unmarshal(arr[2], &code)
			if len(arr) > 3 {
				_ = json.Unmarshal(arr[3], &desc)
			}
			return nil, &callErr{code, desc}
		}
		var res map[string]any
		_ = json.Unmarshal(arr[2], &res)
		return res, nil
	case <-time.After(5 * time.Second):
		c.t.Fatalf("no answer to %s", action)
		return nil, nil
	}
}

// status sends a command and returns the "status" of its answer.
func (c *csms) status(action string, payload any) string {
	c.t.Helper()
	res, ce := c.call(action, payload)
	require.Nil(c.t, ce, "%s was answered with an error", action)
	s, _ := res["status"].(string)
	return s
}

// drop closes the current connection abruptly.
func (c *csms) drop() {
	if cc := c.current(); cc != nil {
		_ = cc.ws.UnderlyingConn().Close()
	}
}

func (c *csms) set(f func(*csms)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(c)
	c.notifyLocked()
}

// wait blocks until cond (called with the lock held) is true.
func (c *csms) wait(what string, cond func() bool) {
	c.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		c.mu.Lock()
		ok := cond()
		ch := c.changed
		c.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-ch:
		case <-deadline:
			c.t.Fatalf("timed out waiting for %s\n%s", what, c.dump())
		}
	}
}

func (c *csms) dump() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var b strings.Builder
	for i, f := range c.frames {
		fmt.Fprintf(&b, "  %d conn%d %s %v\n", i, f.conn, f.action, f.payload)
	}
	return b.String()
}

// of returns the frames of an action so far.
func (c *csms) of(action string) []frame {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []frame
	for _, f := range c.frames {
		if f.action == action {
			out = append(out, f)
		}
	}
	return out
}

func (c *csms) all() []frame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]frame(nil), c.frames...)
}

// waitN waits until at least n frames of the action arrived and returns them.
func (c *csms) waitN(action string, n int) []frame {
	c.t.Helper()
	c.wait(fmt.Sprintf("%d x %s", n, action), func() bool {
		cnt := 0
		for _, f := range c.frames {
			if f.action == action {
				cnt++
			}
		}
		return cnt >= n
	})
	return c.of(action)
}

// statuses is the sequence of "connector:status[:errorCode]" the simulator reported.
func (c *csms) statuses() []string {
	var out []string
	for _, f := range c.of("StatusNotification") {
		s := fmt.Sprintf("%d:%s", f.num("connectorId"), f.str("status"))
		if code := f.str("errorCode"); code != "NoError" {
			s += ":" + code
		}
		out = append(out, s)
	}
	return out
}

// waitStatuses waits until the status sequence has at least n entries.
func (c *csms) waitStatuses(n int) []string {
	c.t.Helper()
	c.waitN("StatusNotification", n)
	return c.statuses()
}

func (c *csms) upgradeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.upgrades
}

// closeCode waits until connection n (1-based) ended and returns the WebSocket
// close code the read loop saw: 1000 for a clean close, 1006 (abnormal
// closure, what the library reports) when the socket just went away without
// a close frame.
func (c *csms) closeCode(n int) int {
	c.t.Helper()
	code := -1
	c.wait(fmt.Sprintf("connection %d to end", n), func() bool {
		if n > len(c.conns) || !c.conns[n-1].ended {
			return false
		}
		var ce *websocket.CloseError
		if errors.As(c.conns[n-1].readErr, &ce) {
			code = ce.Code
		}
		return true
	})
	return code
}

// lastTx is the transaction id the CSMS handed out last.
func (c *csms) lastTx() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nextTx
}
