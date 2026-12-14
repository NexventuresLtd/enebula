package ocpp

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// outcomes lists the stored outcomes of one command action, oldest first.
func (h *harness) outcomes(chargerID uuid.UUID, action string) []string {
	h.t.Helper()
	h.flush()
	rows, err := h.pool.Query(h.ctx, `SELECT payload->>'outcome' FROM charger_events WHERE charger_id = $1
		AND direction = 'out' AND action = $2 AND message_type IS NULL ORDER BY id`, chargerID, action)
	require.NoError(h.t, err)
	var out []string
	for rows.Next() {
		var s string
		require.NoError(h.t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(h.t, rows.Err())
	return out
}

func TestRemoteStart_Accepted_Rejected_Timeout(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)

	require.NoError(t, h.g.RemoteStart(h.ctx, f.id, 1, tagA))

	c.fake.set("RemoteStartTransaction", "Rejected", 0)
	err := h.g.RemoteStart(h.ctx, f.id, 1, tagA)
	require.ErrorIs(t, err, ErrRejected)
	assert.Contains(t, err.Error(), "Rejected")

	c.fake.set("RemoteStartTransaction", "Accepted", 3*time.Second) // longer than the 1.5 s timeout
	begin := time.Now()
	err = h.g.RemoteStart(h.ctx, f.id, 1, tagA)
	require.ErrorIs(t, err, ErrTimeout)
	assert.Less(t, time.Since(begin), 2500*time.Millisecond, "never waits past the timeout")

	assert.Equal(t, []string{"accepted", "rejected", "timeout"}, h.outcomes(f.id, "RemoteStartTransaction"))
	h.flush()
	assert.Equal(t, 3, h.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND direction = 'out'
		AND action = 'RemoteStartTransaction' AND message_type = 2 AND simulated`, f.id), "each command frame is stored")
	assert.NotContains(t, h.logs.String(), tagA, "id tags are not logged")
}

func TestCommands_OtherKinds(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)

	require.NoError(t, h.g.RemoteStop(h.ctx, f.id, 42))
	require.NoError(t, h.g.ChangeAvailability(h.ctx, f.id, 0, false))
	require.NoError(t, h.g.Reset(h.ctx, f.id, true))

	c.fake.set("ChangeAvailability", "Scheduled", 0)
	err := h.g.ChangeAvailability(h.ctx, f.id, 1, true)
	require.ErrorIs(t, err, ErrRejected, "Scheduled is not Accepted")
	assert.Contains(t, err.Error(), "Scheduled")
	c.fake.set("Reset", "Rejected", 0)
	require.ErrorIs(t, h.g.Reset(h.ctx, f.id, false), ErrRejected)
	c.fake.set("RemoteStopTransaction", "Rejected", 0)
	require.ErrorIs(t, h.g.RemoteStop(h.ctx, f.id, 42), ErrRejected)

	require.Error(t, h.g.RemoteStart(h.ctx, f.id, 0, tagA), "connector 0 is not a start target")
	require.Error(t, h.g.RemoteStart(h.ctx, f.id, 1, ""))
	require.Error(t, h.g.ChangeAvailability(h.ctx, f.id, -1, true))
}

func TestRemoteStart_ChargerOffline(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	begin := time.Now()
	err := h.g.RemoteStart(h.ctx, f.id, 1, tagA)
	require.ErrorIs(t, err, ErrOffline)
	assert.Less(t, time.Since(begin), 500*time.Millisecond, "immediately")
	assert.Equal(t, []string{"offline"}, h.outcomes(f.id, "RemoteStartTransaction"))
	require.ErrorIs(t, h.g.Reset(h.ctx, uuid.New(), false), ErrOffline, "an unknown charger is offline")
	h.flush()
	assert.Equal(t, 1, h.count(`SELECT count(*) FROM charger_events`), "nothing stored for an id that is no charger")
}

func TestCommand_ConnectionDropsWhileWaiting(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	arrived := make(chan struct{}, 1)
	c.fake.mu.Lock()
	c.fake.onCall = func(string) { arrived <- struct{}{} }
	c.fake.mu.Unlock()
	c.fake.set("RemoteStartTransaction", "Accepted", 5*time.Second)

	go func() {
		<-arrived
		c.stop() // the charger goes away instead of answering
	}()
	begin := time.Now()
	err := h.g.RemoteStart(h.ctx, f.id, 1, tagA)
	require.ErrorIs(t, err, ErrOffline)
	assert.Less(t, time.Since(begin), 1400*time.Millisecond, "failed at once, not at the timeout")
}

func TestCommand_CallerContextEnds(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	c.fake.set("Reset", "Accepted", 3*time.Second)
	ctx, cancel := context.WithTimeout(h.ctx, 200*time.Millisecond)
	defer cancel()
	err := h.g.Reset(ctx, f.id, false)
	require.ErrorIs(t, err, ErrTimeout)
	assert.True(t, errors.Is(err, ErrTimeout))
}

func TestCommands_SerialisedPerCharger(t *testing.T) {
	h := newHarness(t).start()
	f := h.charger(chargerOpt{simulated: true})
	c := h.connect(f)
	h.boot(c)
	c.fake.set("RemoteStopTransaction", "Accepted", 200*time.Millisecond)

	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range 3 {
		wg.Go(func() { errs[i] = h.g.RemoteStop(h.ctx, f.id, 100+i) })
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, int32(1), c.fake.maxSeen.Load(), "the charger never had two commands at once")
	c.fake.mu.Lock()
	assert.Len(t, c.fake.received, 3)
	c.fake.mu.Unlock()
}
