package stations

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/geo"
	"github.com/enebula/charge/internal/tariff"
)

// CandidateCap bounds the stations one discovery request considers: at most
// this many (the nearest ones with a location, else the first by name)
// are loaded before the per-connector status and price filters run in Go.
// meta.total therefore never exceeds it. Rwanda's network is far below it;
// raise it (or move the filters into SQL) before it is not.
const CandidateCap = 500

// kigali is where opening hours are read (Rwanda has no daylight saving, so
// the fixed fallback is exact when the zone database is missing).
var kigali = func() *time.Location {
	if l, err := time.LoadLocation("Africa/Kigali"); err == nil {
		return l
	}
	return time.FixedZone("CAT", 2*60*60)
}()

// ConnectorCard is one connector as the public sees it: the mapped status,
// never the raw OCPP status, and the VAT-inclusive price per kWh (null when
// no tariff applies). ChargerLabel is the name staff gave the charger, so two
// chargers that both have a connector 1 can be told apart ("" when unnamed);
// it is never the OCPP identity.
type ConnectorCard struct {
	ID           uuid.UUID       `json:"id"`
	ChargerLabel string          `json:"charger_label"`
	Number       int             `json:"number"`
	Type         ConnectorType   `json:"type"`
	MaxPowerKW   float64         `json:"max_power_kw"`
	Status       ConnectorStatus `json:"status"`
	PricePerKWh  *int64          `json:"price_per_kwh"`
	Simulated    bool            `json:"simulated"`
}

// StationCard is one station as the public sees it. It carries no charger
// identities, credentials or internal flags, and nothing that promises when
// a busy connector frees up.
type StationCard struct {
	ID                   uuid.UUID       `json:"id"`
	Name                 string          `json:"name"`
	Address              string          `json:"address"`
	Lat                  float64         `json:"lat"`
	Lng                  float64         `json:"lng"`
	DistanceM            *int64          `json:"distance_m,omitempty"` // only when searched by location
	Operator             string          `json:"operator"`
	OpeningHours         *OpeningHours   `json:"opening_hours"`
	IsOpenNow            *bool           `json:"is_open_now"` // null: hours unknown
	Amenities            []string        `json:"amenities"`
	Photos               []string        `json:"photos"`
	Connectors           []ConnectorCard `json:"connectors"`
	AvailableConnectors  int             `json:"available_connectors"`
	MaxPowerKW           float64         `json:"max_power_kw"`
	ConnectorTypes       []ConnectorType `json:"connector_types"`
	ReservationAvailable bool            `json:"reservation_available"`
	StatusVerified       bool            `json:"status_verified"` // a charger of the station is connected and fresh
}

// DiscoveryQuery is a public search. Lat and Lng come together (the handler
// checks); RadiusKm applies only with them. The connector filters
// (ConnectorType, MinKW, MaxPrice, AvailableNow) must all hold on one
// connector of a station for the station to match.
type DiscoveryQuery struct {
	Lat, Lng      *float64
	RadiusKm      float64
	ConnectorType ConnectorType
	MinKW         *float64
	MaxPrice      *int64 // RWF per kWh, VAT-inclusive
	AvailableNow  bool
	Q             string // substring of name or address, case-insensitive
	Limit, Offset int
}

func (q DiscoveryQuery) hasConnectorFilter() bool {
	return q.ConnectorType != "" || q.MinKW != nil || q.MaxPrice != nil || q.AvailableNow
}

func (q DiscoveryQuery) connectorMatches(c ConnectorCard) bool {
	switch {
	case q.ConnectorType != "" && c.Type != q.ConnectorType,
		q.MinKW != nil && c.MaxPowerKW < *q.MinKW,
		q.MaxPrice != nil && (c.PricePerKWh == nil || *c.PricePerKWh > *q.MaxPrice),
		q.AvailableNow && c.Status != StatusAvailable:
		return false
	}
	return true
}

func (q DiscoveryQuery) stationMatches(st StationCard) bool {
	if !q.hasConnectorFilter() {
		return true
	}
	for _, c := range st.Connectors {
		if q.connectorMatches(c) {
			return true
		}
	}
	return false
}

