package realtime_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/realtime"
)

func newTickets(t *testing.T) (*realtime.Tickets, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	tk, err := realtime.NewTickets(rdb, 0)
	require.NoError(t, err)
	return tk, mr
}

func TestTickets_SingleUseBoundToUser(t *testing.T) {
	tk, mr := newTickets(t)
	p := identity.Principal{UserID: uuid.New(), Role: identity.RolePartnerStaff, TokenVersion: 3}
	ticket, err := tk.Issue(t.Context(), p)
	require.NoError(t, err)
	assert.Len(t, ticket, 43)

	// Redis holds a hash, under the ebc: prefix, with the 30 s TTL; never the ticket.
	keys := mr.Keys()
	require.Len(t, keys, 1)
	assert.True(t, strings.HasPrefix(keys[0], "ebc:ws:ticket:"))
	assert.NotContains(t, keys[0], ticket)
	v, _ := mr.Get(keys[0])
	assert.NotContains(t, v, ticket)
	assert.Equal(t, realtime.DefaultTicketTTL, mr.TTL(keys[0]))

	got, err := tk.Consume(t.Context(), ticket)
	require.NoError(t, err)
	assert.Equal(t, p.UserID, got.UserID)
	assert.Equal(t, p.Role, got.Role)
	assert.Equal(t, p.TokenVersion, got.TokenVersion)
	_, err = tk.Consume(t.Context(), ticket)
	assert.ErrorIs(t, err, realtime.ErrInvalidTicket)

	_, err = realtime.NewTickets(nil, 0)
	assert.Error(t, err)
}

func TestTickets_ExpiredAndMalformed(t *testing.T) {
	tk, mr := newTickets(t)
	ticket, err := tk.Issue(t.Context(), identity.Principal{UserID: uuid.New(), Role: identity.RoleCustomer})
	require.NoError(t, err)
	mr.FastForward(realtime.DefaultTicketTTL)
	_, err = tk.Consume(t.Context(), ticket)
	assert.ErrorIs(t, err, realtime.ErrInvalidTicket)

	for _, bad := range []string{"", "short", strings.Repeat("a", 42) + "!", strings.Repeat("a", 44)} {
		_, err := tk.Consume(t.Context(), bad)
		assert.ErrorIs(t, err, realtime.ErrInvalidTicket, bad)
	}
	assert.Empty(t, mr.Keys(), "nothing is left behind")
}

// TestTickets_ConcurrentConsumeOnce: of many racing redemptions exactly one wins.
func TestTickets_ConcurrentConsumeOnce(t *testing.T) {
	tk, _ := newTickets(t)
	ticket, err := tk.Issue(t.Context(), identity.Principal{UserID: uuid.New(), Role: identity.RoleCustomer})
	require.NoError(t, err)
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			if _, err := tk.Consume(context.Background(), ticket); err == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, int32(1), wins.Load())
}

func TestRelay_CoalescesAndKeepsOrder(t *testing.T) {
	r := realtime.NewRelay(zerolog.New(io.Discard), 0)
	var (
		mu  sync.Mutex
		ran []string
	)
	job := func(name string) func(context.Context) error {
		return func(context.Context) error {
			mu.Lock()
			ran = append(ran, name)
			mu.Unlock()
			return nil
		}
	}
	// Queued before the worker runs: a, b (twice, the second wins), c.
	r.Notify("a", job("a1"))
	r.Notify("b", job("b1"))
	r.Notify("b", job("b2"))
	r.Notify("c", job("c1"))
	done := make(chan string, 16)
	realtime.SetAfterJob(r, func(key string, _ error) { done <- key })
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); r.Run(ctx) }()
	for range 3 {
		<-done
	}
	cancel()
	<-stopped
	assert.Equal(t, []string{"a1", "b2", "c1"}, ran)
}

func TestRelay_BoundedNonBlockingAndPanicSafe(t *testing.T) {
	r := realtime.NewRelay(zerolog.New(io.Discard), 3)
	for i := range 10000 { // never blocks, even with no worker
		r.Notify(uuid.NewString(), func(context.Context) error { return nil })
		_ = i
	}
	assert.Equal(t, int64(10000-3), r.Dropped())

	r = realtime.NewRelay(zerolog.New(io.Discard), 0)
	results := make(chan error, 4)
	realtime.SetAfterJob(r, func(_ string, err error) { results <- err })
	r.Notify("session:1", func(context.Context) error { panic("job boom") })
	r.Notify("session:2", func(context.Context) error { return errors.New("db down") })
	r.Notify("session:3", func(context.Context) error { return nil })
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); r.Run(ctx) }()
	err := <-results
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "job boom")
	assert.Error(t, <-results)
	assert.NoError(t, <-results, "the relay goes on after a panic")
	cancel()
	<-stopped
	r.Notify("late", func(context.Context) error { t.Error("ran after stop"); return nil })
}

// TestWS_ShutdownClosesEverythingAndLeaksNothing: Close sends 1001 to every
// socket and returns once every connection goroutine has ended; after the
// server, Redis and the hub are down no goroutine is left behind.
func TestWS_ShutdownClosesEverythingAndLeaksNothing(t *testing.T) {
	// fasthttp's idle-worker cleaner sleeps out its interval after the
	// server stopped; it is the server's, not the hub's.
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent(),
		goleak.IgnoreAnyFunction("github.com/valyala/fasthttp.(*workerPool).Start.func2"))
	h := newHarness(t)
	var conns []*wsClient
	for range 3 {
		p := h.user(identity.RoleCustomer)
		c := h.dial(p)
		c.subscribe(realtime.UserTopic(p.UserID))
		conns = append(conns, c)
	}
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitFor)
		defer cancel()
		done <- h.hub.Close(ctx)
	}()
	for _, c := range conns {
		code, reason := c.closed()
		assert.Equal(t, websocket.CloseGoingAway, code)
		assert.Equal(t, "server shutting down", reason)
		_ = c.c.Close()
	}
	require.NoError(t, <-done)
	assert.Equal(t, realtime.Stats{}, h.hub.Stats())

	// No new socket once closed.
	status, code := h.refused(h.ticket(h.user(identity.RoleCustomer)), allowedOrigin)
	assert.Equal(t, 503, status)
	assert.Equal(t, "realtime_busy", code)
	h.stop() // goleak (deferred) then retries until every goroutine has ended
}
