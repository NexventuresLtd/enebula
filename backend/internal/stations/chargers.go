package stations

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"regexp"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
)

// chargerIdentity is the OCPP charge-point id: 3 to 40 URL-safe characters,
// stricter than the column (which also allows ':' and up to 64).
var chargerIdentity = regexp.MustCompile(`^[A-Za-z0-9._-]{3,40}$`)

// passwordBytes of crypto/rand become a 43-character URL-safe password.
const passwordBytes = 32

// newPassword returns a fresh OCPP password and its bcrypt hash.
func (s *Service) newPassword() (plain string, hash []byte, err error) {
	b := make([]byte, passwordBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("stations: random password: %w", err)
	}
	plain = base64.RawURLEncoding.EncodeToString(b)
	hash, err = bcrypt.GenerateFromPassword([]byte(plain), s.cost)
	if err != nil {
		return "", nil, fmt.Errorf("stations: hash password: %w", err)
	}
	return plain, hash, nil
}

// checkPower: kilowatts are stored as numeric(7, 2), so anything below 0.01
// would round to 0 and violate the positive check.
func checkPower(field string, v float64) error {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < minKW || v > maxRatedKW {
		return invalid(field, "must be from %v to %v", minKW, maxRatedKW)
	}
	return nil
}

func checkConnector(field string, c ConnectorInput) error {
	if c.ConnectorNo < 1 || c.ConnectorNo > maxConnectorNo {
		return invalid(field+".connector_no", "must be from 1 to %d", maxConnectorNo)
	}
	if !c.Type.valid() {
		return invalid(field+".type", "must be GBT_AC, GBT_DC, CCS2, TYPE2 or CHADEMO")
	}
	if c.MaxPowerKW != nil {
		return checkPower(field+".max_power_kw", *c.MaxPowerKW)
	}
	return nil
}

const chargerColumns = `ch.id, ch.station_id, ch.identity, ch.name, ch.protocol, ch.is_simulated, ch.rated_kw::float8,
	ch.enabled, ch.vendor, ch.model, ch.serial_number, ch.firmware_version, ch.last_boot_at, ch.last_seen_at,
	ch.connected, ch.created_at, ch.updated_at`

func scanCharger(row pgx.Row) (Charger, error) {
	var c Charger
	err := row.Scan(&c.ID, &c.StationID, &c.Identity, &c.Name, &c.Protocol, &c.IsSimulated, &c.RatedKW,
		&c.Enabled, &c.Vendor, &c.Model, &c.SerialNumber, &c.FirmwareVersion, &c.LastBootAt, &c.LastSeenAt,
		&c.Connected, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Charger{}, ErrNotFound
	}
	c.CreatedAt, c.UpdatedAt = c.CreatedAt.UTC(), c.UpdatedAt.UTC()
	c.Connectors = []Connector{}
	return c, err
}

const connectorColumns = `cn.id, cn.charger_id, cn.connector_no, cn.type, cn.max_power_kw::float8, cn.enabled,
	cn.ocpp_status, cn.ocpp_error, cn.status_updated_at, cn.created_at, cn.updated_at`

func scanConnector(row pgx.Row) (Connector, error) {
	var c Connector
	err := row.Scan(&c.ID, &c.ChargerID, &c.ConnectorNo, &c.Type, &c.MaxPowerKW, &c.Enabled,
		&c.OCPPStatus, &c.OCPPError, &c.StatusUpdatedAt, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Connector{}, ErrNotFound
	}
	c.CreatedAt, c.UpdatedAt = c.CreatedAt.UTC(), c.UpdatedAt.UTC()
	return c, err
}

// connectorsOf loads the connectors of the given chargers, by connector_no.
func connectorsOf(ctx context.Context, q db.Querier, chargerIDs []uuid.UUID) (map[uuid.UUID][]Connector, error) {
	rows, err := q.Query(ctx, `SELECT `+connectorColumns+` FROM connectors cn
		WHERE cn.charger_id = ANY($1) ORDER BY cn.charger_id, cn.connector_no`, chargerIDs)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Connector, error) { return scanConnector(r) })
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]Connector{}
	for _, c := range list {
		out[c.ChargerID] = append(out[c.ChargerID], c)
	}
	return out, nil
}

func withConnectors(ctx context.Context, q db.Querier, chargers []Charger) error {
	if len(chargers) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(chargers))
	for i, c := range chargers {
		ids[i] = c.ID
	}
	m, err := connectorsOf(ctx, q, ids)
	if err != nil {
		return err
	}
	for i := range chargers {
		if cs := m[chargers[i].ID]; cs != nil {
			chargers[i].Connectors = cs
		}
	}
	return nil
}

