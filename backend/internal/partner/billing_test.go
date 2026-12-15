package partner_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/enebula/charge/internal/money"
	"github.com/enebula/charge/internal/partner"
)

func TestHotelBilling_Formula(t *testing.T) {
	type out struct{ utility, host, share, total int64 }
	cases := []struct {
		name string
		in   partner.SessionBilling
		want out
	}{
		{"plan example", partner.SessionBilling{EnergyWh: 10000, CostRWF: 3500, BuyPerKWh: 150, HostFeePerSession: 500,
			VATBps: 1800, RevenueShareBps: 3000}, out{1770, 500, 1050, 3320}},
		{"no agreement", partner.SessionBilling{EnergyWh: 10000, CostRWF: 3500, VATBps: 1800}, out{}},
		{"no energy still owes the host fee", partner.SessionBilling{BuyPerKWh: 150, HostFeePerSession: 500,
			VATBps: 1800, RevenueShareBps: 3000}, out{0, 500, 0, 500}},
		// 10 Wh x 50 = 0.5 and 1 x 50% = 0.5: both up.
		{"exact halves round up", partner.SessionBilling{EnergyWh: 10, CostRWF: 1, BuyPerKWh: 50, RevenueShareBps: 5000},
			out{1, 0, 1, 2}},
		// 9 Wh x 50 = 0.45 and 1 x 49.99%: both down.
		{"below half rounds down", partner.SessionBilling{EnergyWh: 9, CostRWF: 1, BuyPerKWh: 50, RevenueShareBps: 4999},
			out{}},
		// 1234 Wh x 150 x 1.18 = 218.418: VAT is applied before the one rounding.
		{"one rounding", partner.SessionBilling{EnergyWh: 1234, BuyPerKWh: 150, VATBps: 1800}, out{218, 0, 0, 218}},
		// The product does not fit in int64, the result does.
		{"wide product", partner.SessionBilling{EnergyWh: math.MaxInt64, CostRWF: math.MaxInt64, BuyPerKWh: 100,
			RevenueShareBps: 1}, out{922337203685477581, 0, 922337203685478, 923259540889163059}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u, h, s, total := partner.Billing(c.in)
			assert.Equal(t, c.want, out{u, h, s, total})
		})
	}
}

func TestHotelBilling_OverflowPanics(t *testing.T) {
	for name, in := range map[string]partner.SessionBilling{
		"utility":   {EnergyWh: math.MaxInt64, BuyPerKWh: 2000},
		"buy price": {EnergyWh: 1, BuyPerKWh: math.MaxInt64, VATBps: 1800},
		"share":     {CostRWF: math.MaxInt64, RevenueShareBps: 10001},
		"total":     {CostRWF: math.MaxInt64, RevenueShareBps: 10000, HostFeePerSession: 1},
	} {
		t.Run(name, func(t *testing.T) {
			assert.PanicsWithValue(t, money.ErrCostOverflow, func() { partner.Billing(in) })
		})
	}
}
