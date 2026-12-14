package ocpp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lorenzodonini/ocpp-go/ocpp"
	"github.com/lorenzodonini/ocpp-go/ocppj"
)

type cmdKind int

const (
	cmdRemoteStart cmdKind = iota + 1
	cmdRemoteStop
	cmdChangeAvailability
	cmdReset
)

func (k cmdKind) action() string {
	switch k {
	case cmdRemoteStart:
		return "RemoteStartTransaction"
	case cmdRemoteStop:
		return "RemoteStopTransaction"
	case cmdChangeAvailability:
		return "ChangeAvailability"
	case cmdReset:
		return "Reset"
	}
	return "unknown"
}

// command is a CSMS-to-charger request, version neutral.
type command struct {
	kind        cmdKind
	connectorNo int
	idTag       string
	txID        int
	available   bool
	hard        bool
}

// Commands (RemoteStart, RemoteStop, ChangeAvailability, Reset) must not be
// called synchronously from a SessionSink callback for the same charger:
// from OnStatus/OnTransactionStarted/OnMeter/OnTransactionStopped they wait
// on a charger whose next inbound call is held up behind the callback (one
// at a time per connection); from OnConnected/OnDisconnected they run before
// the connection's loops start, so they only time out. Call them from your
// own goroutine after the callback returns. See SessionSink.

// RemoteStart asks the charger to start a transaction on connectorNo for
// idTag (RemoteStartTransaction). nil means Accepted: the transaction itself
// begins only when the charger sends StartTransaction. Not from a sink
// callback for the same charger (see above).
func (g *Gateway) RemoteStart(ctx context.Context, chargerID uuid.UUID, connectorNo int, idTag string) error {
	if connectorNo < 1 || idTag == "" || len(idTag) > 20 {
		return errors.New("ocpp: RemoteStart needs a connector number of 1 or more and an idTag of 1 to 20 characters")
	}
	return g.command(ctx, chargerID, command{kind: cmdRemoteStart, connectorNo: connectorNo, idTag: idTag})
}

// RemoteStop asks the charger to stop a transaction (RemoteStopTransaction).
// nil means Accepted: the transaction ends when StopTransaction arrives.
// Not from a sink callback for the same charger (see above).
func (g *Gateway) RemoteStop(ctx context.Context, chargerID uuid.UUID, ocppTxID int) error {
	return g.command(ctx, chargerID, command{kind: cmdRemoteStop, txID: ocppTxID})
}

// ChangeAvailability makes a connector (0: the whole charger) Operative or
// Inoperative. Scheduled (applied after the running transaction) is reported
// as ErrRejected, like any status other than Accepted. Not from a sink
// callback for the same charger (see above).
func (g *Gateway) ChangeAvailability(ctx context.Context, chargerID uuid.UUID, connectorNo int, available bool) error {
	if connectorNo < 0 {
		return errors.New("ocpp: ChangeAvailability needs a connector number of 0 or more")
	}
	return g.command(ctx, chargerID, command{kind: cmdChangeAvailability, connectorNo: connectorNo, available: available})
}

// Reset asks for a soft or hard reset. (Like every command: not from a sink
// callback for the same charger; see above.)
func (g *Gateway) Reset(ctx context.Context, chargerID uuid.UUID, hard bool) error {
	return g.command(ctx, chargerID, command{kind: cmdReset, hard: hard})
}

type cmdResult struct {
	status  string
	err     error
	sendErr bool
}

