package ocpp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
)

// Event storage limits.
const (
	maxEventPayload = 16 << 10 // bytes of redacted JSON kept in charger_events.payload
	maxActionLen    = 64
	maxMessageIDLen = 36 // the OCPP-J limit
	eventQueueLen   = 4096
	eventEnqueueMax = time.Second // how long a full queue may block a producer before the row is dropped
	eventWriteMax   = 5 * time.Second
)

// eventRow is one charger_events row. chargerID is nil only for rows that
// must not name a charger (never used with an unknown identity string).
type eventRow struct {
	chargerID   *uuid.UUID
	identity    string
	direction   string // in | out
	action      string
	messageType *int16 // 2 CALL, 3 CALLRESULT, 4 CALLERROR; nil for gateway events
	messageID   *string
	payload     []byte // JSON
	errorCode   *string
	simulated   bool
}

// eventWriter stores rows (and last_seen touches) in order on one goroutine,
// so a slow database never holds up a charger's read loop or the command
// dispatcher for long.
type eventWriter struct {
	pool  *pgxpool.Pool
	log   zerolog.Logger
	touch func(ctx context.Context, chargerID uuid.UUID, at time.Time)

	ch     chan any
	mu     sync.RWMutex // guards closed against sends after close
	closed bool
	done   chan struct{}
}

type touchOp struct {
	chargerID uuid.UUID
	at        time.Time
}

type flushOp chan struct{}

func newEventWriter(pool *pgxpool.Pool, log zerolog.Logger, touch func(context.Context, uuid.UUID, time.Time)) *eventWriter {
	w := &eventWriter{pool: pool, log: log, touch: touch, ch: make(chan any, eventQueueLen), done: make(chan struct{})}
	go w.run()
	return w
}

func (w *eventWriter) run() {
	defer close(w.done)
	for op := range w.ch {
		switch op := op.(type) {
		case eventRow:
			w.insert(op)
		case touchOp:
			ctx, cancel := context.WithTimeout(context.Background(), eventWriteMax)
			w.touch(ctx, op.chargerID, op.at)
			cancel()
		case flushOp:
			close(op)
		}
	}
}

func (w *eventWriter) insert(e eventRow) {
	ctx, cancel := context.WithTimeout(context.Background(), eventWriteMax)
	defer cancel()
	if len(e.payload) == 0 {
		e.payload = []byte(`{}`)
	}
	_, err := w.pool.Exec(ctx, `INSERT INTO charger_events
		(charger_id, charger_identity, direction, action, message_type, message_id, payload, error_code, simulated)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)`,
		e.chargerID, e.identity, e.direction, e.action, e.messageType, e.messageID, string(e.payload), e.errorCode, e.simulated)
	if err != nil {
		w.log.Error().Err(err).Str("action", e.action).Msg("ocpp: could not store a charger event")
	}
}

// send queues op; a full queue blocks up to eventEnqueueMax, then the op is
// dropped with an error log (the charger is never held up indefinitely).
func (w *eventWriter) send(op any) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		return
	}
	select {
	case w.ch <- op:
		return
	default:
	}
	t := time.NewTimer(eventEnqueueMax)
	defer t.Stop()
	select {
	case w.ch <- op:
	case <-t.C:
		w.log.Error().Msg("ocpp: charger event queue is full; an event was dropped")
	}
}

func (w *eventWriter) add(e eventRow) { w.send(e) }

func (w *eventWriter) addTouch(id uuid.UUID, at time.Time) { w.send(touchOp{chargerID: id, at: at}) }

// flush waits until everything queued before it is written.
func (w *eventWriter) flush() {
	f := make(flushOp)
	w.send(f)
	w.mu.RLock()
	closed := w.closed
	w.mu.RUnlock()
	if closed {
		return
	}
	<-f
}

// close stops accepting rows and waits for the queue to drain.
func (w *eventWriter) close() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		close(w.ch)
	}
	w.mu.Unlock()
	<-w.done
}

// frame is the envelope of an OCPP-J message, decoded only as far as the
// event log needs.
type frame struct {
	ok        bool
	typ       int16
	id        string
	action    string          // CALL only
	payload   json.RawMessage // CALL/CALLRESULT payload
	errorCode string          // CALLERROR
	errorDesc string
}

