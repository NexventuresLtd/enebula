package sim

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/config"
	"github.com/enebula/charge/internal/db/dbtest"
	gwocpp "github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/stations"
)

// gateway is the real OCPP gateway (internal/ocpp) on a throwaway database,
// listening on 127.0.0.1:0, with one charger created through the stations
// service as an operator would.
type gateway struct {
	t         *testing.T
	pool      *pgxpool.Pool
	gw        *gwocpp.Gateway
	chargerID uuid.UUID
	identity  string
	password  string
	connector uuid.UUID
	url       string
}

func newGateway(t *testing.T, simulated bool) *gateway {
	t.Helper()
	ctx := context.Background()
	pool := dbtest.New(t)
	svc, err := stations.NewService(stations.Options{Pool: pool, Clock: clock.Real, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)

	name := "Sim Hotel " + uuid.NewString()[:8]
	org, err := svc.CreateOrganization(ctx, stations.OrganizationInput{Name: name, Kind: "partner", City: "Kigali"}, nil)
	require.NoError(t, err)
	lat, lng := -1.9441, 30.0619
	st, err := svc.CreateStation(ctx, stations.ScopeAll(), stations.StationInput{OrganizationID: org.ID, Name: name + " Station", Lat: &lat, Lng: &lng})
	require.NoError(t, err)
	identity := "SIM-" + strings.ToUpper(uuid.NewString()[:8])
	enabled := true
	ch, password, err := svc.CreateCharger(ctx, stations.ScopeAll(), stations.ChargerInput{
		StationID: st.ID, Identity: identity, Protocol: "ocpp1.6", IsSimulated: simulated, RatedKW: 7, Enabled: &enabled,
		Connectors: []stations.ConnectorInput{{ConnectorNo: 1, Type: stations.ConnectorGBTAC}}})
	require.NoError(t, err)

	g := gwocpp.New(gwocpp.Deps{Pool: pool, Verifier: svc, Log: zerolog.Nop(), Cfg: config.Config{
		Env: "development", OCPPAddr: "127.0.0.1:0", AllowSimulatedChargers: true,
		OfflineAfter: 90 * time.Second, HeartbeatInterval: 30 * time.Second, OCPPCommandTimeout: 5 * time.Second}})
	gctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- g.Start(gctx) }()
	select {
	case <-g.Ready():
	case err := <-done:
		t.Fatalf("the gateway did not start: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the gateway did not start in time")
	}
	t.Cleanup(func() {
		stop()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("the gateway did not stop in time")
		}
	})
	return &gateway{t: t, pool: pool, gw: g, chargerID: ch.ID, identity: identity, password: password,
		connector: ch.Connectors[0].ID, url: "ws://" + g.Addr() + "/ocpp"}
}

// authorize inserts what the sessions package will one day write when a
// customer starts a session: a charging authorization for the idTag.
func (g *gateway) authorize(tag string) {
	g.t.Helper()
	ctx := context.Background()
	var userID, sessionID uuid.UUID
	require.NoError(g.t, g.pool.QueryRow(ctx, `INSERT INTO users (phone, role) VALUES ($1, 'customer') RETURNING id`,
		fmt.Sprintf("+25078%07d", time.Now().UnixNano()%10000000)).Scan(&userID))
	require.NoError(g.t, g.pool.QueryRow(ctx, `INSERT INTO charging_sessions (user_id, connector_id, state, tariff_snapshot)
		VALUES ($1, $2, 'completed', '{}') RETURNING id`, userID, g.connector).Scan(&sessionID))
	_, err := g.pool.Exec(ctx, `INSERT INTO charging_authorizations
		(session_id, user_id, connector_id, charger_id, id_tag, idempotency_key, expires_at, tariff_snapshot, hold_amount)
		VALUES ($1, $2, $3, $4, $5, $6, $7, '{}', 1000)`,
		sessionID, userID, g.connector, g.chargerID, tag, uuid.NewString(), time.Now().Add(time.Hour))
	require.NoError(g.t, err)
}

