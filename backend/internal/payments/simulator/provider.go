// Package simulator is a development-only payments.Provider: every top-up
// stays pending for a configured delay (SIMULATOR_PAYMENT_DELAY) after it was
// collected and then succeeds, so the full flow can be tried without a real
// gateway. It sends no webhook: completion is picked up by GET /payments/:id
// (polled at PollInterval) and by the reconciler. State is in memory.
//
// It never runs in production: config.ProductionProblems refuses
// PAYMENT_DEFAULT=simulator and cmd/api refuses to build it there.
package simulator

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/payments"
)

// Name is the provider name (payments.provider).
const Name = "simulator"

// pollInterval lets the customer's screen see completion quickly.
const pollInterval = time.Second

const refPrefix = "sim-"

type entry struct {
	at   time.Time
	fail bool
}

// Provider is the simulator. It is safe for concurrent use.
type Provider struct {
	clk   clock.Clock
	delay time.Duration

	mu       sync.Mutex
	payments map[string]entry // by our reference
	failNext bool
}

// New returns a simulator whose payments succeed delay after Collect.
func New(clk clock.Clock, delay time.Duration) *Provider {
	if clk == nil {
		clk = clock.Real
	}
	return &Provider{clk: clk, delay: delay, payments: map[string]entry{}}
}

// Name is "simulator".
func (p *Provider) Name() string { return Name }

// PollInterval is shorter than real providers' (payments.PollIntervaler).
func (p *Provider) PollInterval() time.Duration { return pollInterval }

// FailNext makes the next collected payment end failed (simulated_failure).
func (p *Provider) FailNext() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failNext = true
}

// Collect starts (or, for a known reference, re-reads) a simulated payment.
// Its provider reference is "sim-" + reference.
func (p *Provider) Collect(_ context.Context, r payments.CollectRequest) (payments.CollectResult, error) {
	if r.AmountRWF <= 0 || r.Reference == "" {
		return payments.CollectResult{}, &payments.ProviderError{Code: "invalid_request", Err: errors.New("simulator: amount and reference are required")}
	}
	p.mu.Lock()
	e, ok := p.payments[r.Reference]
	if !ok {
		e = entry{at: p.clk.Now(), fail: p.failNext}
		p.failNext = false
		p.payments[r.Reference] = e
	}
	p.mu.Unlock()
	st, fc := p.state(e)
	return payments.CollectResult{ProviderRef: refPrefix + r.Reference, Status: st, FailureCode: fc}, nil
}

// Status is pending until delay has passed since Collect, then successful (or
// failed after FailNext). A reference the simulator does not know (a process
// restart) starts its delay now.
func (p *Provider) Status(_ context.Context, providerRef, reference string) (payments.StatusResult, error) {
	ref := strings.TrimPrefix(providerRef, refPrefix)
	if reference != "" && ref != reference {
		return payments.StatusResult{}, &payments.ProviderError{Code: "reference_mismatch", Ambiguous: true,
			Err: errors.New("simulator: provider reference belongs to another payment")}
	}
	p.mu.Lock()
	e, ok := p.payments[ref]
	if !ok {
		e = entry{at: p.clk.Now()}
		p.payments[ref] = e
	}
	p.mu.Unlock()
	st, fc := p.state(e)
	return payments.StatusResult{Status: st, FailureCode: fc}, nil
}

func (p *Provider) state(e entry) (payments.Status, string) {
	switch {
	case p.clk.Now().Sub(e.at) < p.delay:
		return payments.StatusPending, ""
	case e.fail:
		return payments.StatusFailed, "simulated_failure"
	}
	return payments.StatusSuccessful, ""
}
