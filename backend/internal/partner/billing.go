// Package partner is the hotel dashboard API under /api/v1/partner: what
// Enebula owes a hotel per session and per period, its chargers and its
// sessions (docs/partner-api.md).
//
// Every query is limited to the caller's organization by stations.Scope, and
// no response carries the sell price, the session cost, the share rate or the
// tariff snapshot.
package partner

import (
	"math"
	"math/bits"

	"github.com/enebula/charge/internal/money"
)

const (
	whPerKWh = 1000
	bpsOne   = 10000 // 100 %
)

// SessionBilling is what Billing needs of a completed session: its energy,
// what the customer paid, and the terms snapshotted on it. VATBps is the VAT on
// the hotel's electricity (Snapshot.UtilityVAT), not the customer's.
type SessionBilling struct {
	EnergyWh, CostRWF, BuyPerKWh, HostFeePerSession int64
	VATBps, RevenueShareBps                         int32
}

// Billing is what Enebula owes the hotel for one session, in whole RWF:
//
//	utility = kWh x buy x (1 + VAT)   the hotel's electricity, reimbursed
//	share   = cost x revenue share
//	total   = utility + host fee + share
//
// utility and share are each rounded once, half up. Amounts that do not fit in
// int64, or negative inputs, mean corrupt data: it panics with
// money.ErrCostOverflow instead of reporting a wrong amount.
func Billing(s SessionBilling) (utility, hostFee, share, total int64) {
	utility = mulDiv(s.EnergyWh, mulDiv(s.BuyPerKWh, bpsOne+int64(s.VATBps), 1), whPerKWh*bpsOne)
	share = mulDiv(s.CostRWF, int64(s.RevenueShareBps), bpsOne)
	return utility, s.HostFeePerSession, share, add(add(utility, s.HostFeePerSession), share)
}

// mulDiv is a x b / d rounded half up, with a 128-bit product.
func mulDiv(a, b, d int64) int64 {
	if a < 0 || b < 0 {
		panic(money.ErrCostOverflow)
	}
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	lo, carry := bits.Add64(lo, uint64(d)/2, 0)
	hi += carry
	if hi >= uint64(d) {
		panic(money.ErrCostOverflow)
	}
	q, _ := bits.Div64(hi, lo, uint64(d))
	if q > math.MaxInt64 {
		panic(money.ErrCostOverflow)
	}
	return int64(q)
}

// add is a + b for amounts that are never negative.
func add(a, b int64) int64 {
	if a < 0 || b < 0 || a > math.MaxInt64-b {
		panic(money.ErrCostOverflow)
	}
	return a + b
}
