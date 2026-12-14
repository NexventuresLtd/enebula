// Package money computes charging costs. Money is int64 whole RWF and energy is
// int64 Wh; there are no floats anywhere in the calculation.
package money

import (
	"errors"
	"math"
	"math/bits"
)

// ErrCostOverflow is the panic value when a cost does not fit in int64. With
// real inputs (a session's Wh and a price per kWh) this cannot happen; it would
// mean corrupt data, so the caller is stopped loudly instead of billed wrongly.
var ErrCostOverflow = errors.New("money: cost overflows int64")

const whPerKWh = 1000

// CostFloorRWF is floor(energyWh × pricePerKWh / 1000): the per-tick charge,
// which never bills a fraction of a franc the customer has not used.
//
// energyWh <= 0 or pricePerKWh <= 0 cost 0: negative energy (a meter reset) or
// a negative price never credits the customer here. The product is computed
// in 128 bits, so any inputs whose cost fits in int64 are exact; a cost that
// does not fit panics with ErrCostOverflow.
func CostFloorRWF(energyWh, pricePerKWh int64) int64 {
	q, _ := cost(energyWh, pricePerKWh)
	return q
}

// CostRoundRWF is energyWh × pricePerKWh / 1000 rounded half up: the final
// settlement of a session. Same input rules as CostFloorRWF.
func CostRoundRWF(energyWh, pricePerKWh int64) int64 {
	q, r := cost(energyWh, pricePerKWh)
	if r*2 >= whPerKWh {
		if q == math.MaxInt64 {
			panic(ErrCostOverflow)
		}
		q++
	}
	return q
}

// cost returns the quotient and remainder of energyWh × pricePerKWh / 1000.
func cost(energyWh, pricePerKWh int64) (q, r int64) {
	if energyWh <= 0 || pricePerKWh <= 0 {
		return 0, 0
	}
	hi, lo := bits.Mul64(uint64(energyWh), uint64(pricePerKWh))
	if hi >= whPerKWh { // bits.Div64 would panic: the quotient needs more than 64 bits
		panic(ErrCostOverflow)
	}
	uq, ur := bits.Div64(hi, lo, whPerKWh)
	if uq > math.MaxInt64 {
		panic(ErrCostOverflow)
	}
	return int64(uq), int64(ur)
}
