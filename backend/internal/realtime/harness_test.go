package realtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/realtime"
	"github.com/enebula/charge/internal/server"
)

// waitFor bounds every wait on the network in these tests; nothing sleeps.
const waitFor = 10 * time.Second

const allowedOrigin = "http://localhost:5173"

// fakeAccess is an in-memory Access.
type fakeAccess struct {
	mu        sync.Mutex
	users     map[uuid.UUID]identity.Principal
	suspended map[uuid.UUID]bool
	failing   bool                                       // Principal answers a database error
	sessions  map[uuid.UUID]map[uuid.UUID]realtime.Grant // session -> user -> grant
	stations  map[uuid.UUID]bool
}

func newFakeAccess() *fakeAccess {
	return &fakeAccess{users: map[uuid.UUID]identity.Principal{}, suspended: map[uuid.UUID]bool{},
		sessions: map[uuid.UUID]map[uuid.UUID]realtime.Grant{}, stations: map[uuid.UUID]bool{}}
}

var (
	errGone      = httpx.NewError(http.StatusUnauthorized, "unauthorized", "Please sign in again.")
	errSuspended = httpx.NewError(http.StatusForbidden, "account_suspended", "This account is suspended.")
)

func (a *fakeAccess) Principal(_ context.Context, id uuid.UUID) (identity.Principal, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.failing {
		return identity.Principal{}, errors.New("database unavailable")
	}
	p, ok := a.users[id]
	switch {
	case !ok:
		return identity.Principal{}, errGone
	case a.suspended[id]:
		return identity.Principal{}, errSuspended
	}
	return p, nil
}

func (a *fakeAccess) Session(_ context.Context, p identity.Principal, id uuid.UUID) (realtime.Grant, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id][p.UserID], nil
}

func (a *fakeAccess) Station(_ context.Context, id uuid.UUID) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stations[id], nil
}

func (a *fakeAccess) set(f func(a *fakeAccess)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f(a)
}

// tickers hands out manual tickers; tick fires every live ticker of a period.
type tickers struct {
	mu   sync.Mutex
	live map[time.Duration]map[chan time.Time]bool
}

func (tk *tickers) factory(d time.Duration) (<-chan time.Time, func()) {
	ch := make(chan time.Time, 1)
	tk.mu.Lock()
	defer tk.mu.Unlock()
	if tk.live == nil {
		tk.live = map[time.Duration]map[chan time.Time]bool{}
	}
	if tk.live[d] == nil {
		tk.live[d] = map[chan time.Time]bool{}
	}
	tk.live[d][ch] = true
	return ch, func() {
		tk.mu.Lock()
		defer tk.mu.Unlock()
		delete(tk.live[d], ch)
	}
}

// tickDone ticks three times: the third send only lands once the first
// tick has been fully handled (one-slot buffers), so the effect of a first
// tick is in place when it returns.
func (tk *tickers) tickDone(t *testing.T, d time.Duration) {
	t.Helper()
	for range 3 {
		tk.tick(t, d)
	}
}

func (tk *tickers) tick(t *testing.T, d time.Duration) {
	t.Helper()
	tk.mu.Lock()
	chans := make([]chan time.Time, 0, len(tk.live[d]))
	for ch := range tk.live[d] {
		chans = append(chans, ch)
	}
	tk.mu.Unlock()
	require.NotEmpty(t, chans, "no ticker of %s is running", d)
	for _, ch := range chans {
		select {
		case ch <- time.Now():
		case <-time.After(waitFor):
			t.Fatal("a connection did not take its tick")
		}
	}
}

type harness struct {
	t       *testing.T
	opts    realtime.Options
	hub     *realtime.Hub
	access  *fakeAccess
	clk     *clock.Fake
	mr      *miniredis.Miniredis
	rdb     *redis.Client
	tickets *realtime.Tickets
	app     *fiber.App
	addr    string
	tk      *tickers

	served   chan uuid.UUID // a connection has fully ended (afterServe)
	stopOnce sync.Once
}

const (
	pingEvery    = 30 * time.Second
	recheckEvery = time.Minute
)

func newHarness(t *testing.T, mutate ...func(*realtime.Options)) *harness {
	t.Helper()
	h := &harness{t: t, access: newFakeAccess(), clk: clock.NewFake(time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)),
		tk: &tickers{}, served: make(chan uuid.UUID, 64)}
	h.opts = realtime.Options{Access: h.access, Clock: h.clk, Log: zerolog.New(io.Discard),
		PingInterval: pingEvery, RecheckEvery: recheckEvery}
	for _, m := range mutate {
		m(&h.opts)
	}
	var err error
	h.hub, err = realtime.NewHub(h.opts)
	require.NoError(t, err)
	realtime.SetTickerFactory(h.hub, h.tk.factory)
	realtime.SetAfterServe(h.hub, func(id uuid.UUID) {
		select {
		case h.served <- id:
		default:
		}
	})
	h.mr = miniredis.RunT(t)
	h.rdb = redis.NewClient(&redis.Options{Addr: h.mr.Addr()})
	h.tickets, err = realtime.NewTickets(h.rdb, 0)
	require.NoError(t, err)
	logger := zerolog.New(io.Discard)
	h.app = server.New(server.Deps{Cfg: config.Config{Env: "development"}, Logger: &logger},
		realtime.Mount(realtime.MountOptions{Hub: h.hub, Tickets: h.tickets, Origins: []string{allowedOrigin},
			Limiter: h.rdb}))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	h.addr = ln.Addr().String()
	go func() { _ = h.app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(h.stop)
	return h
}