func (g *gateway) count(sql string, args ...any) int {
	g.t.Helper()
	var n int
	require.NoError(g.t, g.pool.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

// simHandle is a running simulator.
type simHandle struct {
	sim  *Sim
	logs *syncBuf
	fin  <-chan struct{} // closed when Run returned
	err  *error          // Run's result, valid once fin is closed
	stop func() error    // cancels it and returns Run's result
}

// startSim runs a simulator against the gateway on the real clock.
func (g *gateway) startSim(mutate ...func(*SimConfig)) simHandle {
	g.t.Helper()
	logs := &syncBuf{}
	cfg := DefaultConfig()
	cfg.URL, cfg.ID, cfg.Password, cfg.Version = g.url, g.identity, g.password, "test"
	cfg.PowerW = 7400
	cfg.MeterInterval = 100 * time.Millisecond
	cfg.PlugInDelay = 50 * time.Millisecond
	cfg.UnplugDelay = 20 * time.Millisecond
	cfg.Log = zerolog.New(logs)
	for _, m := range mutate {
		m(&cfg)
	}
	s := New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	fin := make(chan struct{})
	var runErr error
	go func() {
		runErr = s.Run(ctx)
		close(fin)
	}()
	stop := func() error {
		cancel()
		select {
		case <-fin:
			return runErr
		case <-time.After(20 * time.Second):
			g.t.Error("the simulator did not stop in time")
			return nil
		}
	}
	g.t.Cleanup(func() { _ = stop() })
	return simHandle{sim: s, logs: logs, fin: fin, err: &runErr, stop: stop}
}

// TestSim_RecordsAreFlaggedSimulated runs the simulator against the real
// gateway: a charger flagged is_simulated, a full RemoteStart -> charge ->
// RemoteStop flow, and every row the gateway wrote about it says simulated.
func TestSim_RecordsAreFlaggedSimulated(t *testing.T) {
	g := newGateway(t, true)
	const tag = "00ab11cd22ef3344" // 16 hex characters: the gateway's idTag format
	g.authorize(tag)
	h := g.startSim()
	logs, stop := h.logs, h.stop

	select {
	case <-h.sim.Booted():
	case <-time.After(15 * time.Second):
		t.Fatalf("the simulator did not boot against the gateway\n%s", logs.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// What the BootNotification told the gateway about the charger.
	var vendor, model, firmware string
	require.Eventually(t, func() bool {
		err := g.pool.QueryRow(ctx, `SELECT COALESCE(vendor,''), COALESCE(model,''), COALESCE(firmware_version,'')
			FROM chargers WHERE id = $1`, g.chargerID).Scan(&vendor, &model, &firmware)
		return err == nil && vendor != ""
	}, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, "EnebulaSim", vendor)
	assert.Equal(t, "Sim-7.4kW", model)
	assert.Equal(t, "sim-test", firmware)

	// The gateway starts a session through the simulator.
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM connectors WHERE charger_id = $1 AND ocpp_status = 'Available'`, g.chargerID) == 1
	}, 5*time.Second, 10*time.Millisecond, "the simulator announces its connector as Available")
	require.NoError(t, g.gw.RemoteStart(ctx, g.chargerID, 1, tag))
	var txID int
	require.Eventually(t, func() bool {
		return g.pool.QueryRow(ctx, `SELECT ocpp_tx_id FROM ocpp_transactions WHERE charger_id = $1`, g.chargerID).Scan(&txID) == nil
	}, 5*time.Second, 10*time.Millisecond, "StartTransaction was stored")

	// The connector is busy: a second RemoteStart is refused by the simulator.
	err := g.gw.RemoteStart(ctx, g.chargerID, 1, tag)
	require.Error(t, err)
	assert.True(t, errors.Is(err, gwocpp.ErrRejected), "got %v", err)

	// Meter samples arrive and are stored (millisecond timestamps: 100 ms apart).
	const energy = `SELECT count(*) FROM charger_meter_values WHERE charger_id = $1 AND ocpp_tx_id = $2 AND measurand = 'Energy.Active.Import.Register'`
	require.Eventually(t, func() bool { return g.count(energy, g.chargerID, txID) >= 3 }, 10*time.Second, 20*time.Millisecond,
		"at least three energy samples were persisted")

	// The gateway stops it again.
	require.NoError(t, g.gw.RemoteStop(ctx, g.chargerID, txID))
	var reason string
	var meterStart, meterStop *int64
	require.Eventually(t, func() bool {
		var stopped *time.Time
		err := g.pool.QueryRow(ctx, `SELECT stopped_at, COALESCE(stop_reason,''), meter_start_wh, meter_stop_wh
			FROM ocpp_transactions WHERE ocpp_tx_id = $1`, txID).Scan(&stopped, &reason, &meterStart, &meterStop)
		return err == nil && stopped != nil
	}, 5*time.Second, 10*time.Millisecond, "StopTransaction was stored")
	assert.Equal(t, "Remote", reason)
	require.NotNil(t, meterStart)
	require.NotNil(t, meterStop)
	assert.GreaterOrEqual(t, *meterStop, *meterStart)

	// The stored energy readings never go down.
	rows, err := g.pool.Query(ctx, `SELECT value FROM charger_meter_values
		WHERE charger_id = $1 AND ocpp_tx_id = $2 AND measurand = 'Energy.Active.Import.Register' ORDER BY sampled_at`, g.chargerID, txID)
	require.NoError(t, err)
	defer rows.Close()
	var prev int64 = -1
	for rows.Next() {
		var v int64
		require.NoError(t, rows.Scan(&v))
		assert.GreaterOrEqual(t, v, prev)
		prev = v
	}
	require.NoError(t, rows.Err())
	assert.GreaterOrEqual(t, prev, *meterStart)

	// Let the last events reach the database, then check the flag on everything.
	require.NoError(t, stop())
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'disconnected'`, g.chargerID) >= 1
	}, 5*time.Second, 10*time.Millisecond)
	total := g.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1`, g.chargerID)
	flagged := g.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND simulated`, g.chargerID)
	assert.Greater(t, total, 8, "boot, statuses, start, meter values, stop and the connection events are recorded")
	assert.Equal(t, total, flagged, "every charger_events row of the simulator carries simulated=true")
	for _, action := range []string{"BootNotification", "StatusNotification", "StartTransaction", "MeterValues", "StopTransaction", "RemoteStartTransaction", "RemoteStopTransaction"} {
		assert.Positive(t, g.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = $2 AND simulated`, g.chargerID, action), action)
	}
	assert.Zero(t, g.count(`SELECT count(*) FROM charger_meter_values WHERE charger_id = $1 AND NOT simulated`, g.chargerID))
	assert.Positive(t, g.count(`SELECT count(*) FROM charger_meter_values WHERE charger_id = $1 AND simulated`, g.chargerID))

	// And nothing in the simulator's own log gave the credentials or the tag away.
	for _, secret := range []string{g.password, tag} {
		assert.NotContains(t, logs.String(), secret)
	}
}

// TestSim_RejectedByTheGatewayOnARealCharger: against a charger that is NOT
// flagged is_simulated the gateway rejects the EnebulaSim BootNotification
// (and raises an alert), and the simulator reports it and keeps retrying
// instead of pretending it is booted.
func TestSim_RejectedByTheGatewayOnARealCharger(t *testing.T) {
	g := newGateway(t, false)
	h := g.startSim()
	sim, logs, stop := h.sim, h.logs, h.stop

	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM notifications WHERE kind = 'alert' AND code = 'simulator_vendor_mismatch'`) == 1
	}, 10*time.Second, 20*time.Millisecond, "the gateway raised its alert")
	select {
	case <-sim.Booted():
		t.Fatal("the simulator considers itself booted although the gateway rejected it")
	default:
	}
	require.Eventually(t, func() bool { return strings.Contains(logs.String(), "did not accept the BootNotification") },
		5*time.Second, 10*time.Millisecond)
	require.NoError(t, stop())
}

