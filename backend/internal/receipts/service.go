// Package receipts issues the payment receipt of a completed charging session
// and serves it (JSON and PDF) to its customer.
//
// A receipt is a frozen copy: the station name, address, connector number,
// price and VAT rate are copied from the session when it settles, so renaming
// a station or changing a tariff later never alters it. It is a payment
// receipt for a prepaid-wallet charge and NOT an EBM/RRA fiscal invoice
// (fiscal_status is always "not_ebm").
//
// Money rules. Totals are whole RWF taken from the wallet ledger: the amount
// actually charged to the wallet for the session (the billed ticks plus the
// settlement), never recomputed from energy and price. When a hold could not
// cover the whole cost (unbilled shortfall) the receipt shows what was
// charged. Prices are VAT-inclusive, so with the tariff snapshot's rate bps
//
//	subtotal = round-half-up(total * 10000 / (10000 + bps))
//	vat      = total - subtotal
//
// in integer arithmetic; a snapshot without VAT gives bps 0 and vat 0.
package receipts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/phone"
	"github.com/enebula/charge/internal/stations"
	"github.com/enebula/charge/internal/tariff"
)

// Fixed contract values.
const (
	// FiscalStatus is on every receipt: the platform does not issue EBM invoices.
	FiscalStatus = "not_ebm"
	// PaymentMethod is the only way a session is paid.
	PaymentMethod = "Prepaid wallet"
)

// ErrNotFound: no such receipt for this caller (also for someone else's).
var ErrNotFound = errors.New("receipts: receipt not found")

// maxTotalRWF bounds a total so the VAT arithmetic cannot overflow int64.
const maxTotalRWF = math.MaxInt64 / 20000

// kigali is where receipt years and printed times are read (no daylight
// saving, so the fixed fallback is exact).
var kigali = func() *time.Location {
	if l, err := time.LoadLocation("Africa/Kigali"); err == nil {
		return l
	}
	return time.FixedZone("CAT", 2*60*60)
}()