// CreateCharger registers a charger at a station visible in sc, with its
// initial connectors and its OCPP credential, in one transaction. It returns
// the generated OCPP password: the only time it exists in plain text (only
// its bcrypt hash is stored). Callers show it once and never log it.
func (s *Service) CreateCharger(ctx context.Context, sc Scope, in ChargerInput) (Charger, string, error) {
	if !chargerIdentity.MatchString(in.Identity) {
		return Charger{}, "", invalid("identity", "must be 3 to 40 letters, digits, '.', '_' or '-'")
	}
	name, err := cleanText("name", in.Name)
	if err != nil {
		return Charger{}, "", err
	}
	if utf8.RuneCountInString(name) > maxNameLen {
		return Charger{}, "", invalid("name", "must be at most %d characters", maxNameLen)
	}
	protocol := in.Protocol
	if protocol == "" {
		protocol = "ocpp1.6"
	}
	if !protocols[protocol] {
		return Charger{}, "", invalid("protocol", "must be ocpp1.6, ocpp2.0.1 or simulator")
	}
	if err := checkPower("rated_kw", in.RatedKW); err != nil {
		return Charger{}, "", err
	}
	if len(in.Connectors) > maxConnectorsAt {
		return Charger{}, "", invalid("connectors", "can list at most %d connectors", maxConnectorsAt)
	}
	seen := map[int]bool{}
	for i, c := range in.Connectors {
		if err := checkConnector(fmt.Sprintf("connectors[%d]", i), c); err != nil {
			return Charger{}, "", err
		}
		if seen[c.ConnectorNo] {
			return Charger{}, "", invalid(fmt.Sprintf("connectors[%d].connector_no", i), "is listed twice")
		}
		seen[c.ConnectorNo] = true
	}
	if _, err := s.GetStation(ctx, sc, in.StationID); errors.Is(err, ErrNotFound) {
		return Charger{}, "", invalid("station_id", "does not match a station")
	} else if err != nil {
		return Charger{}, "", err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	plain, hash, err := s.newPassword()
	if err != nil {
		return Charger{}, "", err
	}

	var out Charger
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		c, err := scanCharger(tx.QueryRow(ctx, `
			INSERT INTO chargers AS ch (station_id, identity, name, protocol, is_simulated, rated_kw, enabled)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING `+chargerColumns,
			in.StationID, in.Identity, name, protocol, in.IsSimulated, in.RatedKW, enabled))
		if _, dup := db.IsUniqueViolation(err); dup {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO charger_credentials (charger_id, password_hash) VALUES ($1, $2)`,
			c.ID, string(hash)); err != nil {
			return err
		}
		for _, ci := range in.Connectors {
			cn, err := insertConnector(ctx, tx, c.ID, ci)
			if err != nil {
				return err
			}
			c.Connectors = append(c.Connectors, cn)
		}
		out = c
		return audit.Record(ctx, tx, "charger.create", "charger:"+c.ID.String(), map[string]any{
			"station_id": c.StationID, "identity": c.Identity, "protocol": c.Protocol, "connectors": len(c.Connectors)})
	})
	if err != nil {
		return Charger{}, "", err
	}
	return out, plain, nil
}

func insertConnector(ctx context.Context, q db.Querier, chargerID uuid.UUID, in ConnectorInput) (Connector, error) {
	c, err := scanConnector(q.QueryRow(ctx, `
		INSERT INTO connectors AS cn (charger_id, connector_no, type, max_power_kw)
		VALUES ($1, $2, $3, $4) RETURNING `+connectorColumns, chargerID, in.ConnectorNo, in.Type, in.MaxPowerKW))
	if _, dup := db.IsUniqueViolation(err); dup {
		return Connector{}, ErrConflict
	}
	return c, err
}

// chargerFrom is the FROM clause joining a charger to its station's
// organization, for scoping.
const chargerFrom = ` FROM chargers ch JOIN stations s ON s.id = ch.station_id `

// GetCharger returns a charger visible in sc, with its connectors.
func (s *Service) GetCharger(ctx context.Context, sc Scope, id uuid.UUID) (Charger, error) {
	args := []any{id}
	c, err := scanCharger(s.pool.QueryRow(ctx, `SELECT `+chargerColumns+chargerFrom+
		`WHERE ch.id = $1 AND `+sc.filter("s.organization_id", &args), args...))
	if err != nil {
		return Charger{}, err
	}
	list := []Charger{c}
	if err := withConnectors(ctx, s.pool, list); err != nil {
		return Charger{}, err
	}
	return list[0], nil
}

// FindChargerByIdentity returns the charger with an OCPP identity, visible in sc.
func (s *Service) FindChargerByIdentity(ctx context.Context, sc Scope, identity string) (Charger, error) {
	args := []any{identity}
	c, err := scanCharger(s.pool.QueryRow(ctx, `SELECT `+chargerColumns+chargerFrom+
		`WHERE ch.identity = $1 AND `+sc.filter("s.organization_id", &args), args...))
	if err != nil {
		return Charger{}, err
	}
	list := []Charger{c}
	if err := withConnectors(ctx, s.pool, list); err != nil {
		return Charger{}, err
	}
	return list[0], nil
}

// ListChargers pages through the chargers visible in sc, by identity.
func (s *Service) ListChargers(ctx context.Context, sc Scope, f ChargerFilter, limit, offset int) ([]Charger, int, error) {
	args := []any{}
	where := sc.filter("s.organization_id", &args)
	if f.StationID != uuid.Nil {
		args = append(args, f.StationID)
		where += fmt.Sprintf(" AND ch.station_id = $%d", len(args))
	}
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+chargerFrom+`WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, `SELECT `+chargerColumns+chargerFrom+`WHERE `+where+
		fmt.Sprintf(" ORDER BY ch.identity LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Charger, error) { return scanCharger(r) })
	if err != nil {
		return nil, 0, err
	}
	return out, total, withConnectors(ctx, s.pool, out)
}

// UpdateCharger changes a charger visible in sc. The identity and station
// never change; disabling is how a charger is retired.
func (s *Service) UpdateCharger(ctx context.Context, sc Scope, id uuid.UUID, p ChargerPatch) (Charger, error) {
	var name *string
	if p.Name != nil {
		n, err := cleanText("name", *p.Name)
		if err != nil {
			return Charger{}, err
		}
		if utf8.RuneCountInString(n) > maxNameLen {
			return Charger{}, invalid("name", "must be at most %d characters", maxNameLen)
		}
		name = &n
	}
	if p.Protocol != nil && !protocols[*p.Protocol] {
		return Charger{}, invalid("protocol", "must be ocpp1.6, ocpp2.0.1 or simulator")
	}
	if p.RatedKW != nil {
		if err := checkPower("rated_kw", *p.RatedKW); err != nil {
			return Charger{}, err
		}
	}
	args := []any{id, name, p.Protocol, p.IsSimulated, p.RatedKW, p.Enabled}
	err := s.audited(ctx, "charger.update", func(tx pgx.Tx) (string, any, error) {
		c, err := scanCharger(tx.QueryRow(ctx, `
		UPDATE chargers AS ch SET name = COALESCE($2, ch.name), protocol = COALESCE($3, ch.protocol),
			is_simulated = COALESCE($4, ch.is_simulated), rated_kw = COALESCE($5::numeric, ch.rated_kw),
			enabled = COALESCE($6, ch.enabled)
		FROM stations s
		WHERE ch.id = $1 AND s.id = ch.station_id AND `+sc.filter("s.organization_id", &args)+`
		RETURNING `+chargerColumns, args...))
		if err != nil {
			return "", nil, err
		}
		return "charger:" + id.String(), map[string]any{"fields": patched(map[string]bool{
			"name": p.Name != nil, "protocol": p.Protocol != nil, "is_simulated": p.IsSimulated != nil,
			"rated_kw": p.RatedKW != nil, "enabled": p.Enabled != nil}), "protocol": c.Protocol, "enabled": c.Enabled}, nil
	})
	if err != nil {
		return Charger{}, err
	}
	return s.GetCharger(ctx, sc, id)
}

// RotateCredentials replaces the OCPP password of a charger visible in sc
// and returns the new one, once; the old one stops working at once for new
// connections, and the OnCredentialsRotated hook (if set) drops a live one.
func (s *Service) RotateCredentials(ctx context.Context, sc Scope, id uuid.UUID) (string, error) {
	if _, err := s.GetCharger(ctx, sc, id); err != nil {
		return "", err
	}
	plain, hash, err := s.newPassword()
	if err != nil {
		return "", err
	}
	err = s.audited(ctx, "charger.credentials_rotate", func(tx pgx.Tx) (string, any, error) {
		if _, err := tx.Exec(ctx, `
		INSERT INTO charger_credentials (charger_id, password_hash) VALUES ($1, $2)
		ON CONFLICT (charger_id) DO UPDATE SET password_hash = EXCLUDED.password_hash`, id, string(hash)); err != nil {
			return "", nil, err
		}
		return "charger:" + id.String(), nil, nil
	})
	if err != nil {
		return "", err
	}
	if fn := s.onRotated.Load(); fn != nil {
		(*fn)(ctx, id)
	}
	return plain, nil
}

// VerifyChargerPassword reports whether password is the OCPP password of the
// charger with this identity. An unknown identity takes as long as a wrong
// password and answers false. It does not look at enabled: that is the
// gateway's decision.
func (s *Service) VerifyChargerPassword(ctx context.Context, identity, password string) (bool, error) {
	var hash string
	err := s.pool.QueryRow(ctx, `SELECT cc.password_hash FROM charger_credentials cc
		JOIN chargers ch ON ch.id = cc.charger_id WHERE ch.identity = $1`, identity).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(s.dummy, []byte(password))
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil, nil
}
