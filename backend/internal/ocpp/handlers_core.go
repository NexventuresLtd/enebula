package ocpp

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/lorenzodonini/ocpp-go/ocpp"
	ocpp16 "github.com/lorenzodonini/ocpp-go/ocpp1.6"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/core"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/firmware"
	"github.com/lorenzodonini/ocpp-go/ocpp1.6/types"
	"github.com/lorenzodonini/ocpp-go/ocppj"
	ocppws "github.com/lorenzodonini/ocpp-go/ws"

	"github.com/enebula/charge/internal/alerts"
)

// simulatorVendor is the chargePointVendor the Enebula simulator (Task 13)
// reports. A charger not flagged is_simulated that reports it is refused.
const simulatorVendor = "EnebulaSim"

// v16 is the OCPP 1.6 version handler: the library's central system on the
// gateway's socket layer, with the gateway's handlers.
type v16 struct {
	g  *Gateway
	cs ocpp16.CentralSystem
	sv *ocppj.Server
	d  *dispatcher
}

// known16Actions are every action name of OCPP 1.6 (with the security
// whitepaper extensions the library knows). An inbound CALL for one the
// gateway does not handle is NotSupported; any other name is NotImplemented.
var known16Actions = map[string]bool{
	"Authorize": true, "BootNotification": true, "CancelReservation": true, "CertificateSigned": true,
	"ChangeAvailability": true, "ChangeConfiguration": true, "ClearCache": true, "ClearChargingProfile": true,
	"DataTransfer": true, "DeleteCertificate": true, "DiagnosticsStatusNotification": true,
	"ExtendedTriggerMessage": true, "FirmwareStatusNotification": true, "GetCompositeSchedule": true,
	"GetConfiguration": true, "GetDiagnostics": true, "GetInstalledCertificateIds": true,
	"GetLocalListVersion": true, "GetLog": true, "Heartbeat": true, "InstallCertificate": true,
	"LogStatusNotification": true, "MeterValues": true, "RemoteStartTransaction": true,
	"RemoteStopTransaction": true, "ReserveNow": true, "Reset": true, "SecurityEventNotification": true,
	"SendLocalList": true, "SetChargingProfile": true, "SignCertificate": true,
	"SignedFirmwareStatusNotification": true, "SignedUpdateFirmware": true, "StartTransaction": true,
	"StatusNotification": true, "StopTransaction": true, "TriggerMessage": true, "UnlockConnector": true,
	"UpdateFirmware": true,
}

// writeFailed closes a connection whose write failed (R99), unless its
// teardown has already begun (the peer closed it: that reason is kept).
func (g *Gateway) writeFailed(key string) {
	c := g.reg.byKeyGet(key)
	if c == nil {
		return
	}
	select {
	case <-c.done:
		return
	default:
	}
	c.close(websocket.CloseGoingAway, "write_failed")
}

// guardConn runs fn holding the connection's response lock, which the read
// loop holds while it hands an answer to the library (server.go). This is
// what keeps a command timeout out of the window between the library's
// parse of an answer and its Dequeue (dispatcher.go).
func (g *Gateway) guardConn(key string, fn func()) {
	c := g.reg.byKeyGet(key)
	if c == nil {
		fn()
		return
	}
	if !c.respMu.TryLock() {
		if hook := g.testHookGuardWait.Load(); hook != nil {
			(*hook)() // tests: the timeout is waiting for an answer in progress
		}
		c.respMu.Lock()
	}
	defer c.respMu.Unlock()
	fn()
}

