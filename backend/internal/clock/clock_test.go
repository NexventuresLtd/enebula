package clock_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/enebula/charge/internal/clock"
)

func TestReal_IsUTCAndCurrent(t *testing.T) {
	before := time.Now()
	got := clock.Real.Now()
	after := time.Now()

	assert.Equal(t, time.UTC, got.Location())
	assert.False(t, got.Before(before.Add(-time.Second)))
	assert.False(t, got.After(after.Add(time.Second)))
}

func TestFake_SetAndAdvance(t *testing.T) {
	var c clock.Clock
	f := clock.NewFake(time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC))
	c = f

	assert.Equal(t, time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC), c.Now())

	f.Advance(90 * time.Second)
	assert.Equal(t, time.Date(2026, 12, 14, 8, 1, 30, 0, time.UTC), c.Now())

	f.Set(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	assert.Equal(t, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), c.Now())
}

func TestFake_ZeroValueIsUsableAndSafeForConcurrentUse(t *testing.T) {
	var f clock.Fake
	done := make(chan struct{})
	go func() {
		for i := 0; i < 100; i++ {
			f.Advance(time.Second)
		}
		close(done)
	}()
	for i := 0; i < 100; i++ {
		_ = f.Now()
	}
	<-done
	assert.Equal(t, 100*time.Second, f.Now().Sub(time.Time{}))
}
