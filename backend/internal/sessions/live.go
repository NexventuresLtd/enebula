package sessions

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/wallet"
)

// changed tells OnChange that session id changed; it is called only after
// the change committed. A panicking listener is recovered: it must never
// disturb the session's own work.
func (s *Service) changed(id uuid.UUID) {
	if s.onChng == nil || id == uuid.Nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.log.Error().Str("session_id", id.String()).Msg("sessions: change listener panicked; recovered")
		}
	}()
	s.onChng(id)
}

// changedIf is changed after a transaction that may have changed id: when
// it committed (err == nil). A listener told of a session that did not
// actually change just sends the same resource again.
func (s *Service) changedIf(id uuid.UUID, err error) {
	if err == nil {
		s.changed(id)
	}
}

// WatchAccess is how a principal may follow a session live.
type WatchAccess int

// The access levels.
const (
	// WatchNone: not at all (also for an unknown session).
	WatchNone WatchAccess = iota
	// WatchStaff: staff holding chargers:read whose scope covers the
	// session's station; they get the resource without the owner's wallet.
	WatchStaff
	// WatchOwner: the session's customer; the full resource.
	WatchOwner
)

// Watch decides p's access to session id (Task 16, the realtime
// session:<id> topic). The staff rule is Stop's scope rule (Actor.may,
// stations.ScopeFor) with chargers:read instead of chargers:control.
func (s *Service) Watch(ctx context.Context, p identity.Principal, id uuid.UUID) (WatchAccess, error) {
	var owner, org uuid.UUID
	err := s.pool.QueryRow(ctx, `SELECT cs.user_id, st.organization_id FROM charging_sessions cs
		JOIN connectors cn ON cn.id = cs.connector_id
		JOIN chargers ch ON ch.id = cn.charger_id
		JOIN stations st ON st.id = ch.station_id
		WHERE cs.id = $1`, id).Scan(&owner, &org)
	if errors.Is(err, pgx.ErrNoRows) {
		return WatchNone, nil
	}
	if err != nil {
		return WatchNone, fmt.Errorf("sessions: reading session owner: %w", err)
	}
	switch a := ActorOf(p); {
	case owner == p.UserID:
		return WatchOwner, nil
	case !a.isCustomer() && identity.Can(p.Role, identity.PermChargersRead) && a.may(owner, org):
		return WatchStaff, nil
	}
	return WatchNone, nil
}

// Resource renders session id as GET /charging/sessions/:id returns it to
// its owner (forOwner), and the same without the owner's wallet (forStaff).
// ErrSessionNotFound when it does not exist.
func (s *Service) Resource(ctx context.Context, id uuid.UUID) (forOwner, forStaff any, err error) {
	sess, err := s.load(ctx, s.pool, id)
	if err != nil {
		return nil, nil, err
	}
	available, err := s.availableFor(ctx, sess.UserID)
	if err != nil {
		return nil, nil, err
	}
	v := view(sess, s.clock.Now(), available)
	staff := v
	staff.Wallet = nil
	return v, staff, nil
}

// availableFor is userID's available wallet balance (the resource's wallet).
func (s *Service) availableFor(ctx context.Context, userID uuid.UUID) (int64, error) {
	walletID, err := wallet.WalletFor(ctx, s.pool, userID)
	if err != nil {
		return 0, err
	}
	b, err := s.wallet.Balance(ctx, walletID)
	if err != nil {
		return 0, err
	}
	return b.Available, nil
}