func parseFrame(data []byte) frame {
	var arr []json.RawMessage
	if err := json.Unmarshal(data, &arr); err != nil || len(arr) < 3 {
		return frame{}
	}
	var f frame
	var typ float64
	if json.Unmarshal(arr[0], &typ) != nil || json.Unmarshal(arr[1], &f.id) != nil {
		return frame{}
	}
	f.typ = int16(typ)
	switch {
	case f.typ == 2 && len(arr) == 4:
		if json.Unmarshal(arr[2], &f.action) != nil {
			return frame{}
		}
		f.payload = arr[3]
	case f.typ == 3:
		f.payload = arr[2]
	case f.typ == 4 && len(arr) >= 4:
		_ = json.Unmarshal(arr[2], &f.errorCode)
		_ = json.Unmarshal(arr[3], &f.errorDesc)
	default:
		return frame{}
	}
	f.ok = true
	return f
}

// eventFromFrame builds the charger_events row for a frame on c. Responses
// are labelled with the action of the call they answer.
func eventFromFrame(c *conn, direction string, data []byte) eventRow {
	id := c.chargerID
	e := eventRow{chargerID: &id, identity: c.identity, direction: direction, simulated: c.simulated}
	f := parseFrame(data)
	if !f.ok {
		e.action = "malformed"
		e.payload = mustJSON(map[string]any{"bytes": len(data)})
		return e
	}
	inbound := direction == "in"
	typ, msgID := f.typ, cleanText(f.id, maxMessageIDLen)
	e.messageType, e.messageID = &typ, &msgID
	switch f.typ {
	case 2:
		e.action = cleanAction(f.action)
		c.rememberCall(inbound, f.id, e.action)
		e.payload = redactPayload(f.payload)
	case 3:
		e.action = c.answeredCall(inbound, f.id)
		e.payload = redactPayload(f.payload)
	case 4:
		e.action = c.answeredCall(inbound, f.id)
		code := cleanText(f.errorCode, maxActionLen)
		e.errorCode = &code
		e.payload = mustJSON(map[string]any{"errorDescription": cleanText(f.errorDesc, 255)})
	}
	return e
}

// cleanAction keeps an action name only if it looks like one.
func cleanAction(s string) string {
	if s == "" || len(s) > maxActionLen {
		return "invalid"
	}
	for _, r := range s {
		if !(r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_')) {
			return "invalid"
		}
	}
	return s
}

// cleanText makes a charger-supplied string safe to store or log: valid
// UTF-8, no control characters (no NUL, which PostgreSQL text refuses),
// at most max runes.
func cleanText(s string, max int) string {
	s = strings.ToValidUTF8(s, "")
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.IsControl(r) {
			continue
		}
		if n == max {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// redactedKeys hold authorization identifiers: never stored as sent.
var redactedKeys = map[string]bool{"idTag": true, "parentIdTag": true}

// redactPayload returns the payload as JSON with id tags replaced by a short
// one-way digest (enough to correlate events, useless as a credential),
// strings cleaned (no NUL), and anything larger than maxEventPayload replaced
// by a marker with its size.
func redactPayload(raw json.RawMessage) []byte {
	if len(raw) == 0 {
		return []byte(`{}`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return mustJSON(map[string]any{"_unparsable": true, "_bytes": len(raw)})
	}
	v = redactValue(v, "")
	out := mustJSON(v)
	if len(out) > maxEventPayload {
		return mustJSON(map[string]any{"_truncated": true, "_bytes": len(raw)})
	}
	return out
}

func redactValue(v any, key string) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[cleanText(k, 128)] = redactValue(val, k)
		}
		return out
	case []any:
		for i := range t {
			t[i] = redactValue(t[i], "")
		}
		return t
	case string:
		if redactedKeys[key] {
			return tagDigest(t)
		}
		return cleanText(t, maxEventPayload)
	default:
		return v
	}
}

// tagDigest is a short one-way label for an id tag.
func tagDigest(tag string) string {
	sum := sha256.Sum256([]byte("enebula-ocpp-idtag:" + tag))
	return "sha256:" + hex.EncodeToString(sum[:6])
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{}`)
	}
	return b
}