func newV16(g *Gateway, ws ocppws.WsServer) *v16 {
	d := newDispatcher()
	d.SetTimeout(g.cmdTimeout)
	d.log = func(msg string) { g.log.Error().Msg(msg) }
	d.SetConnectionHooks(g.writeFailed, g.guardConn)
	// The pending-request state is shared by the library's read side and the
	// dispatcher: it needs its own lock (ocppj would create it without one).
	sv := ocppj.NewServer(ws, d, ocppj.NewServerState(&sync.RWMutex{}), core.Profile, firmware.Profile)
	sv.SetInvalidMessageHook(func(_ ocppws.Channel, err *ocpp.Error, _ string, fields []any) *ocpp.Error {
		isCall := len(fields) > 2 && fields[0] == float64(2)
		switch {
		case err.Code == ocppj.NotSupported && isCall:
			// The library answers an unknown action with NotSupported;
			// OCPP-J reserves that for known-but-unsupported actions.
			if action, ok := fields[2].(string); ok && !known16Actions[action] {
				return ocpp.NewError(ocppj.NotImplemented, "unknown action", err.MessageId)
			}
		case err.Code == ocppj.GenericError && isCall:
			// The library's fallback for a failed field rule (an enumeration
			// value, a format): a property constraint in OCPP-J terms.
			return ocpp.NewError(ocppj.PropertyConstraintViolation, "a field value is not allowed", err.MessageId)
		}
		return nil
	})
	cs := ocpp16.NewCentralSystem(sv, ws)
	v := &v16{g: g, cs: cs, sv: sv, d: d}
	cs.SetCoreHandler(v)
	cs.SetFirmwareManagementHandler(v)
	// Setting this hook makes the library fail the pending commands of a
	// closed connection at once (ErrOffline) instead of at their timeout.
	cs.SetChargePointDisconnectedHandler(func(ocpp16.ChargePointConnection) {})
	return v
}

func (v *v16) run()  { v.cs.Start(0, "") }
func (v *v16) stop() { v.cs.Stop() }

// begin resolves the connection of an inbound call and registers the
// handler as in flight. The caller must defer end when ok. (The connection's
// turn passes on when the answer is written: see wsServer.readPump/Write.)
func (v *v16) begin(key, action string) (*conn, context.Context, context.CancelFunc, error) {
	c := v.g.reg.byKeyGet(key)
	if !v.g.enter() {
		return nil, nil, nil, ocpp.NewError(ocppj.GenericError, "shutting down", "")
	}
	if c == nil {
		v.g.leave()
		return nil, nil, nil, ocpp.NewError(ocppj.GenericError, "connection closed", "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), handlerTimeout)
	end := func() { cancel(); v.g.leave() }
	if hook := v.g.testHookHandler.Load(); hook != nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					end()
					panic(r)
				}
			}()
			(*hook)(action)
		}()
	}
	return c, ctx, end, nil
}

// recovered turns a panic in an inbound handler into a CALLERROR
// (InternalError), so one bad message never ends the process. Only the
// action is logged: never the payload (id tags).
func (v *v16) recovered(action string, err *error) {
	if r := recover(); r != nil {
		v.g.log.Error().Str("action", action).Str("panic", fmt.Sprintf("%T", r)).
			Msg("ocpp: panic in a message handler; answered InternalError")
		*err = ocpp.NewError(ocppj.InternalError, "internal error", "")
	}
}

// errStore is the CALLERROR for a failure of the gateway's own persistence:
// the charger retries a transaction-related message (OCPP 1.6 §4.10).
func errStore() error {
	return ocpp.NewError(ocppj.InternalError, "temporary failure, retry later", "")
}

// errBootRejected refuses messages from a charger whose boot was rejected.
func errBootRejected() error {
	return ocpp.NewError(ocppj.SecurityError, "registration rejected", "")
}

func (v *v16) now() *types.DateTime { return types.NewDateTime(v.g.clock.Now().UTC()) }

func (v *v16) interval() int { return int(v.g.cfg.HeartbeatInterval / time.Second) }

