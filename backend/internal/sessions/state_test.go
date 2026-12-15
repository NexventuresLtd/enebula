package sessions_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/sessions"
)

// TestTransitionTable checks all 12×12 pairs against the table in the plan,
// written out here independently of the implementation.
func TestTransitionTable(t *testing.T) {
	want := map[sessions.State][]sessions.State{
		sessions.StateCreated:               {sessions.StatePaymentPending, sessions.StateAuthorized, sessions.StateFailed},
		sessions.StatePaymentPending:        {sessions.StateAuthorized, sessions.StateFailed},
		sessions.StateAuthorized:            {sessions.StateStartRequested, sessions.StateFailed},
		sessions.StateStartRequested:        {sessions.StateStarting, sessions.StateFailed},
		sessions.StateStarting:              {sessions.StateCharging, sessions.StateFailed},
		sessions.StateCharging:              {sessions.StateStopRequested, sessions.StateInterrupted, sessions.StateCompleted},
		sessions.StateStopRequested:         {sessions.StateStopping, sessions.StateCharging, sessions.StateCompleted, sessions.StateInterrupted},
		sessions.StateStopping:              {sessions.StateCompleted, sessions.StateInterrupted},
		sessions.StateInterrupted:           {sessions.StateCharging, sessions.StateReconciliationPending, sessions.StateCompleted},
		sessions.StateReconciliationPending: {sessions.StateCompleted, sessions.StateFailed},
		sessions.StateCompleted:             nil,
		sessions.StateFailed:                nil,
	}
	all := sessions.AllStates()
	require.Len(t, all, 12)
	allowed := 0
	for _, from := range all {
		_, listed := want[from]
		require.True(t, listed, "state %s is in the table", from)
		for _, to := range all {
			exp := false
			for _, ok := range want[from] {
				if ok == to {
					exp = true
				}
			}
			if exp {
				allowed++
			}
			assert.Equal(t, exp, sessions.CanTransition(from, to), "%s -> %s", from, to)
		}
	}
	assert.Equal(t, 25, allowed)
	assert.False(t, sessions.CanTransition("bogus", sessions.StateFailed))
	assert.False(t, sessions.CanTransition(sessions.StateCreated, "bogus"))
	assert.True(t, sessions.StateCompleted.Terminal())
	assert.True(t, sessions.StateFailed.Terminal())
	assert.False(t, sessions.StateInterrupted.Terminal())
}