// Discover runs a public search: enabled stations of enabled organizations,
// with their enabled connectors on enabled chargers. With a location the
// results are the stations within RadiusKm, nearest first, each with its
// distance; without one, by name. total counts the matches after every
// filter (at most CandidateCap).
func (s *Service) Discover(ctx context.Context, repo geo.Repo, q DiscoveryQuery, offlineAfter time.Duration) ([]StationCard, int, error) {
	now := s.clock.Now()
	var (
		rows []publicStation
		dist map[uuid.UUID]float64
		err  error
	)
	if q.Lat != nil && q.Lng != nil {
		hits, err := repo.Nearby(ctx, geo.NearbyQuery{
			Lat: *q.Lat, Lng: *q.Lng, RadiusKm: q.RadiusKm, Limit: CandidateCap, EnabledOnly: true,
		})
		if err != nil {
			return nil, 0, err
		}
		if len(hits) == 0 {
			return []StationCard{}, 0, nil
		}
		ids := make([]uuid.UUID, len(hits))
		dist = make(map[uuid.UUID]float64, len(hits))
		for i, h := range hits {
			ids[i] = h.StationID
			dist[h.StationID] = h.DistanceM
		}
		if rows, err = s.publicStations(ctx, ids, q.Q); err != nil {
			return nil, 0, err
		}
		rows = inOrder(rows, ids)
	} else if rows, err = s.publicStations(ctx, nil, q.Q); err != nil {
		return nil, 0, err
	}

	cards, err := s.buildCards(ctx, rows, now, offlineAfter)
	if err != nil {
		return nil, 0, err
	}
	// Prices cost a Resolve per connector: computed for every candidate
	// only when max_price filters on them, otherwise for the page alone.
	if q.MaxPrice != nil {
		if err := s.priceCards(ctx, cards, now); err != nil {
			return nil, 0, err
		}
	}
	matched := cards[:0]
	for _, c := range cards {
		if q.stationMatches(c) {
			matched = append(matched, c)
		}
	}
	total := len(matched)
	start := min(q.Offset, total)
	page := matched[start:min(start+q.Limit, total)]
	if q.MaxPrice == nil {
		if err := s.priceCards(ctx, page, now); err != nil {
			return nil, 0, err
		}
	}
	if dist != nil {
		for i := range page {
			d := int64(math.Round(dist[page[i].ID]))
			page[i].DistanceM = &d
		}
	}
	return page, total, nil
}

// PublicStation returns the public card of one enabled station
// (ErrNotFound otherwise, exactly like an unknown id).
func (s *Service) PublicStation(ctx context.Context, id uuid.UUID, offlineAfter time.Duration) (StationCard, error) {
	now := s.clock.Now()
	rows, err := s.publicStations(ctx, []uuid.UUID{id}, "")
	if err != nil {
		return StationCard{}, err
	}
	if len(rows) == 0 {
		return StationCard{}, ErrNotFound
	}
	cards, err := s.buildCards(ctx, rows, now, offlineAfter)
	if err != nil {
		return StationCard{}, err
	}
	if err := s.priceCards(ctx, cards, now); err != nil {
		return StationCard{}, err
	}
	return cards[0], nil
}

// PublicConnector returns the public card of one enabled connector and of
// its station (ErrNotFound when either is not public).
func (s *Service) PublicConnector(ctx context.Context, id uuid.UUID, offlineAfter time.Duration) (ConnectorCard, StationCard, error) {
	var stationID uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT ch.station_id FROM connectors cn JOIN chargers ch ON ch.id = cn.charger_id
		WHERE cn.id = $1 AND cn.enabled AND ch.enabled`, id).Scan(&stationID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ConnectorCard{}, StationCard{}, ErrNotFound
	}
	if err != nil {
		return ConnectorCard{}, StationCard{}, err
	}
	st, err := s.PublicStation(ctx, stationID, offlineAfter)
	if err != nil {
		return ConnectorCard{}, StationCard{}, err
	}
	for _, c := range st.Connectors {
		if c.ID == id {
			return c, st, nil
		}
	}
	return ConnectorCard{}, StationCard{}, ErrNotFound
}

// IsOpenAt reports whether a station with hours h is open at t, read in
// Africa/Kigali; nil when the hours are unknown.
func IsOpenAt(h *OpeningHours, t time.Time) *bool {
	if h == nil {
		return nil
	}
	open := h.Always
	if !open {
		lt := t.In(kigali)
		day := weekdays[(int(lt.Weekday())+6)%7] // time.Sunday is 0
		if d, ok := h.Days[day]; ok && !d.Closed {
			hm := lt.Format("15:04") // same-length HH:MM strings compare in time order; "24:00" is after all
			open = hm >= d.Open && hm < d.Close
		}
	}
	return &open
}

// publicStation is a station row as discovery reads it.
type publicStation struct {
	id        uuid.UUID
	name      string
	address   string
	lat, lng  float64
	hours     string
	amenities []string
	operator  string
}

// escapeLike escapes the LIKE wildcards and the escape character itself.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// publicStations loads enabled stations of enabled organizations, by name,
// at most CandidateCap: all of them, or those in ids (nil: no id filter),
// whose name or address contains text (case-insensitive; "" for any).
func (s *Service) publicStations(ctx context.Context, ids []uuid.UUID, text string) ([]publicStation, error) {
	args := []any{}
	where := "s.enabled AND o.enabled"
	if ids != nil {
		args = append(args, ids)
		where += fmt.Sprintf(" AND s.id = ANY($%d)", len(args))
	}
	if text != "" {
		args = append(args, "%"+escapeLike(text)+"%")
		n := len(args)
		where += fmt.Sprintf(` AND (s.name ILIKE $%d ESCAPE '\' OR s.address ILIKE $%d ESCAPE '\')`, n, n)
	}
	args = append(args, CandidateCap)
	rows, err := s.pool.Query(ctx, `
		SELECT s.id, s.name, s.address, s.lat, s.lng, s.opening_hours, s.amenities, o.name
		FROM stations s JOIN organizations o ON o.id = s.organization_id
		WHERE `+where+fmt.Sprintf(` ORDER BY s.name, s.id LIMIT $%d`, len(args)), args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (publicStation, error) {
		var p publicStation
		err := r.Scan(&p.id, &p.name, &p.address, &p.lat, &p.lng, &p.hours, &p.amenities, &p.operator)
		return p, err
	})
}

