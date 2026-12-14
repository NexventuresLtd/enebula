package sessions_test

import (
	"net/http"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAuthorize_ConcurrentSameKey_OneSession(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	tok := e.connectorToken(s.conn[1])
	key := uuid.NewString()
	var wg sync.WaitGroup
	results := make([]resp, 8)
	for i := range results {
		wg.Go(func() { results[i] = e.startKey(c, key, s.conn[1], tok, "1234") })
	}
	wg.Wait()
	e.settle()
	ids := map[uuid.UUID]bool{}
	for _, r := range results {
		if r.status == http.StatusCreated {
			ids[r.id()] = true
		}
	}
	assert.Len(t, ids, 1, "every success is the same session")
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM charging_sessions`))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_holds`))
	assert.Len(t, e.cmd.startCalls(), 1)
}

// TestAuthorize_ConcurrentSameConnector_ExactlyOne: 20 customers tap Start on
// one connector at once: exactly one session; the others are refused and keep
// their money.
func TestAuthorize_ConcurrentSameConnector_ExactlyOne(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	tok := e.connectorToken(s.conn[1])
	cs := make([]customer, 20)
	for i := range cs {
		cs[i] = e.customer(5000)
	}
	results := make([]resp, len(cs))
	var wg sync.WaitGroup
	for i := range cs {
		wg.Go(func() { results[i] = e.start(cs[i], s.conn[1], tok, "1234") })
	}
	wg.Wait()
	e.settle()
	won := 0
	for i, r := range results {
		switch r.status {
		case http.StatusCreated:
			won++
		default:
			assert.Equal(t, http.StatusConflict, r.status, "%s", r.raw)
			assert.Equal(t, "connector_busy", r.code())
			assert.Equal(t, int64(5000), e.available(cs[i]))
		}
	}
	assert.Equal(t, 1, won)
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM charging_sessions`))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM wallet_holds`))
	assert.Len(t, e.cmd.startCalls(), 1)
}

// TestAuthorize_OneWalletTwoConnectors_CannotOverspend: the first session
// holds the whole available balance, so a second at the same time is refused.
func TestAuthorize_OneWalletTwoConnectors_CannotOverspend(t *testing.T) {
	e := newEnv(t)
	s := e.site()
	c := e.customer(5000)
	t1, t2 := e.connectorToken(s.conn[1]), e.connectorToken(s.conn[2])
	var wg sync.WaitGroup
	var r1, r2 resp
	wg.Go(func() { r1 = e.start(c, s.conn[1], t1, "1234") })
	wg.Go(func() { r2 = e.start(c, s.conn[2], t2, "1234") })
	wg.Wait()
	e.settle()
	codes := []int{r1.status, r2.status}
	assert.ElementsMatch(t, []int{http.StatusCreated, http.StatusPaymentRequired}, codes, "%s / %s", r1.raw, r2.raw)
	var held int64
	require.NoError(t, e.pool.QueryRow(e.ctx, `SELECT coalesce(sum(amount),0) FROM wallet_holds WHERE wallet_id = $1`,
		c.walletID).Scan(&held))
	assert.Equal(t, int64(5000), held)
	assert.Zero(t, e.available(c))
}