// OnBootNotification records vendor, model, serial and firmware and accepts
// the charger with the heartbeat interval. A charger NOT flagged simulated
// that reports the simulator's vendor is rejected and an alert raised (a
// simulator must never pose as a real charger); a flagged one may report any
// vendor.
func (v *v16) OnBootNotification(key string, req *core.BootNotificationRequest) (conf *core.BootNotificationConfirmation, err error) {
	defer v.recovered("BootNotification", &err)
	c, ctx, end, err := v.begin(key, "BootNotification")
	if err != nil {
		return nil, err
	}
	defer end()
	if req.ChargePointVendor == simulatorVendor && !c.simulated {
		c.bootRejected.Store(true)
		if err := alerts.Raise(ctx, v.g.pool, "simulator_vendor_mismatch", "charger:"+c.chargerID.String(),
			"A charger that is not flagged as simulated reported the simulator vendor; its BootNotification was rejected."); err != nil {
			v.g.log.Error().Err(err).Msg("ocpp: could not raise the simulator vendor alert")
		}
		v.g.log.Warn().Str("charger_id", c.chargerID.String()).Msg("ocpp: simulator vendor on a real charger; boot rejected")
		return core.NewBootNotificationConfirmation(v.now(), v.interval(), core.RegistrationStatusRejected), nil
	}
	serial := req.ChargePointSerialNumber
	if serial == "" {
		serial = req.ChargeBoxSerialNumber
	}
	if _, err := v.g.pool.Exec(ctx, `UPDATE chargers SET vendor = $2, model = $3, serial_number = NULLIF($4, ''),
		firmware_version = NULLIF($5, ''), last_boot_at = $6 WHERE id = $1`,
		c.chargerID, cleanText(req.ChargePointVendor, 20), cleanText(req.ChargePointModel, 20),
		cleanText(serial, 25), cleanText(req.FirmwareVersion, 50), v.g.clock.Now()); err != nil {
		v.g.log.Error().Err(err).Msg("ocpp: could not store BootNotification")
		return nil, errStore()
	}
	c.bootRejected.Store(false)
	return core.NewBootNotificationConfirmation(v.now(), v.interval(), core.RegistrationStatusAccepted), nil
}

// OnHeartbeat answers the CSMS time (liveness was recorded on receipt).
func (v *v16) OnHeartbeat(key string, _ *core.HeartbeatRequest) (conf *core.HeartbeatConfirmation, err error) {
	defer v.recovered("Heartbeat", &err)
	_, _, end, err := v.begin(key, "Heartbeat")
	if err != nil {
		return nil, err
	}
	defer end()
	return core.NewHeartbeatConfirmation(v.now()), nil
}

// OnStatusNotification stores the connector's status (connectorId 0 is the
// whole charger: the sink hears it, no connector row changes; an unknown
// connector number is recorded in charger_events only) and tells the sink.
func (v *v16) OnStatusNotification(key string, req *core.StatusNotificationRequest) (conf *core.StatusNotificationConfirmation, err error) {
	defer v.recovered("StatusNotification", &err)
	c, ctx, end, err := v.begin(key, "StatusNotification")
	if err != nil {
		return nil, err
	}
	defer end()
	if c.bootRejected.Load() {
		return nil, errBootRejected()
	}
	now := v.g.clock.Now()
	if req.ConnectorId > 0 {
		if _, err := v.g.pool.Exec(ctx, `UPDATE connectors SET ocpp_status = $3, ocpp_error = $4, status_updated_at = $5
			WHERE charger_id = $1 AND connector_no = $2`,
			c.chargerID, req.ConnectorId, string(req.Status), string(req.ErrorCode), now); err != nil {
			v.g.log.Error().Err(err).Msg("ocpp: could not store StatusNotification")
			return nil, errStore()
		}
	}
	at := now
	if req.Timestamp != nil && !req.Timestamp.IsZero() {
		at = req.Timestamp.UTC()
	}
	v.g.callSink("OnStatus", c.chargerID, func(ctx context.Context) error {
		return v.g.sink.OnStatus(ctx, c.chargerID, req.ConnectorId, string(req.Status), string(req.ErrorCode), at)
	})
	return core.NewStatusNotificationConfirmation(), nil
}

// idTagFormat is charging_authorizations.id_tag's format: anything else can
// never be authorized, so it is refused without a query.
var idTagFormat = regexp.MustCompile(`^[0-9a-f]{16}$`)

// OnAuthorize accepts only an idTag with an unexpired, unused charging
// authorization for this charger. Unknown, expired and used tags are
// Invalid: there is no free charging.
func (v *v16) OnAuthorize(key string, req *core.AuthorizeRequest) (conf *core.AuthorizeConfirmation, err error) {
	defer v.recovered("Authorize", &err)
	c, ctx, end, err := v.begin(key, "Authorize")
	if err != nil {
		return nil, err
	}
	defer end()
	if c.bootRejected.Load() {
		return nil, errBootRejected()
	}
	ok, err := v.g.tagAuthorized(ctx, v.g.pool, c, req.IdTag, 0)
	if err != nil {
		v.g.log.Error().Err(err).Msg("ocpp: could not check an idTag")
		return nil, errStore()
	}
	status := types.AuthorizationStatusInvalid
	if ok {
		status = types.AuthorizationStatusAccepted
	}
	return core.NewAuthorizationConfirmation(types.NewIdTagInfo(status)), nil
}

