package stations_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/enebula/charge/internal/stations"
)

func TestEffectiveStatus(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	const offlineAfter = 90 * time.Second
	fresh := stations.ChargerState{Connected: true, LastSeen: now.Add(-10 * time.Second)}
	on := func(s string) stations.ConnectorState { return stations.ConnectorState{OCPPStatus: s, Enabled: true} }

	for _, tc := range []struct {
		name string
		c    stations.ConnectorState
		ch   stations.ChargerState
		want stations.ConnectorStatus
	}{
		{"charger not connected", on("Available"), stations.ChargerState{Connected: false, LastSeen: now}, stations.StatusOffline},
		{"connected but never seen", on("Available"), stations.ChargerState{Connected: true}, stations.StatusOffline},
		{"last seen 91 s ago", on("Available"), stations.ChargerState{Connected: true, LastSeen: now.Add(-91 * time.Second)}, stations.StatusOffline},
		{"last seen exactly 90 s ago", on("Available"), stations.ChargerState{Connected: true, LastSeen: now.Add(-90 * time.Second)}, stations.StatusAvailable},
		{"connected and Available", on("Available"), fresh, stations.StatusAvailable},
		{"Preparing", on("Preparing"), fresh, stations.StatusPreparing},
		{"Charging", on("Charging"), fresh, stations.StatusCharging},
		{"SuspendedEV", on("SuspendedEV"), fresh, stations.StatusOccupied},
		{"SuspendedEVSE", on("SuspendedEVSE"), fresh, stations.StatusOccupied},
		{"Finishing", on("Finishing"), fresh, stations.StatusFinishing},
		{"Reserved", on("Reserved"), fresh, stations.StatusReserved},
		{"Unavailable", on("Unavailable"), fresh, stations.StatusUnavailable},
		{"Faulted", on("Faulted"), fresh, stations.StatusFaulted},
		{"no StatusNotification yet", on(""), fresh, stations.StatusUnavailable},
		{"unknown OCPP status", on("Occupied"), fresh, stations.StatusUnavailable},
		{"wrong case is unknown", on("available"), fresh, stations.StatusUnavailable},
		{"disabled (connector, charger or station)", stations.ConnectorState{OCPPStatus: "Available"}, fresh, stations.StatusUnavailable},
		{"open maintenance", stations.ConnectorState{OCPPStatus: "Available", Enabled: true, MaintenanceOpen: true}, fresh, stations.StatusUnavailable},
		{"disabled wins over offline", stations.ConnectorState{OCPPStatus: "Available"}, stations.ChargerState{}, stations.StatusUnavailable},
		{"maintenance wins over offline", stations.ConnectorState{Enabled: true, MaintenanceOpen: true}, stations.ChargerState{}, stations.StatusUnavailable},
		{"offline wins over Faulted", on("Faulted"), stations.ChargerState{}, stations.StatusOffline},
		{"last seen in the future (clock skew) is fresh", on("Available"), stations.ChargerState{Connected: true, LastSeen: now.Add(time.Minute)}, stations.StatusAvailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, stations.EffectiveStatus(tc.c, tc.ch, now, offlineAfter))
		})
	}

	// Never available unless verified: every combination that is not
	// (enabled, no maintenance, connected, fresh, "Available") is not available.
	for _, enabled := range []bool{true, false} {
		for _, maint := range []bool{true, false} {
			for _, connected := range []bool{true, false} {
				for _, seen := range []time.Duration{0, 10 * time.Second, 91 * time.Second} {
					ch := stations.ChargerState{Connected: connected}
					if seen > 0 {
						ch.LastSeen = now.Add(-seen)
					}
					got := stations.EffectiveStatus(stations.ConnectorState{OCPPStatus: "Available", Enabled: enabled, MaintenanceOpen: maint}, ch, now, offlineAfter)
					verified := enabled && !maint && connected && seen == 10*time.Second
					assert.Equal(t, verified, got == stations.StatusAvailable, "enabled=%v maint=%v connected=%v seen=%v", enabled, maint, connected, seen)
				}
			}
		}
	}
}
