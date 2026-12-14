package stations

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/enebula/charge/internal/tariff"
)

// Service errors. A row outside the caller's scope is ErrNotFound, exactly
// like a row that does not exist, so no other tenant's ids leak.
var (
	ErrNotFound = errors.New("stations: not found")
	ErrConflict = errors.New("stations: already exists")
)

// ValidationError is a refused input; Field names the request field.
type ValidationError struct{ Field, Message string }

func (e *ValidationError) Error() string { return e.Message }

func invalid(field, format string, args ...any) error {
	return &ValidationError{Field: field, Message: field + " " + fmt.Sprintf(format, args...)}
}

// ConnectorType is a plug standard (connectors_type_valid).
type ConnectorType string

// The connector types.
const (
	ConnectorGBTAC   ConnectorType = "GBT_AC"
	ConnectorGBTDC   ConnectorType = "GBT_DC"
	ConnectorCCS2    ConnectorType = "CCS2"
	ConnectorType2   ConnectorType = "TYPE2"
	ConnectorCHAdeMO ConnectorType = "CHADEMO"
)

func (t ConnectorType) valid() bool {
	switch t {
	case ConnectorGBTAC, ConnectorGBTDC, ConnectorCCS2, ConnectorType2, ConnectorCHAdeMO:
		return true
	}
	return false
}

// Protocols a charger can speak (chargers_protocol_valid).
var protocols = map[string]bool{"ocpp1.6": true, "ocpp2.0.1": true, "simulator": true}

// Organization kinds (organizations_kind_valid).
var orgKinds = map[string]bool{"operator": true, "partner": true}

// Organization is an operator or a partner (a hotel: the property owner).
type Organization struct {
	ID        uuid.UUID         `json:"id"`
	Name      string            `json:"name"`
	Kind      string            `json:"kind"`
	City      string            `json:"city"`
	Enabled   bool              `json:"enabled"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
	Agreement *tariff.Agreement `json:"agreement,omitempty"` // only on registration
}

// OrganizationInput registers an organization, optionally with its first
// partner agreement (created in the same transaction).
type OrganizationInput struct {
	Name      string
	Kind      string
	City      string
	Agreement *tariff.AgreementInput
}

// OrganizationPatch changes an organization; nil fields are left alone.
type OrganizationPatch struct {
	Name    *string
	City    *string
	Enabled *bool
}

// Station is one charging site.
type Station struct {
	ID             uuid.UUID     `json:"id"`
	OrganizationID uuid.UUID     `json:"organization_id"`
	Name           string        `json:"name"`
	Address        string        `json:"address"`
	Description    string        `json:"description"`
	Lat            float64       `json:"lat"`
	Lng            float64       `json:"lng"`
	OpeningHours   *OpeningHours `json:"opening_hours"` // null: not given
	Amenities      []string      `json:"amenities"`
	Enabled        bool          `json:"enabled"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

// StationInput creates a station. Lat and Lng are required; OpeningHours is
// the raw JSON (validated by ParseOpeningHours); Enabled nil means true.
type StationInput struct {
	OrganizationID uuid.UUID
	Name           string
	Address        string
	Description    string
	Lat, Lng       *float64
	OpeningHours   json.RawMessage
	Amenities      []string
	Enabled        *bool
}

// StationPatch changes a station; nil fields are left alone. OpeningHours:
// absent leaves it, JSON null clears it. The organization never changes.
type StationPatch struct {
	Name         *string
	Address      *string
	Description  *string
	Lat, Lng     *float64
	OpeningHours json.RawMessage
	Amenities    *[]string
	Enabled      *bool
}

// StationFilter narrows ListStations (within the scope); zero means all.
type StationFilter struct{ OrganizationID uuid.UUID }

// Charger is one physical unit. Its OCPP password is never part of it.
type Charger struct {
	ID              uuid.UUID   `json:"id"`
	StationID       uuid.UUID   `json:"station_id"`
	Identity        string      `json:"identity"`
	Name            string      `json:"name"`
	Protocol        string      `json:"protocol"`
	IsSimulated     bool        `json:"is_simulated"`
	RatedKW         float64     `json:"rated_kw"`
	Enabled         bool        `json:"enabled"`
	Vendor          *string     `json:"vendor"`
	Model           *string     `json:"model"`
	SerialNumber    *string     `json:"serial_number"`
	FirmwareVersion *string     `json:"firmware_version"`
	LastBootAt      *time.Time  `json:"last_boot_at"`
	LastSeenAt      *time.Time  `json:"last_seen_at"`
	Connected       bool        `json:"connected"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
	Connectors      []Connector `json:"connectors"`
}

// ChargerInput registers a charger with its initial connectors.
type ChargerInput struct {
	StationID   uuid.UUID
	Identity    string
	Name        string
	Protocol    string // "" means ocpp1.6
	IsSimulated bool
	RatedKW     float64
	Enabled     *bool
	Connectors  []ConnectorInput
}

// ChargerPatch changes a charger; nil fields are left alone. The identity
// (the OCPP id, printed on the unit) and the station never change.
type ChargerPatch struct {
	Name        *string
	Protocol    *string
	IsSimulated *bool
	RatedKW     *float64
	Enabled     *bool
}

// ChargerFilter narrows ListChargers (within the scope); zero means all.
type ChargerFilter struct{ StationID uuid.UUID }

// Connector is one plug of a charger.
type Connector struct {
	ID              uuid.UUID     `json:"id"`
	ChargerID       uuid.UUID     `json:"charger_id"`
	ConnectorNo     int           `json:"connector_no"`
	Type            ConnectorType `json:"type"`
	MaxPowerKW      *float64      `json:"max_power_kw"`
	Enabled         bool          `json:"enabled"`
	OCPPStatus      *string       `json:"ocpp_status"`
	OCPPError       *string       `json:"ocpp_error"`
	StatusUpdatedAt *time.Time    `json:"status_updated_at"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`
}

// ConnectorInput adds a connector.
type ConnectorInput struct {
	ConnectorNo int           `json:"connector_no"`
	Type        ConnectorType `json:"type"`
	MaxPowerKW  *float64      `json:"max_power_kw"`
}

// ConnectorPatch changes a connector; nil fields are left alone.
type ConnectorPatch struct {
	Type       *ConnectorType
	MaxPowerKW *float64
	Enabled    *bool
}

// ConnectorFilter narrows ListConnectors (within the scope); zero means all.
type ConnectorFilter struct{ ChargerID uuid.UUID }
