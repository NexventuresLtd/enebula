package sessions

import (
	"time"

	"github.com/google/uuid"
)

// sessionView is the session resource (R85). It never carries the id_tag,
// idempotency key, hold, tariff internals beyond the unit price, or the
// OCPP transaction id.
type sessionView struct {
	ID          uuid.UUID     `json:"id"`
	State       State         `json:"state"`
	Connector   connectorView `json:"connector"`
	Station     stationView   `json:"station"`
	StartedAt   *time.Time    `json:"started_at"`
	StoppedAt   *time.Time    `json:"stopped_at"`
	DurationS   int64         `json:"duration_s"`
	EnergyWh    int64         `json:"energy_wh"`
	CostRWF     int64         `json:"cost_rwf"`
	PowerW      int64         `json:"power_w"`
	PricePerKWh int64         `json:"price_per_kwh_rwf"`
	Wallet      *walletView   `json:"wallet,omitempty"` // nil only in the staff form (Resource)
	StopReason  *string       `json:"stop_reason"`
	Stoppable   bool          `json:"stoppable"`
	ReceiptID   *uuid.UUID    `json:"receipt_id"`
	Simulated   bool          `json:"simulated"`
}

type connectorView struct {
	ID           uuid.UUID `json:"id"`
	ChargerLabel string    `json:"charger_label"`
	Number       int       `json:"number"`
	Type         string    `json:"type"`
}

type stationView struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type walletView struct {
	AvailableRWF int64 `json:"available_rwf"`
}

// view renders s at now with the owner's available balance.
func view(s Session, now time.Time, available int64) sessionView {
	v := sessionView{
		ID: s.ID, State: s.State,
		Connector:   connectorView{ID: s.ConnectorID, ChargerLabel: s.ChargerName, Number: s.ConnectorNo, Type: s.ConnectorType},
		Station:     stationView{ID: s.StationID, Name: s.StationName},
		StartedAt:   s.StartedAt,
		StoppedAt:   s.StoppedAt,
		EnergyWh:    s.EnergyWh,
		CostRWF:     s.CostRWF,
		PowerW:      s.PowerW,
		PricePerKWh: s.Tariff.SellPerKWh,
		Wallet:      &walletView{AvailableRWF: available},
		Stoppable:   s.State.Stoppable(),
		ReceiptID:   s.ReceiptID,
		Simulated:   s.Simulated,
	}
	if s.StopReason != "" {
		r := s.StopReason
		v.StopReason = &r
	}
	if s.StartedAt != nil {
		end := now
		if s.StoppedAt != nil {
			end = *s.StoppedAt
		}
		v.DurationS = max(int64(end.Sub(*s.StartedAt)/time.Second), 0)
	}
	return v
}