// tagAuthorized: an unexpired (injected clock), unused charging authorization
// for this charger, and for this connector when connectorNo > 0. A used tag
// is refused (one use: the session side marks it used at first use); a
// REPLAY of an accepted StartTransaction never gets here (see
// OnStartTransaction).
func (g *Gateway) tagAuthorized(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, c *conn, tag string, connectorNo int) (bool, error) {
	if !idTagFormat.MatchString(tag) {
		return false, nil
	}
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM charging_authorizations a
		JOIN connectors cn ON cn.id = a.connector_id
		WHERE a.id_tag = $1 AND a.charger_id = $2 AND cn.charger_id = $2 AND a.expires_at > $3
		  AND a.used_at IS NULL
		  AND ($4 = 0 OR cn.connector_no = $4))`, tag, c.chargerID, g.clock.Now(), connectorNo).Scan(&ok)
	return ok, err
}

// OnDataTransfer: no vendor extension is supported yet.
func (v *v16) OnDataTransfer(key string, _ *core.DataTransferRequest) (conf *core.DataTransferConfirmation, err error) {
	defer v.recovered("DataTransfer", &err)
	_, _, end, err := v.begin(key, "DataTransfer")
	if err != nil {
		return nil, err
	}
	defer end()
	return core.NewDataTransferConfirmation(core.DataTransferStatusUnknownVendorId), nil
}

// Firmware status notifications are acknowledged (stored in charger_events);
// firmware management is not part of the first stretch.
func (v *v16) OnDiagnosticsStatusNotification(key string, _ *firmware.DiagnosticsStatusNotificationRequest) (conf *firmware.DiagnosticsStatusNotificationConfirmation, err error) {
	defer v.recovered("DiagnosticsStatusNotification", &err)
	_, _, end, err := v.begin(key, "DiagnosticsStatusNotification")
	if err != nil {
		return nil, err
	}
	defer end()
	return firmware.NewDiagnosticsStatusNotificationConfirmation(), nil
}

func (v *v16) OnFirmwareStatusNotification(key string, _ *firmware.FirmwareStatusNotificationRequest) (conf *firmware.FirmwareStatusNotificationConfirmation, err error) {
	defer v.recovered("FirmwareStatusNotification", &err)
	_, _, end, err := v.begin(key, "FirmwareStatusNotification")
	if err != nil {
		return nil, err
	}
	defer end()
	return firmware.NewFirmwareStatusNotificationConfirmation(), nil
}

// send encodes a command for OCPP 1.6.
func (v *v16) send(key string, cmd command, done func(status string, err error)) error {
	switch cmd.kind {
	case cmdRemoteStart:
		return v.cs.RemoteStartTransaction(key, func(r *core.RemoteStartTransactionConfirmation, err error) {
			done(statusOf(r, err, func() string { return string(r.Status) }))
		}, cmd.idTag, func(r *core.RemoteStartTransactionRequest) { n := cmd.connectorNo; r.ConnectorId = &n })
	case cmdRemoteStop:
		return v.cs.RemoteStopTransaction(key, func(r *core.RemoteStopTransactionConfirmation, err error) {
			done(statusOf(r, err, func() string { return string(r.Status) }))
		}, cmd.txID)
	case cmdChangeAvailability:
		t := core.AvailabilityTypeInoperative
		if cmd.available {
			t = core.AvailabilityTypeOperative
		}
		return v.cs.ChangeAvailability(key, func(r *core.ChangeAvailabilityConfirmation, err error) {
			done(statusOf(r, err, func() string { return string(r.Status) }))
		}, cmd.connectorNo, t)
	case cmdReset:
		t := core.ResetTypeSoft
		if cmd.hard {
			t = core.ResetTypeHard
		}
		return v.cs.Reset(key, func(r *core.ResetConfirmation, err error) {
			done(statusOf(r, err, func() string { return string(r.Status) }))
		}, t)
	}
	return fmt.Errorf("ocpp: unknown command %d", cmd.kind)
}

// statusOf reads a confirmation's status, or passes the error on.
func statusOf[T any](r *T, err error, status func() string) (string, error) {
	if err != nil {
		return "", err
	}
	if r == nil {
		return "", errors.New("ocpp: empty confirmation")
	}
	return strings.TrimSpace(status()), nil
}