// stop closes the hub (every socket), the server and Redis.
func (h *harness) stop() {
	h.stopOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitFor)
		defer cancel()
		require.NoError(h.t, h.hub.Close(ctx))
		require.NoError(h.t, h.app.ShutdownWithContext(ctx))
		_ = h.rdb.Close()
		h.mr.Close()
	})
}

// user registers a principal with Access.
func (h *harness) user(role identity.Role) identity.Principal {
	p := identity.Principal{UserID: uuid.New(), Role: role}
	h.access.set(func(a *fakeAccess) { a.users[p.UserID] = p })
	return p
}

func (h *harness) ticket(p identity.Principal) string {
	h.t.Helper()
	tk, err := h.tickets.Issue(context.Background(), p)
	require.NoError(h.t, err)
	return tk
}

// dialRaw opens /ws with ticket and origin ("" sends none).
func (h *harness) dialRaw(ticket, origin string) (*websocket.Conn, *http.Response, error) {
	hdr := http.Header{}
	if origin != "" {
		hdr.Set("Origin", origin)
	}
	d := websocket.Dialer{HandshakeTimeout: waitFor}
	return d.Dial("ws://"+h.addr+"/api/v1/ws?ticket="+ticket, hdr)
}

// dial opens a socket for p (fresh ticket, allowed origin).
func (h *harness) dial(p identity.Principal) *wsClient {
	h.t.Helper()
	c, res, err := h.dialRaw(h.ticket(p), allowedOrigin)
	if res != nil && res.Body != nil {
		_ = res.Body.Close()
	}
	require.NoError(h.t, err)
	h.t.Cleanup(func() { _ = c.Close() })
	return &wsClient{t: h.t, c: c}
}

// refused dials and returns the HTTP refusal's status and error code.
func (h *harness) refused(ticket, origin string) (int, string) {
	h.t.Helper()
	c, res, err := h.dialRaw(ticket, origin)
	if c != nil {
		_ = c.Close()
	}
	require.Error(h.t, err)
	require.NotNil(h.t, res)
	defer func() { _ = res.Body.Close() }()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	raw, _ := io.ReadAll(res.Body)
	_ = json.Unmarshal(raw, &body)
	if ticket != "" {
		require.NotContains(h.t, string(raw), ticket, "a refusal never echoes the ticket")
	}
	return res.StatusCode, body.Error.Code
}

// waitServed waits until a connection of user has fully ended.
func (h *harness) waitServed(user uuid.UUID) {
	h.t.Helper()
	deadline := time.After(waitFor)
	for {
		select {
		case id := <-h.served:
			if id == user {
				return
			}
		case <-deadline:
			h.t.Fatal("the connection did not end")
		}
	}
}

func (h *harness) publish(topic, typ string, data any) {
	h.t.Helper()
	require.NoError(h.t, h.hub.Publish(context.Background(), topic, typ, data))
}

// frame is a server message as a client sees it.
type frame struct {
	Topic string          `json:"topic"`
	Type  string          `json:"type"`
	Seq   int64           `json:"seq"`
	Data  json.RawMessage `json:"data"`
}

func (f frame) data() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(f.Data, &m)
	return m
}

type wsClient struct {
	t *testing.T
	c *websocket.Conn
}

func (c *wsClient) send(op, topic string) {
	c.t.Helper()
	require.NoError(c.t, c.c.WriteJSON(map[string]string{"op": op, "topic": topic}))
}

// next reads the next frame.
func (c *wsClient) next() frame {
	c.t.Helper()
	require.NoError(c.t, c.c.SetReadDeadline(time.Now().Add(waitFor)))
	kind, raw, err := c.c.ReadMessage()
	require.NoError(c.t, err)
	require.Equal(c.t, websocket.TextMessage, kind)
	var f frame
	require.NoError(c.t, json.Unmarshal(raw, &f), "%s", raw)
	return f
}

// subscribe subscribes and waits for the acknowledgement.
func (c *wsClient) subscribe(topic string) frame {
	c.t.Helper()
	c.send("subscribe", topic)
	f := c.next()
	require.Equal(c.t, "subscribed", f.Type, "%s", f.Data)
	require.Equal(c.t, topic, f.data()["topic"])
	return f
}

// closed reads until the server closes and returns the close code and reason.
func (c *wsClient) closed() (int, string) {
	c.t.Helper()
	require.NoError(c.t, c.c.SetReadDeadline(time.Now().Add(waitFor)))
	for {
		_, _, err := c.c.ReadMessage()
		if err == nil {
			continue
		}
		var ce *websocket.CloseError
		require.ErrorAs(c.t, err, &ce, "expected a close frame, got %v", err)
		return ce.Code, ce.Text
	}
}

func strictlyIncreasing(t *testing.T, seqs []int64) {
	t.Helper()
	for i := 1; i < len(seqs); i++ {
		require.Equal(t, seqs[i-1]+1, seqs[i], "seq %v", seqs)
	}
}
