package simulator_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/payments/simulator"
)

func req(ref string) payments.CollectRequest {
	return payments.CollectRequest{Reference: ref, IdempotencyKey: ref, AmountRWF: 5000, Phone: "+250788123456"}
}

func TestSimulator_SucceedsAfterDelay(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC))
	p := simulator.New(clk, 5*time.Second)
	assert.Equal(t, "simulator", p.Name())

	res, err := p.Collect(ctx, req("EBC-SIM1"))
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, res.Status)
	assert.Equal(t, "sim-EBC-SIM1", res.ProviderRef, "deterministic")

	st, err := p.Status(ctx, res.ProviderRef, "EBC-SIM1")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, st.Status)

	clk.Advance(4999 * time.Millisecond)
	st, err = p.Status(ctx, res.ProviderRef, "EBC-SIM1")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusPending, st.Status, "not before the delay")

	clk.Advance(time.Millisecond)
	st, err = p.Status(ctx, res.ProviderRef, "EBC-SIM1")
	require.NoError(t, err)
	assert.Equal(t, payments.StatusSuccessful, st.Status)
	assert.Zero(t, st.AmountRWF, "the requested amount is credited")

	// a re-submission of the same reference does not restart the clock
	again, err := p.Collect(ctx, payments.CollectRequest{Reference: "EBC-SIM1", AmountRWF: 5000, Resubmission: true})
	require.NoError(t, err)
	assert.Equal(t, payments.StatusSuccessful, again.Status)
}

func TestSimulator_PerReference(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC))
	p := simulator.New(clk, 2*time.Second)
	_, err := p.Collect(ctx, req("EBC-A"))
	require.NoError(t, err)
	clk.Advance(time.Second)
	_, err = p.Collect(ctx, req("EBC-B"))
	require.NoError(t, err)
	clk.Advance(time.Second)
	a, _ := p.Status(ctx, "sim-EBC-A", "EBC-A")
	b, _ := p.Status(ctx, "sim-EBC-B", "EBC-B")
	assert.Equal(t, payments.StatusSuccessful, a.Status)
	assert.Equal(t, payments.StatusPending, b.Status)

	_, err = p.Status(ctx, "sim-EBC-A", "EBC-B")
	var pe *payments.ProviderError
	require.ErrorAs(t, err, &pe, "a provider reference of another payment")
	assert.True(t, pe.Ambiguous)
}

func TestSimulator_FailNext(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 14, 8, 0, 0, 0, time.UTC))
	p := simulator.New(clk, time.Second)
	p.FailNext()
	_, err := p.Collect(ctx, req("EBC-F"))
	require.NoError(t, err)
	_, err = p.Collect(ctx, req("EBC-OK"))
	require.NoError(t, err)
	clk.Advance(time.Second)
	f, _ := p.Status(ctx, "sim-EBC-F", "EBC-F")
	ok, _ := p.Status(ctx, "sim-EBC-OK", "EBC-OK")
	assert.Equal(t, payments.StatusFailed, f.Status)
	assert.Equal(t, "simulated_failure", f.FailureCode)
	assert.Equal(t, payments.StatusSuccessful, ok.Status, "only the next one fails")
}

func TestSimulator_PollsFasterThanRealProviders(t *testing.T) {
	p := simulator.New(clock.Real, 5*time.Second)
	assert.Less(t, p.PollInterval(), payments.PollEvery)
	assert.Positive(t, p.PollInterval())
	var _ payments.PollIntervaler = p
}
