package money_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/enebula/charge/internal/money"
)

func TestCost(t *testing.T) {
	cases := []struct {
		name         string
		wh, price    int64
		floor, round int64
	}{
		{"plan example 1234 Wh at 350", 1234, 350, 431, 432}, // 431.9
		{"exact multiple 1 kWh", 1000, 350, 350, 350},
		{"exact multiple 20 kWh", 20000, 350, 7000, 7000},
		{"zero energy", 0, 350, 0, 0},
		{"one Wh", 1, 350, 0, 0},                   // 0.35
		{"two Wh rounds up at half", 2, 250, 0, 1}, // 0.5 -> half up
		{"999 Wh", 999, 350, 349, 350},             // 349.65
		{"just under half", 1, 499, 0, 0},
		{"exactly half", 1, 500, 0, 1},
		{"zero price", 1234, 0, 0, 0},
		{"negative energy rejected as zero", -1234, 350, 0, 0},
		{"negative price rejected as zero", 1234, -350, 0, 0},
		{"both negative rejected as zero", -1, -1, 0, 0},
		// 2^60 / 1000 = 1152921504606846.976: the product needs 61 bits.
		{"large 2^50 Wh at 2^10", 1 << 50, 1 << 10, 1152921504606846, 1152921504606847},
		// The product overflows int64 but the cost fits: needs 128-bit math.
		{"product beyond int64", math.MaxInt64, 1000, math.MaxInt64, math.MaxInt64},
		{"product beyond int64, odd price", math.MaxInt64 / 2, 1999, 9218760350836348418, 9218760350836348418},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.floor, money.CostFloorRWF(c.wh, c.price), "floor")
			assert.Equal(t, c.round, money.CostRoundRWF(c.wh, c.price), "round")
		})
	}
}

func TestCost_OverflowPanicsClearly(t *testing.T) {
	assert.PanicsWithValue(t, money.ErrCostOverflow, func() { money.CostFloorRWF(math.MaxInt64, math.MaxInt64) })
	assert.PanicsWithValue(t, money.ErrCostOverflow, func() { money.CostRoundRWF(math.MaxInt64, math.MaxInt64) })
	// floor is exactly MaxInt64 (remainder 548), so only rounding up overflows.
	const e, p = 9204962112629516774, 1002
	assert.Equal(t, int64(math.MaxInt64), money.CostFloorRWF(e, p))
	assert.PanicsWithValue(t, money.ErrCostOverflow, func() { money.CostRoundRWF(e, p) })
	assert.PanicsWithValue(t, money.ErrCostOverflow, func() { money.CostFloorRWF(math.MaxInt64, 1001) })
}
