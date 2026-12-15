package admin

import (
	"context"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
)

var (
	errResetSelf = httpx.NewError(http.StatusForbidden, "cannot_reset_own_password",
		"Change your own password from your account instead.")
	errPasswordManaged = conflict("password_managed",
		"This account's password is set by the server configuration (OPS_ADMIN_PASSWORD).")
)

// ResetPassword gives target a generated temporary password, returned once to
// the caller and never logged, audited or stored (only its hash is). It is the
// account recovery while there is no SMS or email channel: staff check who they
// are talking to first, and the reason is audited. The target must replace it
// at the next sign-in, and every device they were signed in on is signed out.
//
// customer selects the kind of account: a customer is not found through the
// staff route and the other way round. For staff the rules of ChangeRole hold:
// not oneself, and only a super_admin for a super_admin.
func (s *Service) ResetPassword(ctx context.Context, actor identity.Principal, target uuid.UUID, customer bool,
	reason string) (string, error) {
	reason, err := cleanReason(reason)
	if err != nil {
		return "", err
	}
	if actor.UserID == target {
		return "", errResetSelf
	}
	if !customer && actor.Role != identity.RoleSuperAdmin && actor.Role != identity.RoleEnebulaAdmin {
		return "", errForbidden
	}
	password, err := newPassword()
	if err != nil {
		return "", err
	}
	hash, err := s.ids.HashPassword(password)
	if err != nil {
		return "", err
	}
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		action := "customer.password_reset"
		if customer {
			if _, err := lockCustomer(ctx, tx, target); err != nil {
				return err
			}
		} else {
			action = "user.password_reset"
			role, _, err := lockAccount(ctx, tx, target)
			if err != nil {
				return err
			}
			if role == identity.RoleCustomer {
				return errNotFound
			}
			if role == identity.RoleSuperAdmin && actor.Role != identity.RoleSuperAdmin {
				return errForbidden
			}
			var email string
			if err := tx.QueryRow(ctx, `SELECT coalesce(email::text, '') FROM users WHERE id = $1`, target).Scan(&email); err != nil {
				return err
			}
			if s.ids.PasswordManaged(email) {
				return errPasswordManaged
			}
		}
		n, err := identity.SetTemporaryPassword(ctx, tx, target, hash, s.clock.Now())
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, actor.UserID, action, "user:"+target.String(),
			map[string]any{"reason": redact(reason), "revoked_sessions": n})
	})
	if err != nil {
		return "", err
	}
	return password, nil
}

func (s *Service) handleResetCustomerPassword(c fiber.Ctx) error {
	return s.handleResetPassword(c, true)
}
func (s *Service) handleResetStaffPassword(c fiber.Ctx) error { return s.handleResetPassword(c, false) }

func (s *Service) handleResetPassword(c fiber.Ctx, customer bool) error {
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
	password, err := s.ResetPassword(c.Context(), p, id, customer, body.Reason)
	if err != nil {
		return err
	}
	noStore(c)
	return httpx.OK(c, fiber.Map{"id": id, "temporary_password": password})
}