// Receipt is the receipt resource (R85).
type Receipt struct {
	ID        uuid.UUID `json:"id"`
	Number    string    `json:"number"`
	SessionID uuid.UUID `json:"session_id"`
	Customer  struct {
		PhoneMasked string `json:"phone_masked"`
	} `json:"customer"`
	Station struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"station"`
	Connector struct {
		Number int `json:"number"`
	} `json:"connector"`
	StartedAt        time.Time `json:"started_at"`
	EndedAt          time.Time `json:"ended_at"`
	DurationS        int64     `json:"duration_s"`
	EnergyWh         int64     `json:"energy_wh"`
	UnitPriceRWFKWh  int64     `json:"unit_price_rwf_kwh"`
	SubtotalRWF      int64     `json:"subtotal_rwf"`
	VATRWF           int64     `json:"vat_rwf"`
	VATBps           int       `json:"vat_bps"`
	TotalRWF         int64     `json:"total_rwf"`
	PaymentReference string    `json:"payment_reference"`
	PaymentMethod    string    `json:"payment_method"`
	FiscalStatus     string    `json:"fiscal_status"`
	Simulated        bool      `json:"simulated"`
}

// Options configure a Service.
type Options struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock // defaults to clock.Real
}

// Service issues and reads receipts. It implements sessions.ReceiptIssuer.
type Service struct {
	pool  *pgxpool.Pool
	clock clock.Clock
}

// NewService builds a Service.
func NewService(o Options) (*Service, error) {
	if o.Pool == nil {
		return nil, errors.New("receipts: Options.Pool is required")
	}
	if o.Clock == nil {
		o.Clock = clock.Real
	}
	return &Service{pool: o.Pool, clock: o.Clock}, nil
}

// SplitVAT splits a VAT-inclusive total into its subtotal and VAT, in integer
// arithmetic: subtotal = round-half-up(total*10000/(10000+bps)).
func SplitVAT(total int64, bps int) (subtotal, vat int64, err error) {
	if total < 0 || total > maxTotalRWF {
		return 0, 0, fmt.Errorf("receipts: total %d RWF is out of range", total)
	}
	if bps < 0 || bps > 10000 {
		return 0, 0, fmt.Errorf("receipts: VAT rate %d bps is out of range", bps)
	}
	d := int64(10000 + bps)
	subtotal = (total*20000 + d) / (2 * d)
	return subtotal, total - subtotal, nil
}

// Issue creates the receipt of a completed session inside the settlement
// transaction tx. It is idempotent: a session has at most one receipt, and a
// second call changes nothing. A failure must roll the settlement back, so
// every error is returned.
func (s *Service) Issue(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) error {
	var (
		userID, connectorID, stationID uuid.UUID
		state                          string
		energyWh                       int64
		snapRaw                        []byte
		simulated                      bool
		startedAt, stoppedAt           *time.Time
		settlementEntry                *int64
		connNo                         int
		stationName, stationAddr       string
		userPhone                      *string
	)
	// The session row lock serialises concurrent issuers of one session (the
	// settlement already holds it), so no receipt number is spent for nothing.
	err := tx.QueryRow(ctx, `
		SELECT cs.user_id, cs.connector_id, cs.state, cs.energy_wh, cs.tariff_snapshot, cs.simulated,
		       cs.started_at, cs.stopped_at, cs.settlement_entry_id,
		       cn.connector_no, st.id, st.name, st.address, u.phone
		FROM charging_sessions cs
		JOIN connectors cn ON cn.id = cs.connector_id
		JOIN chargers ch ON ch.id = cn.charger_id
		JOIN stations st ON st.id = ch.station_id
		JOIN users u ON u.id = cs.user_id
		WHERE cs.id = $1
		FOR UPDATE OF cs`, sessionID).Scan(&userID, &connectorID, &state, &energyWh, &snapRaw, &simulated,
		&startedAt, &stoppedAt, &settlementEntry, &connNo, &stationID, &stationName, &stationAddr, &userPhone)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("receipts: session %s not found", sessionID)
	}
	if err != nil {
		return fmt.Errorf("receipts: reading session %s: %w", sessionID, err)
	}
	var existing uuid.UUID
	switch err := tx.QueryRow(ctx, `SELECT id FROM receipts WHERE session_id = $1`, sessionID).Scan(&existing); {
	case err == nil:
		return nil
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("receipts: looking for the receipt of %s: %w", sessionID, err)
	}
	if state != "completed" {
		return fmt.Errorf("receipts: session %s is %s, not completed", sessionID, state)
	}
	if startedAt == nil || stoppedAt == nil {
		return fmt.Errorf("receipts: completed session %s has no start or stop time", sessionID)
	}
	var snap tariff.Snapshot
	if err := json.Unmarshal(snapRaw, &snap); err != nil {
		return fmt.Errorf("receipts: reading the tariff snapshot of %s: %w", sessionID, err)
	}
	// What the wallet was actually charged: the net of the session's ledger
	// entries (ticks, settlement, any reversal).
	var total int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(-sum(amount), 0)::bigint FROM wallet_ledger_entries WHERE session_id = $1`,
		sessionID).Scan(&total); err != nil {
		return fmt.Errorf("receipts: summing the ledger of %s: %w", sessionID, err)
	}
	subtotal, vat, err := SplitVAT(total, int(snap.VATBps))
	if err != nil {
		return fmt.Errorf("receipts: session %s: %w", sessionID, err)
	}
	ref := "WLT-NONE" // nothing was charged: no ledger entry to point at
	if settlementEntry != nil {
		ref = fmt.Sprintf("WLT-%d", *settlementEntry)
	}
	masked := ""
	if userPhone != nil {
		masked = phone.Mask(*userPhone)
	}
	issued := s.clock.Now().UTC()
	var counter int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO receipt_counters (year, last_value) VALUES ($1, 1)
		ON CONFLICT (year) DO UPDATE SET last_value = receipt_counters.last_value + 1
		RETURNING last_value`, issued.In(kigali).Year()).Scan(&counter); err != nil {
		return fmt.Errorf("receipts: taking a receipt number: %w", err)
	}
	number := fmt.Sprintf("ENB-%d-%06d", issued.In(kigali).Year(), counter)
	duration := max(int64(stoppedAt.Sub(*startedAt)/time.Second), 0)
	// ON CONFLICT DO NOTHING: should another issuer have won, its receipt stands.
	if _, err := tx.Exec(ctx, `
		INSERT INTO receipts (number, session_id, user_id, station_id, connector_id, station_name, station_address,
			connector_label, connector_no, started_at, stopped_at, energy_wh, duration_seconds, unit_price_per_kwh,
			vat_bps, vat_rwf, subtotal_rwf, total_rwf, payment_reference, settlement_entry_id,
			customer_phone_masked, simulated, issued_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23)
		ON CONFLICT (session_id) DO NOTHING`,
		number, sessionID, userID, stationID, connectorID, stationName, stationAddr,
		fmt.Sprintf("#%d", connNo), connNo, startedAt.UTC(), stoppedAt.UTC(), energyWh, duration, snap.SellPerKWh,
		int(snap.VATBps), vat, subtotal, total, ref, settlementEntry, masked, simulated, issued); err != nil {
		return fmt.Errorf("receipts: issuing the receipt of %s: %w", sessionID, err)
	}
	return nil
}

const receiptColumns = `r.id, r.number, r.session_id, r.customer_phone_masked, r.station_name, r.station_address,
	r.connector_no, r.started_at, r.stopped_at, r.duration_seconds, r.energy_wh, r.unit_price_per_kwh,
	r.subtotal_rwf, r.vat_rwf, r.vat_bps, r.total_rwf, r.payment_reference, r.payment_method, r.simulated`

func scanReceipt(row pgx.Row) (Receipt, error) {
	var r Receipt
	err := row.Scan(&r.ID, &r.Number, &r.SessionID, &r.Customer.PhoneMasked, &r.Station.Name, &r.Station.Address,
		&r.Connector.Number, &r.StartedAt, &r.EndedAt, &r.DurationS, &r.EnergyWh, &r.UnitPriceRWFKWh,
		&r.SubtotalRWF, &r.VATRWF, &r.VATBps, &r.TotalRWF, &r.PaymentReference, &r.PaymentMethod, &r.Simulated)
	if errors.Is(err, pgx.ErrNoRows) {
		return Receipt{}, ErrNotFound
	}
	if err != nil {
		return Receipt{}, fmt.Errorf("receipts: reading receipt: %w", err)
	}
	r.StartedAt, r.EndedAt = r.StartedAt.UTC(), r.EndedAt.UTC()
	r.FiscalStatus = FiscalStatus
	return r, nil
}

// Get returns the customer's own receipt; someone else's is ErrNotFound.
func (s *Service) Get(ctx context.Context, userID, id uuid.UUID) (Receipt, error) {
	return scanReceipt(s.pool.QueryRow(ctx, `SELECT `+receiptColumns+` FROM receipts r
		WHERE r.id = $1 AND r.user_id = $2`, id, userID))
}

// List returns the customer's receipts, newest first, and how many exist.
func (s *Service) List(ctx context.Context, userID uuid.UUID, limit, offset int) ([]Receipt, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM receipts WHERE user_id = $1`, userID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("receipts: counting receipts: %w", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+receiptColumns+` FROM receipts r WHERE r.user_id = $1
		ORDER BY r.issued_at DESC, r.id DESC LIMIT $2 OFFSET $3`, userID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("receipts: listing receipts: %w", err)
	}
	defer rows.Close()
	out := []Receipt{}
	for rows.Next() {
		r, err := scanReceipt(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("receipts: listing receipts: %w", err)
	}
	return out, total, nil
}

// GetInScope returns a receipt for staff: only when its station belongs to an
// organization the scope sees, otherwise ErrNotFound. The admin endpoints
// (Task 18) call it after checking the caller's permission.
func (s *Service) GetInScope(ctx context.Context, scope stations.Scope, id uuid.UUID) (Receipt, error) {
	if scope.None() {
		return Receipt{}, ErrNotFound
	}
	q := `SELECT ` + receiptColumns + ` FROM receipts r JOIN stations st ON st.id = r.station_id WHERE r.id = $1`
	args := []any{id}
	if org, ok := scope.Org(); ok {
		q += ` AND st.organization_id = $2`
		args = append(args, org)
	}
	return scanReceipt(s.pool.QueryRow(ctx, q, args...))
}
