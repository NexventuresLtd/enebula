package admin

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/stations"
)

// FleetCharger is a charger with its health: whether it is online (connected
// and heard from within OfflineAfter), its station, its active sessions and
// each connector's effective status. The OCPP password is never part of it.
type FleetCharger struct {
	stations.Charger
	StationName    string           `json:"station_name"`
	OrganizationID uuid.UUID        `json:"organization_id"`
	Online         bool             `json:"online"`
	ActiveSessions int              `json:"active_sessions"`
	Connectors     []FleetConnector `json:"connectors"`
}

// FleetConnector is a connector with the status a customer would see.
type FleetConnector struct {
	stations.Connector
	EffectiveStatus stations.ConnectorStatus `json:"effective_status"`
}

// connectorState is what EffectiveStatus needs, for one connector.
type connectorState struct {
	connectorID uuid.UUID
	conn        stations.ConnectorState
	charger     stations.ChargerState
}

// connectorStates loads the state of the connectors of chargerIDs (all
// connectors when chargerIDs is nil), in one query. Enabled covers the
// connector, its charger and its station; maintenance covers an open record on
// the connector or on the whole charger.
func connectorStates(ctx context.Context, q db.Querier, chargerIDs []uuid.UUID) (map[uuid.UUID]connectorState, error) {
	sql := `SELECT cn.id, coalesce(cn.ocpp_status, ''), cn.enabled AND ch.enabled AND s.enabled,
		       EXISTS (SELECT 1 FROM maintenance_records m WHERE m.closed_at IS NULL AND m.charger_id = ch.id
		               AND (m.connector_id IS NULL OR m.connector_id = cn.id)),
		       ch.connected, ch.last_seen_at
		FROM connectors cn JOIN chargers ch ON ch.id = cn.charger_id JOIN stations s ON s.id = ch.station_id`
	args := []any{}
	if chargerIDs != nil {
		sql += ` WHERE ch.id = ANY($1)`
		args = append(args, chargerIDs)
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]connectorState{}
	for rows.Next() {
		var (
			st       connectorState
			lastSeen *time.Time
		)
		if err := rows.Scan(&st.connectorID, &st.conn.OCPPStatus, &st.conn.Enabled, &st.conn.MaintenanceOpen,
			&st.charger.Connected, &lastSeen); err != nil {
			return nil, err
		}
		if lastSeen != nil {
			st.charger.LastSeen = *lastSeen
		}
		out[st.connectorID] = st
	}
	return out, rows.Err()
}

func (s *Service) effective(cs connectorState, now time.Time) stations.ConnectorStatus {
	return stations.EffectiveStatus(cs.conn, cs.charger, now, s.offlineAfter)
}

// fleet adds health to chargers already loaded (and scoped) by the stations
// service, with two queries whatever the number of chargers.
func (s *Service) fleet(ctx context.Context, chargers []stations.Charger) ([]FleetCharger, error) {
	out := make([]FleetCharger, len(chargers))
	if len(chargers) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, len(chargers))
	for i, c := range chargers {
		ids[i] = c.ID
	}
	type meta struct {
		station string
		org     uuid.UUID
		active  int
	}
	metas := map[uuid.UUID]meta{}
	rows, err := s.pool.Query(ctx, `
		SELECT ch.id, s.name, s.organization_id,
		       (SELECT count(*) FROM charging_sessions cs JOIN connectors cn ON cn.id = cs.connector_id
		        WHERE cn.charger_id = ch.id AND cs.state NOT IN `+finalStates+`)
		FROM chargers ch JOIN stations s ON s.id = ch.station_id WHERE ch.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var (
			id uuid.UUID
			m  meta
		)
		if err := rows.Scan(&id, &m.station, &m.org, &m.active); err != nil {
			rows.Close()
			return nil, err
		}
		metas[id] = m
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	states, err := connectorStates(ctx, s.pool, ids)
	if err != nil {
		return nil, err
	}
	now := s.clock.Now()
	for i, c := range chargers {
		m := metas[c.ID]
		fc := FleetCharger{Charger: c, StationName: m.station, OrganizationID: m.org, ActiveSessions: m.active,
			Connectors: make([]FleetConnector, len(c.Connectors))}
		if c.LastSeenAt != nil {
			fc.Online = c.Connected && now.Sub(*c.LastSeenAt) <= s.offlineAfter
		}
		for j, cn := range c.Connectors {
			fc.Connectors[j] = FleetConnector{Connector: cn, EffectiveStatus: stations.StatusUnavailable}
			if st, ok := states[cn.ID]; ok {
				fc.Connectors[j].EffectiveStatus = s.effective(st, now)
			}
		}
		out[i] = fc
	}
	return out, nil
}

func (s *Service) handleFleet(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	var f stations.ChargerFilter
	if v := c.Query("station_id"); v != "" {
		if f.StationID, err = uuid.Parse(v); err != nil {
			return invalid("station_id must be an id")
		}
	}
	list, total, err := s.stations.ListChargers(c.Context(), stations.ScopeFor(p), f, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	out, err := s.fleet(c.Context(), list)
	if err != nil {
		return err
	}
	return httpx.OK(c, out, pageMeta(total, page))
}

func (s *Service) handleFleetCharger(c fiber.Ctx) error {
	ch, err := s.scopedCharger(c)
	if err != nil {
		return err
	}
	out, err := s.fleet(c.Context(), []stations.Charger{ch})
	if err != nil {
		return err
	}
	return httpx.OK(c, out[0])
}

// scopedCharger loads the :id charger within the caller's scope: another
// organization's charger is 404, exactly like an unknown one.
func (s *Service) scopedCharger(c fiber.Ctx) (stations.Charger, error) {
	p, err := principal(c)
	if err != nil {
		return stations.Charger{}, err
	}
	id, err := pathID(c)
	if err != nil {
		return stations.Charger{}, err
	}
	ch, err := s.stations.GetCharger(c.Context(), stations.ScopeFor(p), id)
	if errors.Is(err, stations.ErrNotFound) {
		return stations.Charger{}, errNotFound
	}
	return ch, err
}

// activeSession is the session a remote stop ends.
type activeSession struct {
	id          uuid.UUID
	txID        *int
	connectorNo int
}

// activeSessions lists the charger's sessions that are not final, optionally
// on one connector.
func activeSessions(ctx context.Context, q db.Querier, chargerID uuid.UUID, connectorNo int) ([]activeSession, error) {
	rows, err := q.Query(ctx, `
		SELECT cs.id, cs.ocpp_tx_id, cn.connector_no
		FROM charging_sessions cs JOIN connectors cn ON cn.id = cs.connector_id
		WHERE cn.charger_id = $1 AND cs.state NOT IN `+finalStates+` AND ($2 = 0 OR cn.connector_no = $2)
		ORDER BY cs.created_at`, chargerID, connectorNo)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (activeSession, error) {
		var a activeSession
		err := r.Scan(&a.id, &a.txID, &a.connectorNo)
		return a, err
	})
}
