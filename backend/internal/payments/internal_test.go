package payments

import (
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
)

var allStatuses = []Status{StatusPending, StatusSuccessful, StatusFailed, StatusCancelled, StatusExpired, StatusReversed, StatusRefunded}

// TestMayMove_EveryPair is the full monotonicity table (inside the
// late-approval window; the window itself is tested end to end).
func TestMayMove_EveryPair(t *testing.T) {
	allowed := map[Status][]Status{
		StatusPending:    {StatusSuccessful, StatusFailed, StatusCancelled, StatusExpired, StatusReversed, StatusRefunded},
		StatusSuccessful: {StatusRefunded, StatusReversed},
		StatusFailed:     {StatusSuccessful},
		StatusCancelled:  {StatusSuccessful},
		StatusExpired:    {StatusSuccessful},
		StatusReversed:   {},
		StatusRefunded:   {},
	}
	for _, from := range allStatuses {
		for _, to := range allStatuses {
			want := false
			for _, ok := range allowed[from] {
				if ok == to {
					want = true
				}
			}
			assert.Equal(t, want, mayMove(from, to, true), "%s -> %s", from, to)
			if from != StatusPending && to == StatusSuccessful {
				assert.False(t, mayMove(from, to, false), "%s -> successful outside the window", from)
			}
			if to == StatusPending {
				assert.False(t, mayMove(from, to, true), "nothing moves back to pending")
			}
		}
	}
}

func TestMapNexPayStatus(t *testing.T) {
	p := &NexPayProvider{log: zerolog.Nop()}
	for raw, want := range map[string]Status{
		"SUCCESSFUL": StatusSuccessful, "FAILED": StatusFailed, "CANCELLED": StatusCancelled,
		"EXPIRED": StatusExpired, "REFUNDED": StatusRefunded, "REVERSED": StatusReversed,
		"PENDING": StatusPending, "CREATED": StatusPending, "PROCESSING": StatusPending,
		"": StatusPending, "SETTLED": StatusPending, "successful": StatusPending, "PAID": StatusPending,
	} {
		assert.Equal(t, want, p.mapStatus(raw), "%q", raw)
	}
}

func TestNewReference_Format(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		ref, err := newReference()
		assert.NoError(t, err)
		assert.Regexp(t, `^EBC-[A-Z2-7]{10}$`, ref)
		seen[ref] = true
	}
	assert.Len(t, seen, 1000)
}
