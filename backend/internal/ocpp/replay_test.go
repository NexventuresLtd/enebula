package ocpp

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// markUsed marks the authorization of tag as used (as the session side does
// at first use).
func (h *harness) markUsed(tag string) {
	h.t.Helper()
	_, err := h.pool.Exec(h.ctx, `UPDATE charging_authorizations SET used_at = $2 WHERE id_tag = $1`, tag, t0)
	require.NoError(h.t, err)
}

// TestStartTransaction_ReplayAfterTagUsedIsAccepted (R106(B)): a duplicate
// StartTransaction is answered with the same transaction id whatever the
// tag's state now (used or expired): Invalid would make the charger stop a
// legitimate session.
func TestStartTransaction_ReplayAfterTagUsedIsAccepted(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	first := startTx(t, c, 1, tagA, 1000, t0)
	require.Equal(t, types.AuthorizationStatusAccepted, first.IdTagInfo.Status)

	h.markUsed(tagA)
	again := startTx(t, c, 1, tagA, 1000, t0)
	assert.Equal(t, types.AuthorizationStatusAccepted, again.IdTagInfo.Status, "used tag, but a replay")
	assert.Equal(t, first.TransactionId, again.TransactionId)

	h.clk.Advance(10 * time.Minute) // and expired too
	again = startTx(t, c, 1, tagA, 1000, t0)
	assert.Equal(t, types.AuthorizationStatusAccepted, again.IdTagInfo.Status)
	assert.Equal(t, first.TransactionId, again.TransactionId)

	assert.Len(t, h.sink.of("started"), 1, "the sink hears it once")
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM ocpp_transactions`))
}

// TestStartTransaction_UsedTagRefusedForANewTransaction (R106(B)).
func TestStartTransaction_UsedTagRefusedForANewTransaction(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	h.markUsed(tagA)

	conf := startTx(t, c, 1, tagA, 1000, t0)
	assert.Equal(t, types.AuthorizationStatusInvalid, conf.IdTagInfo.Status)
	assert.Positive(t, conf.TransactionId)
	assert.Zero(t, h.count(`SELECT count(*) FROM ocpp_transactions`))
	assert.Empty(t, h.sink.of("started"))

	auth, err := c.cp.Authorize(tagA)
	require.NoError(t, err)
	assert.Equal(t, types.AuthorizationStatusInvalid, auth.IdTagInfo.Status, "Authorize with a used tag")
}

// TestStartTransaction_DuplicatesRacingTheSinkMarkingUsed (R106(B)): the
// sink marks the tag used right after the first start commits; concurrent
// duplicates still all get the same id, Accepted, one row, one sink call.
func TestStartTransaction_DuplicatesRacingTheSinkMarkingUsed(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	h.sink.mu.Lock()
	h.sink.onEnter = func(kind string, _ uuid.UUID) {
		if kind == "started" {
			h.markUsed(tagA)
		}
	}
	h.sink.mu.Unlock()
	key := h.g.reg.current(f.id).key
	v := h.g.v.(*v16)

	const n = 8
	statuses := make([]types.AuthorizationStatus, n)
	ids := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			conf, err := v.OnStartTransaction(key, core.NewStartTransactionRequest(1, tagA, 100, dt(t0)))
			if assert.NoError(t, err) {
				statuses[i], ids[i] = conf.IdTagInfo.Status, conf.TransactionId
			}
		})
	}
	wg.Wait()
	for i := range n {
		assert.Equal(t, types.AuthorizationStatusAccepted, statuses[i], "duplicate %d", i)
		assert.Equal(t, ids[0], ids[i])
	}
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM ocpp_transactions`))
	assert.Len(t, h.sink.of("started"), 1)
}

// TestStartTransaction_DuplicateOverlappingTheOriginal (R106(B)): a
// duplicate that looked for its original before the original committed, and
// is authorized after the sink marked the tag used, still gets the
// original's id, Accepted (the second lookup), with one row and one sink call.
func TestStartTransaction_DuplicateOverlappingTheOriginal(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	h.sink.mu.Lock()
	h.sink.onEnter = func(kind string, _ uuid.UUID) {
		if kind == "started" {
			h.markUsed(tagA) // the session side marks the tag used at first use
		}
	}
	h.sink.mu.Unlock()
	key := h.g.reg.current(f.id).key
	v := h.g.v.(*v16)
	req := func() *core.StartTransactionRequest { return core.NewStartTransactionRequest(1, tagA, 100, dt(t0)) }

	var paused atomic.Bool
	var original *core.StartTransactionConfirmation
	testHookBeforeStartAuth.Store(ptr(func() {
		if paused.CompareAndSwap(false, true) { // only the duplicate pauses here
			var err error
			original, err = v.OnStartTransaction(key, req()) // the original runs to the end
			assert.NoError(t, err)
		}
	}))
	t.Cleanup(func() { testHookBeforeStartAuth.Store(nil) })

	type answer struct {
		conf *core.StartTransactionConfirmation
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		conf, err := v.OnStartTransaction(key, req())
		got <- answer{conf, err}
	}()
	a := waitFor(t, got, "the duplicate StartTransaction")
	require.NoError(t, a.err)
	dup := a.conf
	require.NotNil(t, original)
	assert.Equal(t, types.AuthorizationStatusAccepted, original.IdTagInfo.Status)
	assert.Equal(t, types.AuthorizationStatusAccepted, dup.IdTagInfo.Status, "a duplicate, not a used tag")
	assert.Equal(t, original.TransactionId, dup.TransactionId)
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM ocpp_transactions`))
	assert.Len(t, h.sink.of("started"), 1)
}

// TestStartTransaction_DuplicateOverlappingAfterTagCheck (Task 12b): a
// duplicate whose tag check passed (tag not yet marked used) and whose
// original then commits before the busy-connector query must still be
// answered Accepted with the original's id, not ConcurrentTx.
func TestStartTransaction_DuplicateOverlappingAfterTagCheck(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	h.authorize(f, 1, tagA, t0.Add(2*time.Minute))
	key := h.g.reg.current(f.id).key
	v := h.g.v.(*v16)
	req := func() *core.StartTransactionRequest { return core.NewStartTransactionRequest(1, tagA, 100, dt(t0)) }

	var paused atomic.Bool
	var original *core.StartTransactionConfirmation
	testHookBeforeStartBusy.Store(ptr(func() {
		if paused.CompareAndSwap(false, true) { // the tag is not marked used: the sink never does here
			var err error
			original, err = v.OnStartTransaction(key, req())
			assert.NoError(t, err)
		}
	}))
	t.Cleanup(func() { testHookBeforeStartBusy.Store(nil) })

	type answer struct {
		conf *core.StartTransactionConfirmation
		err  error
	}
	got := make(chan answer, 1)
	go func() {
		conf, err := v.OnStartTransaction(key, req())
		got <- answer{conf, err}
	}()
	a := waitFor(t, got, "the duplicate StartTransaction")
	require.NoError(t, a.err)
	require.NotNil(t, original)
	assert.Equal(t, types.AuthorizationStatusAccepted, original.IdTagInfo.Status)
	assert.Equal(t, types.AuthorizationStatusAccepted, a.conf.IdTagInfo.Status, "a duplicate is not a busy connector")
	assert.Equal(t, original.TransactionId, a.conf.TransactionId)
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM ocpp_transactions`))
	assert.Len(t, h.sink.of("started"), 1)
}
