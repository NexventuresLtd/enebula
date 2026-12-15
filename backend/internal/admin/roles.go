package admin

import (
	"context"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
)

var (
	errOwnRole = httpx.NewError(http.StatusForbidden, "cannot_change_own_role",
		"You cannot change your own role; ask another administrator.")
	errLastSuperAdmin = conflict("last_super_admin", "This is the last super_admin; promote someone else first.")
	errSuspendSelf    = httpx.NewError(http.StatusForbidden, "cannot_suspend_self",
		"You cannot suspend your own account; ask another administrator.")
	errCustomerNotSettled = conflict("customer_not_settled",
		"This customer has a wallet balance, a top-up under way, a hold or a session in progress. Settle those before changing the role.")
	errBadRole = invalid("role must be one of the platform roles")
)

// lockAccount locks target's user row and returns its role and whether it is
// suspended; errNotFound when unknown. Every super_admin row is locked first,
// in one order, so concurrent changes queue here and anotherSuperAdmin sees
// committed demotions and suspensions. FOR NO KEY UPDATE: see lockCustomer.
func lockAccount(ctx context.Context, tx pgx.Tx, target uuid.UUID) (role identity.Role, suspended bool, err error) {
	if _, err := tx.Exec(ctx, `SELECT id FROM users WHERE role = 'super_admin' ORDER BY id FOR NO KEY UPDATE`); err != nil {
		return "", false, err
	}
	err = tx.QueryRow(ctx, `SELECT role, suspended FROM users WHERE id = $1 FOR NO KEY UPDATE`, target).Scan(&role, &suspended)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, errNotFound
	}
	return role, suspended, err
}

// anotherSuperAdmin refuses (errLastSuperAdmin) unless a super_admin other
// than target can still sign in.
func anotherSuperAdmin(ctx context.Context, tx pgx.Tx, target uuid.UUID) error {
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE role = 'super_admin' AND NOT suspended AND id <> $1)`,
		target).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return errLastSuperAdmin
	}
	return nil
}

// customerSettled refuses (errCustomerNotSettled) a customer who has money in
// the wallet, a top-up still under way, an open hold or a session that has not
// ended. The wallet is
// locked first (after the user, as everywhere), so no money moves meanwhile.
func customerSettled(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM wallets WHERE user_id = $1 FOR UPDATE`, id); err != nil {
		return err
	}
	var open bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM wallets WHERE user_id = $1 AND balance <> 0)
		OR EXISTS (SELECT 1 FROM payments WHERE user_id = $1 AND status = 'pending')
		OR EXISTS (SELECT 1 FROM wallet_holds h JOIN wallets w ON w.id = h.wallet_id WHERE w.user_id = $1 AND h.released_at IS NULL)
		OR EXISTS (SELECT 1 FROM charging_sessions WHERE user_id = $1 AND state NOT IN `+finalStates+`)`, id).Scan(&open); err != nil {
		return err
	}
	if open {
		return errCustomerNotSettled
	}
	return nil
}

// RoleChange is the result of ChangeRole.
type RoleChange struct {
	ID      uuid.UUID     `json:"id"`
	From    identity.Role `json:"from"`
	Role    identity.Role `json:"role"`
	Changed bool          `json:"changed"`
}

func validRole(r identity.Role) bool {
	for _, x := range identity.AllRoles {
		if x == r {
			return true
		}
	}
	return false
}

// ChangeRole gives target a new role. Rules: only the 8 platform roles;
// nobody changes their own role; only a super_admin creates or modifies a
// super_admin; the last active super_admin cannot be demoted; a customer with
// a balance, a hold or an active session is not promoted. In the same
// transaction every refresh token of the target is revoked (a refresh
// re-reads the current role, so an old token family must not outlive the
// change), the organization membership roles follow, and the change is
// audited. Access tokens issued before stop working at once: identity checks
// the role on every request.
func (s *Service) ChangeRole(ctx context.Context, actor identity.Principal, target uuid.UUID, role identity.Role,
	reason string) (RoleChange, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return RoleChange{}, err
	}
	if !validRole(role) {
		return RoleChange{}, errBadRole
	}
	if actor.UserID == target {
		return RoleChange{}, errOwnRole
	}
	if actor.Role != identity.RoleSuperAdmin && actor.Role != identity.RoleEnebulaAdmin {
		return RoleChange{}, errForbidden
	}
	out := RoleChange{ID: target, Role: role}
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		cur, _, err := lockAccount(ctx, tx, target)
		if err != nil {
			return err
		}
		out.From = cur
		if actor.Role != identity.RoleSuperAdmin && (cur == identity.RoleSuperAdmin || role == identity.RoleSuperAdmin) {
			return errForbidden
		}
		if cur == role {
			return nil
		}
		if cur == identity.RoleSuperAdmin {
			if err := anotherSuperAdmin(ctx, tx, target); err != nil {
				return err
			}
		}
		if cur == identity.RoleCustomer {
			if err := customerSettled(ctx, tx, target); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET role = $2 WHERE id = $1`, target, role); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE organization_members SET role = $2 WHERE user_id = $1`, target, role); err != nil {
			return err
		}
		n, err := identity.RevokeAllRefreshTokens(ctx, tx, target, s.clock.Now())
		if err != nil {
			return err
		}
		out.Changed = true
		return s.audit(ctx, tx, actor.UserID, "user.role_change", "user:"+target.String(), map[string]any{
			"from": cur, "to": role, "reason": redact(reason), "refresh_tokens_revoked": n,
		})
	})
	if err != nil {
		return RoleChange{}, err
	}
	return out, nil
}

func (s *Service) handleChangeRole(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Role   identity.Role `json:"role"`
		Reason string        `json:"reason"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	out, err := s.ChangeRole(c.Context(), p, id, body.Role, body.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(c, out)
}