// inOrder sorts rows into the order of ids (the distance order).
func inOrder(rows []publicStation, ids []uuid.UUID) []publicStation {
	byID := make(map[uuid.UUID]publicStation, len(rows))
	for _, r := range rows {
		byID[r.id] = r
	}
	out := make([]publicStation, 0, len(rows))
	for _, id := range ids {
		if r, ok := byID[id]; ok {
			out = append(out, r)
		}
	}
	return out
}

// buildCards turns rows into cards with their connectors' live status.
func (s *Service) buildCards(ctx context.Context, rows []publicStation, now time.Time, offlineAfter time.Duration) ([]StationCard, error) {
	cards := make([]StationCard, len(rows))
	index := make(map[uuid.UUID]int, len(rows))
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		hours := decodeHours(r.hours)
		amenities := r.amenities
		if amenities == nil {
			amenities = []string{}
		}
		cards[i] = StationCard{
			ID: r.id, Name: r.name, Address: r.address, Lat: r.lat, Lng: r.lng, Operator: r.operator,
			OpeningHours: hours, IsOpenNow: IsOpenAt(hours, now), Amenities: amenities, Photos: []string{},
			Connectors: []ConnectorCard{}, ConnectorTypes: []ConnectorType{},
		}
		index[r.id] = i
		ids[i] = r.id
	}
	if len(rows) == 0 {
		return cards, nil
	}
	cs, err := s.pool.Query(ctx, `
		SELECT ch.station_id, ch.connected, ch.last_seen_at, ch.is_simulated, ch.rated_kw::float8, ch.name,
		       cn.id, cn.connector_no, cn.type, cn.max_power_kw::float8, coalesce(cn.ocpp_status, ''),
		       EXISTS (SELECT 1 FROM maintenance_records m
		               WHERE m.closed_at IS NULL AND m.charger_id = ch.id
		                 AND (m.connector_id IS NULL OR m.connector_id = cn.id))
		FROM connectors cn JOIN chargers ch ON ch.id = cn.charger_id
		WHERE ch.station_id = ANY($1) AND ch.enabled AND cn.enabled
		ORDER BY ch.station_id, ch.identity, cn.connector_no`, ids)
	if err != nil {
		return nil, err
	}
	defer cs.Close()
	for cs.Next() {
		var (
			stationID uuid.UUID
			ch        ChargerState
			lastSeen  *time.Time
			ratedKW   float64
			maxKW     *float64
			c         ConnectorCard
			state     = ConnectorState{Enabled: true} // the query keeps enabled rows only
		)
		if err := cs.Scan(&stationID, &ch.Connected, &lastSeen, &c.Simulated, &ratedKW, &c.ChargerLabel,
			&c.ID, &c.Number, &c.Type, &maxKW, &state.OCPPStatus, &state.MaintenanceOpen); err != nil {
			return nil, err
		}
		if lastSeen != nil {
			ch.LastSeen = *lastSeen
		}
		c.MaxPowerKW = ratedKW
		if maxKW != nil {
			c.MaxPowerKW = *maxKW
		}
		c.Status = EffectiveStatus(state, ch, now, offlineAfter)

		card := &cards[index[stationID]]
		card.Connectors = append(card.Connectors, c)
		if c.Status == StatusAvailable {
			card.AvailableConnectors++
		}
		card.MaxPowerKW = max(card.MaxPowerKW, c.MaxPowerKW)
		if !containsType(card.ConnectorTypes, c.Type) {
			card.ConnectorTypes = append(card.ConnectorTypes, c.Type)
		}
		if chargerFresh(ch, now, offlineAfter) {
			card.StatusVerified = true
		}
	}
	return cards, cs.Err()
}

func containsType(list []ConnectorType, t ConnectorType) bool {
	for _, x := range list {
		if x == t {
			return true
		}
	}
	return false
}

// priceCards fills each connector's price from tariff.Resolve at now; a
// connector without an active tariff keeps a nil price.
func (s *Service) priceCards(ctx context.Context, cards []StationCard, now time.Time) error {
	for i := range cards {
		for j := range cards[i].Connectors {
			c := &cards[i].Connectors[j]
			snap, err := tariff.Resolve(ctx, s.pool, c.ID, now)
			switch {
			case errors.Is(err, tariff.ErrNoTariff), errors.Is(err, tariff.ErrConnectorNotFound):
				c.PricePerKWh = nil
			case err != nil:
				return err
			default:
				price := snap.SellPerKWh
				c.PricePerKWh = &price
			}
		}
	}
	return nil
}