// command sends cmd to the charger's current connection and waits for the
// answer, at most cmdTimeout (or until ctx ends). Commands to one charger are
// serialised by the library's per-client queue: the next is sent only after
// the previous one was answered or timed out (its timeout is cmdTimeout too).
// The wait starts when the command is queued, so a command stuck behind an
// unanswered one can time out before it was sent. Every command and its
// outcome are stored in charger_events (direction out).
func (g *Gateway) command(ctx context.Context, chargerID uuid.UUID, cmd command) error {
	c := g.reg.current(chargerID)
	if c == nil {
		g.recordOutcome(ctx, chargerID, nil, cmd, "offline", "")
		return fmt.Errorf("%w: %s", ErrOffline, cmd.kind.action())
	}
	res := make(chan cmdResult, 1)
	// The library's send may block (its dispatcher channel); never past our timeout.
	go func() {
		if err := g.v.send(c.key, cmd, func(status string, err error) {
			select {
			case res <- cmdResult{status: status, err: err}:
			default:
			}
		}); err != nil {
			select {
			case res <- cmdResult{err: err, sendErr: true}:
			default:
			}
		}
	}()
	timer := time.NewTimer(g.cmdTimeout)
	defer timer.Stop()

	var r cmdResult
	select {
	case r = <-res:
	case <-timer.C:
		g.recordOutcome(ctx, chargerID, c, cmd, "timeout", "")
		return fmt.Errorf("%w: %s", ErrTimeout, cmd.kind.action())
	case <-ctx.Done():
		g.recordOutcome(ctx, chargerID, c, cmd, "timeout", "caller context ended")
		return fmt.Errorf("%w: %s: %v", ErrTimeout, cmd.kind.action(), ctx.Err())
	}

	switch {
	case r.err == nil && r.status == "Accepted":
		g.recordOutcome(ctx, chargerID, c, cmd, "accepted", r.status)
		return nil
	case r.err == nil:
		g.recordOutcome(ctx, chargerID, c, cmd, "rejected", r.status)
		return fmt.Errorf("%w: %s answered %s", ErrRejected, cmd.kind.action(), r.status)
	case r.sendErr || connectionGone(c) || isNotWritable(r.err):
		g.recordOutcome(ctx, chargerID, c, cmd, "offline", "")
		return fmt.Errorf("%w: %s", ErrOffline, cmd.kind.action())
	case isLibraryTimeout(r.err):
		g.recordOutcome(ctx, chargerID, c, cmd, "timeout", "")
		return fmt.Errorf("%w: %s", ErrTimeout, cmd.kind.action())
	default:
		code := errorCode(r.err)
		g.recordOutcome(ctx, chargerID, c, cmd, "rejected", code)
		return fmt.Errorf("%w: %s answered %s", ErrRejected, cmd.kind.action(), code)
	}
}

func connectionGone(c *conn) bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func isNotWritable(err error) bool {
	var oe *ocpp.Error
	return errors.As(err, &oe) && strings.Contains(oe.Description, errNotWritable.Error())
}

// isLibraryTimeout matches the dispatcher's own timeout ("Request timed out").
func isLibraryTimeout(err error) bool {
	var oe *ocpp.Error
	return errors.As(err, &oe) && oe.Code == ocppj.GenericError && strings.Contains(oe.Description, "timed out")
}

func errorCode(err error) string {
	var oe *ocpp.Error
	if errors.As(err, &oe) {
		return cleanText(string(oe.Code), maxActionLen)
	}
	return "error"
}

// recordOutcome stores a command's outcome as a charger_events row
// (direction out, no message type: it is the gateway's own record; the frames
// themselves are stored as they go). For an unconnected charger the identity
// and simulated flag come from the database (nothing is stored for an id
// that is not a charger).
func (g *Gateway) recordOutcome(ctx context.Context, chargerID uuid.UUID, c *conn, cmd command, outcome, detail string) {
	e := eventRow{chargerID: &chargerID, direction: "out", action: cmd.kind.action()}
	if c != nil {
		e.identity, e.simulated = c.identity, c.simulated
	} else {
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), redisTimeout)
		defer cancel()
		if err := g.pool.QueryRow(qctx, `SELECT identity, is_simulated FROM chargers WHERE id = $1`, chargerID).
			Scan(&e.identity, &e.simulated); err != nil {
			return
		}
	}
	p := map[string]any{"outcome": outcome}
	if detail != "" {
		p["status"] = detail
	}
	switch cmd.kind {
	case cmdRemoteStart, cmdChangeAvailability:
		p["connector_no"] = cmd.connectorNo
	case cmdRemoteStop:
		p["ocpp_tx_id"] = cmd.txID
	case cmdReset:
		p["hard"] = cmd.hard
	}
	e.payload = mustJSON(p)
	if g.events != nil {
		g.events.add(e)
	}
}