// SuspendStaff suspends (or lifts the suspension of) a staff account, under
// the rules of ChangeRole: nobody suspends themselves, only a super_admin
// touches a super_admin, and the last active super_admin stays. Suspending
// revokes every refresh token in the same transaction; access tokens stop
// working at once, because identity rejects a suspended user on every request.
// Customers are not found here: they have their own routes.
func (s *Service) SuspendStaff(ctx context.Context, actor identity.Principal, target uuid.UUID, suspend bool,
	reason string) error {
	reason, err := cleanReason(reason)
	if err != nil {
		return err
	}
	if actor.UserID == target {
		return errSuspendSelf
	}
	if actor.Role != identity.RoleSuperAdmin && actor.Role != identity.RoleEnebulaAdmin {
		return errForbidden
	}
	return db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		role, suspended, err := lockAccount(ctx, tx, target)
		if err != nil {
			return err
		}
		if role == identity.RoleCustomer {
			return errNotFound
		}
		if role == identity.RoleSuperAdmin && actor.Role != identity.RoleSuperAdmin {
			return errForbidden
		}
		if suspended == suspend {
			if suspend {
				return conflict("already_suspended", "This account is already suspended.")
			}
			return conflict("not_suspended", "This account is not suspended.")
		}
		detail := map[string]any{"role": role, "reason": redact(reason)}
		now := s.clock.Now()
		if !suspend {
			if _, err := tx.Exec(ctx, `UPDATE users SET suspended = false, suspended_at = NULL WHERE id = $1`, target); err != nil {
				return err
			}
			return s.audit(ctx, tx, actor.UserID, "user.unsuspend", "user:"+target.String(), detail)
		}
		if role == identity.RoleSuperAdmin {
			if err := anotherSuperAdmin(ctx, tx, target); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET suspended = true, suspended_at = $2 WHERE id = $1`, target, now); err != nil {
			return err
		}
		n, err := identity.RevokeAllRefreshTokens(ctx, tx, target, now)
		if err != nil {
			return err
		}
		detail["refresh_tokens_revoked"] = n
		return s.audit(ctx, tx, actor.UserID, "user.suspend", "user:"+target.String(), detail)
	})
}

func (s *Service) handleSuspendStaff(suspend bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, err := principal(c)
		if err != nil {
			return err
		}
		id, err := pathID(c)
		if err != nil {
			return err
		}
		var body struct {
			Reason string `json:"reason"`
		}
		if err := httpx.BindJSON(c, &body); err != nil {
			return err
		}
		if err := s.SuspendStaff(c.Context(), p, id, suspend, body.Reason); err != nil {
			return err
		}
		return httpx.OK(c, fiber.Map{"id": id, "suspended": suspend})
	}
}
