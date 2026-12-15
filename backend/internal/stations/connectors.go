package stations

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// connectorFrom joins a connector to its organization, for scoping.
const connectorFrom = ` FROM connectors cn JOIN chargers ch ON ch.id = cn.charger_id JOIN stations s ON s.id = ch.station_id `

// AddConnector adds a connector to a charger visible in sc.
func (s *Service) AddConnector(ctx context.Context, sc Scope, chargerID uuid.UUID, in ConnectorInput) (Connector, error) {
	if err := checkConnector("connector", in); err != nil {
		return Connector{}, stripPrefix(err)
	}
	if _, err := s.GetCharger(ctx, sc, chargerID); errors.Is(err, ErrNotFound) {
		return Connector{}, invalid("charger_id", "does not match a charger")
	} else if err != nil {
		return Connector{}, err
	}
	var cn Connector
	err := s.audited(ctx, "connector.create", func(tx pgx.Tx) (string, any, error) {
		var err error
		if cn, err = insertConnector(ctx, tx, chargerID, in); err != nil {
			return "", nil, err
		}
		return "connector:" + cn.ID.String(), map[string]any{"charger_id": chargerID, "connector_no": cn.ConnectorNo,
			"type": cn.Type}, nil
	})
	if err != nil {
		return Connector{}, err
	}
	return cn, nil
}

// stripPrefix turns "connector.type ..." into "type ..." for the single
// connector endpoints.
func stripPrefix(err error) error {
	var ve *ValidationError
	if errors.As(err, &ve) {
		return &ValidationError{Field: strings.TrimPrefix(ve.Field, "connector."),
			Message: strings.TrimPrefix(ve.Message, "connector.")}
	}
	return err
}

// GetConnector returns a connector visible in sc.
func (s *Service) GetConnector(ctx context.Context, sc Scope, id uuid.UUID) (Connector, error) {
	args := []any{id}
	return scanConnector(s.pool.QueryRow(ctx, `SELECT `+connectorColumns+connectorFrom+
		`WHERE cn.id = $1 AND `+sc.filter("s.organization_id", &args), args...))
}

// ListConnectors pages through the connectors visible in sc.
func (s *Service) ListConnectors(ctx context.Context, sc Scope, f ConnectorFilter, limit, offset int) ([]Connector, int, error) {
	args := []any{}
	where := sc.filter("s.organization_id", &args)
	if f.ChargerID != uuid.Nil {
		args = append(args, f.ChargerID)
		where += fmt.Sprintf(" AND cn.charger_id = $%d", len(args))
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+connectorFrom+`WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, `SELECT `+connectorColumns+connectorFrom+`WHERE `+where+
		fmt.Sprintf(" ORDER BY ch.identity, cn.connector_no LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Connector, error) { return scanConnector(r) })
	return out, total, err
}

// UpdateConnector changes a connector visible in sc; disabling retires it.
func (s *Service) UpdateConnector(ctx context.Context, sc Scope, id uuid.UUID, p ConnectorPatch) (Connector, error) {
	if p.Type != nil && !p.Type.valid() {
		return Connector{}, invalid("type", "must be GBT_AC, GBT_DC, CCS2, TYPE2 or CHADEMO")
	}
	if p.MaxPowerKW != nil {
		if err := checkPower("max_power_kw", *p.MaxPowerKW); err != nil {
			return Connector{}, err
		}
	}
	args := []any{id, p.Type, p.MaxPowerKW, p.Enabled}
	var cn Connector
	err := s.audited(ctx, "connector.update", func(tx pgx.Tx) (string, any, error) {
		var err error
		cn, err = scanConnector(tx.QueryRow(ctx, `
		UPDATE connectors AS cn SET type = COALESCE($2, cn.type), max_power_kw = COALESCE($3::numeric, cn.max_power_kw),
			enabled = COALESCE($4, cn.enabled)
		FROM chargers ch JOIN stations s ON s.id = ch.station_id
		WHERE cn.id = $1 AND ch.id = cn.charger_id AND `+sc.filter("s.organization_id", &args)+`
		RETURNING `+connectorColumns, args...))
		if err != nil {
			return "", nil, err
		}
		return "connector:" + id.String(), map[string]any{"fields": patched(map[string]bool{
			"type": p.Type != nil, "max_power_kw": p.MaxPowerKW != nil, "enabled": p.Enabled != nil}), "enabled": cn.Enabled}, nil
	})
	if err != nil {
		return Connector{}, err
	}
	return cn, nil
}