func TestSim_WrongPasswordAgainstTheRealGateway(t *testing.T) {
	g := newGateway(t, true)
	h := g.startSim(func(c *SimConfig) { c.Password = "definitely-not-it" })

	// Run returns by itself, with a clear error: there is no retry loop on a 401.
	select {
	case <-h.fin:
	case <-time.After(10 * time.Second):
		t.Fatal("the simulator kept running after the gateway refused its credentials")
	}
	err := *h.err
	var fe *FatalError
	require.ErrorAs(t, err, &fe)
	assert.Equal(t, 401, fe.HTTPStatus)
	assert.ErrorIs(t, err, ErrAuthRefused)
	assert.NotContains(t, err.Error(), "definitely-not-it")
	assert.NotContains(t, h.logs.String(), "definitely-not-it")
	assert.Zero(t, g.count(`SELECT count(*) FROM chargers WHERE id = $1 AND connected`, g.chargerID))
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'auth_failed' AND simulated`, g.chargerID) == 1
	}, 5*time.Second, 10*time.Millisecond, "exactly one refused attempt, recorded by the gateway")
}

// energyReadings are the stored Energy.Active.Import.Register samples of a
// transaction, oldest first.
func (g *gateway) energyReadings(txID int) (at []time.Time, wh []int64) {
	g.t.Helper()
	rows, err := g.pool.Query(context.Background(), `SELECT sampled_at, value FROM charger_meter_values
		WHERE charger_id = $1 AND ocpp_tx_id = $2 AND measurand = 'Energy.Active.Import.Register' ORDER BY sampled_at`, g.chargerID, txID)
	require.NoError(g.t, err)
	defer rows.Close()
	for rows.Next() {
		var a time.Time
		var v int64
		require.NoError(g.t, rows.Scan(&a, &v))
		at, wh = append(at, a), append(wh, v)
	}
	require.NoError(g.t, rows.Err())
	return at, wh
}

// TestSim_DropScenarioAgainstTheRealGateway cuts the socket in the middle of a
// transaction. The simulator reconnects, boots again and replays what it queued;
// the gateway keeps ONE transaction, the energy readings stay monotonic with
// no gap in their order, and the session can still be stopped remotely.
func TestSim_DropScenarioAgainstTheRealGateway(t *testing.T) {
	g := newGateway(t, true)
	const tag = "aa00bb11cc22dd33"
	g.authorize(tag)
	h := g.startSim(func(c *SimConfig) {
		c.Scenario = ScenarioDrop
		c.DropAfter = 450 * time.Millisecond
		c.BackoffBase, c.BackoffMax = 300*time.Millisecond, time.Second
	})
	select {
	case <-h.sim.Booted():
	case <-time.After(15 * time.Second):
		t.Fatalf("no boot\n%s", h.logs.String())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM connectors WHERE charger_id = $1 AND ocpp_status = 'Available'`, g.chargerID) == 1
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, g.gw.RemoteStart(ctx, g.chargerID, 1, tag))

	// The connection is cut and comes back: a second connection row and a second BootNotification.
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM charger_connections WHERE charger_id = $1`, g.chargerID) >= 2 &&
			g.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND action = 'BootNotification'`, g.chargerID) >= 2
	}, 15*time.Second, 20*time.Millisecond, "the simulator reconnected\n%s", h.logs.String())
	assert.Equal(t, 1, g.count(`SELECT count(*) FROM charger_connections WHERE charger_id = $1 AND close_reason IS NOT NULL`, g.chargerID),
		"the first connection ended")

	var txID int
	require.NoError(t, g.pool.QueryRow(ctx, `SELECT ocpp_tx_id FROM ocpp_transactions WHERE charger_id = $1`, g.chargerID).Scan(&txID))
	require.Eventually(t, func() bool {
		at, _ := g.energyReadings(txID)
		return len(at) >= 8
	}, 15*time.Second, 20*time.Millisecond, "samples before, during and after the outage")

	at, wh := g.energyReadings(txID)
	for i := 1; i < len(at); i++ {
		assert.True(t, at[i].After(at[i-1]), "sample times are distinct and ordered")
		assert.GreaterOrEqual(t, wh[i], wh[i-1], "the register never goes down across the reconnection")
	}
	// No hole: the samples are one meter interval apart even over the outage (queued, then replayed).
	for i := 1; i < len(at); i++ {
		assert.Less(t, at[i].Sub(at[i-1]), 250*time.Millisecond, "a sample is missing between %s and %s", at[i-1], at[i])
	}
	assert.Equal(t, 1, g.count(`SELECT count(*) FROM ocpp_transactions WHERE charger_id = $1`, g.chargerID), "one transaction, not restarted")

	// Still controllable after the reconnection.
	require.NoError(t, g.gw.RemoteStop(ctx, g.chargerID, txID))
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM ocpp_transactions WHERE ocpp_tx_id = $1 AND stopped_at IS NOT NULL AND stop_reason = 'Remote'`, txID) == 1
	}, 5*time.Second, 10*time.Millisecond)
	assert.Zero(t, g.count(`SELECT count(*) FROM charger_events WHERE charger_id = $1 AND NOT simulated`, g.chargerID))
}

// TestSim_FaultScenarioAgainstTheRealGateway: Faulted with GroundFailure is
// stored on the connector and the transaction ends with EmergencyStop.
func TestSim_FaultScenarioAgainstTheRealGateway(t *testing.T) {
	g := newGateway(t, true)
	const tag = "0f1e2d3c4b5a6978"
	g.authorize(tag)
	h := g.startSim(func(c *SimConfig) { c.Scenario = ScenarioFault; c.ResetPause = 100 * time.Millisecond })
	select {
	case <-h.sim.Booted():
	case <-time.After(15 * time.Second):
		t.Fatalf("no boot\n%s", h.logs.String())
	}
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM connectors WHERE charger_id = $1 AND ocpp_status = 'Available'`, g.chargerID) == 1
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, g.gw.RemoteStart(context.Background(), g.chargerID, 1, tag))

	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM connectors WHERE charger_id = $1 AND ocpp_status = 'Faulted' AND ocpp_error = 'GroundFailure'`, g.chargerID) == 1
	}, 10*time.Second, 20*time.Millisecond, "the connector is Faulted\n%s", h.logs.String())
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM ocpp_transactions WHERE charger_id = $1 AND stopped_at IS NOT NULL AND stop_reason = 'EmergencyStop'`, g.chargerID) == 1
	}, 5*time.Second, 10*time.Millisecond)

	// Nothing more is delivered, and a new session is refused until a Reset.
	n1 := g.count(`SELECT count(*) FROM charger_meter_values WHERE charger_id = $1`, g.chargerID)
	require.Never(t, func() bool {
		return g.count(`SELECT count(*) FROM charger_meter_values WHERE charger_id = $1`, g.chargerID) != n1
	}, 500*time.Millisecond, 50*time.Millisecond, "no more samples after the fault")
	err := g.gw.RemoteStart(context.Background(), g.chargerID, 1, tag)
	assert.True(t, errors.Is(err, gwocpp.ErrRejected), "got %v", err)

	require.NoError(t, g.gw.Reset(context.Background(), g.chargerID, false))
	require.Eventually(t, func() bool {
		return g.count(`SELECT count(*) FROM connectors WHERE charger_id = $1 AND ocpp_status = 'Available' AND ocpp_error = 'NoError'`, g.chargerID) == 1
	}, 15*time.Second, 20*time.Millisecond, "the fault is cleared after the Reset\n%s", h.logs.String())
}
