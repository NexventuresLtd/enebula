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
	errBadRole        = invalid("role must be one of the platform roles")
)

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
// super_admin; the last super_admin cannot be demoted. In the same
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
		// Every super_admin row first, in one order, so concurrent changes
		// queue here and the count below sees committed demotions.
		rows, err := tx.Query(ctx, `SELECT id FROM users WHERE role = 'super_admin' ORDER BY id FOR NO KEY UPDATE`)
		if err != nil {
			return err
		}
		supers, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		var cur identity.Role
		err = tx.QueryRow(ctx, `SELECT role FROM users WHERE id = $1 FOR NO KEY UPDATE`, target).Scan(&cur)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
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
		if cur == identity.RoleSuperAdmin && len(supers) <= 1 {
			return errLastSuperAdmin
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
