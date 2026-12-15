package realtime

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/ocpp"
	"github.com/enebula/charge/internal/payments"
	"github.com/enebula/charge/internal/sessions"
	"github.com/enebula/charge/internal/stations"
)

// ScopedPublisher is a Publisher that can send a limited form of an event to
// subscribers holding GrantLimited (*Hub).
type ScopedPublisher interface {
	Publisher
	PublishScoped(ctx context.Context, topic, typ string, full, limited any) error
}

// SessionSource renders a session resource: for its owner and for staff
// (*sessions.Service).
type SessionSource interface {
	Resource(ctx context.Context, id uuid.UUID) (forOwner, forStaff any, err error)
}

// ConnectorSource renders the public status of a charger's connectors
// (connectorNo 0: all of them).
type ConnectorSource interface {
	ConnectorStatuses(ctx context.Context, chargerID uuid.UUID, connectorNo int) ([]ConnectorStatus, error)
}

// ConnectorStatus is connector.status's data on station:<id>: the connector
// as the public connector card shows it (stations.ConnectorCard), with its
// station. Nothing private: no charger identity, no customer.
type ConnectorStatus struct {
	ConnectorID    uuid.UUID                `json:"connector_id"`
	StationID      uuid.UUID                `json:"station_id"`
	Status         stations.ConnectorStatus `json:"status"`
	Number         int                      `json:"number"`
	Type           stations.ConnectorType   `json:"type"`
	MaxPowerKW     float64                  `json:"max_power_kw"`
	PricePerKWh    *int64                   `json:"price_per_kwh"`
	Simulated      bool                     `json:"simulated"`
	StatusVerified bool                     `json:"status_verified"` // the station's: a charger is connected and fresh
}

// Bridge turns the producers' change notices into events: the sessions
// service's OnChange, the payments service's OnStatusChange and the OCPP
// gateway's sink calls. Every method returns at once.
type Bridge struct {
	pub        ScopedPublisher
	relay      *Relay
	sessions   SessionSource
	connectors ConnectorSource
}

// NewBridge builds a bridge. The relay must be running (Relay.Run).
func NewBridge(pub ScopedPublisher, relay *Relay, ss SessionSource, cs ConnectorSource) *Bridge {
	return &Bridge{pub: pub, relay: relay, sessions: ss, connectors: cs}
}

// SessionChanged queues session.updated for session id (sessions.Options.OnChange).
func (b *Bridge) SessionChanged(id uuid.UUID) {
	b.relay.Notify("session:"+id.String(), func(ctx context.Context) error {
		owner, staff, err := b.sessions.Resource(ctx, id)
		if errors.Is(err, sessions.ErrSessionNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("session resource: %w", err)
		}
		return b.pub.PublishScoped(ctx, SessionTopic(id), TypeSessionUpdated, owner, staff)
	})
}

// PaymentChanged publishes payment.updated on the owner's user:<id>
// (payments.Options.OnStatusChange). The row is the committed one, so it is
// rendered at once, without a read.
func (b *Bridge) PaymentChanged(p payments.Payment) {
	_ = b.pub.Publish(context.Background(), UserTopic(p.UserID), TypePaymentUpdated, payments.Resource(p))
}

// ConnectorChanged queues connector.status for a charger's connector
// (connectorNo 0: every connector of the charger).
func (b *Bridge) ConnectorChanged(chargerID uuid.UUID, connectorNo int) {
	b.relay.Notify("connector:"+chargerID.String()+":"+strconv.Itoa(connectorNo), func(ctx context.Context) error {
		list, err := b.connectors.ConnectorStatuses(ctx, chargerID, connectorNo)
		if err != nil {
			return fmt.Errorf("connector status: %w", err)
		}
		for _, cs := range list {
			if err := b.pub.Publish(ctx, StationTopic(cs.StationID), TypeConnectorStatus, cs); err != nil {
				return err
			}
		}
		return nil
	})
}

// Sink wraps the gateway's session sink: every call goes to next first, then
// the charger's connectors are announced. The gateway calls its sink only
// after committing its own record (connectors.ocpp_status,
// chargers.connected), so the status read afterwards is the new one.
func (b *Bridge) Sink(next ocpp.SessionSink) ocpp.SessionSink {
	if next == nil {
		next = ocpp.NoopSink{}
	}
	return connectorSink{SessionSink: next, b: b}
}

type connectorSink struct {
	ocpp.SessionSink
	b *Bridge
}

func (s connectorSink) OnConnected(ctx context.Context, chargerID uuid.UUID) error {
	defer s.b.ConnectorChanged(chargerID, 0)
	return s.SessionSink.OnConnected(ctx, chargerID)
}

func (s connectorSink) OnDisconnected(ctx context.Context, chargerID uuid.UUID) error {
	defer s.b.ConnectorChanged(chargerID, 0)
	return s.SessionSink.OnDisconnected(ctx, chargerID)
}

func (s connectorSink) OnStatus(ctx context.Context, chargerID uuid.UUID, connectorNo int, status, errCode string, at time.Time) error {
	defer s.b.ConnectorChanged(chargerID, connectorNo)
	return s.SessionSink.OnStatus(ctx, chargerID, connectorNo, status, errCode, at)
}

// DBAccess is the production Access.
type DBAccess struct {
	Identity     *identity.Service
	Sessions     *sessions.Service
	Stations     *stations.Service
	OfflineAfter time.Duration
}

// Principal reads the user's current principal (identity.Service.PrincipalOf).
func (a DBAccess) Principal(ctx context.Context, userID uuid.UUID) (identity.Principal, error) {
	return a.Identity.PrincipalOf(ctx, userID)
}

// Session: the owner gets the full resource, in-scope staff with
// chargers:read the limited one (sessions.Service.Watch).
func (a DBAccess) Session(ctx context.Context, p identity.Principal, id uuid.UUID) (Grant, error) {
	w, err := a.Sessions.Watch(ctx, p, id)
	switch {
	case err != nil:
		return GrantNone, err
	case w == sessions.WatchOwner:
		return GrantFull, nil
	case w == sessions.WatchStaff:
		return GrantLimited, nil
	}
	return GrantNone, nil
}

// Station: any enabled (public) station.
func (a DBAccess) Station(ctx context.Context, id uuid.UUID) (bool, error) {
	_, err := a.Stations.PublicStation(ctx, id, a.OfflineAfter)
	if errors.Is(err, stations.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// StationConnectors is the production ConnectorSource: the public station
// card (stations.Service.PublicStation), so the status is exactly the one
// GET /stations/:id shows.
type StationConnectors struct {
	Pool         *pgxpool.Pool
	Stations     *stations.Service
	OfflineAfter time.Duration
}

// ConnectorStatuses renders a charger's connectors (connectorNo 0: all) that
// the public can see; disabled ones are left out.
func (s StationConnectors) ConnectorStatuses(ctx context.Context, chargerID uuid.UUID, connectorNo int) ([]ConnectorStatus, error) {
	rows, err := s.Pool.Query(ctx, `SELECT cn.id, ch.station_id FROM connectors cn JOIN chargers ch ON ch.id = cn.charger_id
		WHERE cn.charger_id = $1 AND ($2 = 0 OR cn.connector_no = $2) ORDER BY cn.connector_no`, chargerID, connectorNo)
	if err != nil {
		return nil, err
	}
	type pair struct{ connector, station uuid.UUID }
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (pair, error) {
		var p pair
		return p, r.Scan(&p.connector, &p.station)
	})
	if err != nil || len(list) == 0 {
		return nil, err
	}
	// One charger is on one station.
	card, err := s.Stations.PublicStation(ctx, list[0].station, s.OfflineAfter)
	if errors.Is(err, stations.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	want := map[uuid.UUID]bool{}
	for _, p := range list {
		want[p.connector] = true
	}
	var out []ConnectorStatus
	for _, c := range card.Connectors {
		if want[c.ID] {
			out = append(out, ConnectorStatus{ConnectorID: c.ID, StationID: card.ID, Status: c.Status, Number: c.Number,
				Type: c.Type, MaxPowerKW: c.MaxPowerKW, PricePerKWh: c.PricePerKWh, Simulated: c.Simulated,
				StatusVerified: card.StatusVerified})
		}
	}
	return out, nil
}
