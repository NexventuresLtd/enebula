package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/identity"
	"github.com/enebula/charge/internal/stations"
)

// StaffUser is any staff account: Enebula's own team (no organization) and the
// staff of an organization.
type StaffUser struct {
	ID                 uuid.UUID     `json:"id"`
	Email              *string       `json:"email"`
	FullName           string        `json:"full_name"`
	Role               identity.Role `json:"role"`
	OrganizationID     *uuid.UUID    `json:"organization_id"`
	OrganizationName   *string       `json:"organization_name"`
	Suspended          bool          `json:"suspended"`
	MustChangePassword bool          `json:"must_change_password"`
	// PasswordManaged: the password comes from OPS_ADMIN_PASSWORD, so it cannot be reset here.
	PasswordManaged bool       `json:"password_managed"`
	LastLoginAt     *time.Time `json:"last_login_at"`
	CreatedAt       time.Time  `json:"created_at"`
}

// NewStaff is a staff account to create. OrganizationID is required for the
// roles that belong to an organization and refused for the others.
type NewStaff struct {
	Email          string        `json:"email"`
	FullName       string        `json:"full_name"`
	Role           identity.Role `json:"role"`
	OrganizationID *uuid.UUID    `json:"organization_id"`
	Reason         string        `json:"reason"`
}

func staffRole(r identity.Role) bool { return validRole(r) && r != identity.RoleCustomer }

// CreateUser creates a staff account with a generated temporary password
// returned once, to the caller only: it is never logged, audited or stored
// (only its bcrypt hash is), and it opens nothing but a password change. The
// display name is kept in customer_profiles.full_name, where /auth/me reads it.
// Only a super_admin creates a super_admin. The account, its membership and
// the audit row commit together.
func (s *Service) CreateUser(ctx context.Context, actor identity.Principal, in NewStaff) (StaffUser, string, error) {
	reason, err := cleanReason(in.Reason)
	if err != nil {
		return StaffUser{}, "", err
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	fullName := strings.TrimSpace(in.FullName)
	switch {
	case !staffRole(in.Role):
		return StaffUser{}, "", invalid("role must be a staff role")
	case len(email) > 254 || !emailPattern.MatchString(email):
		return StaffUser{}, "", invalid("email must be a valid email address")
	case fullName == "" || utf8.RuneCountInString(fullName) > 120:
		return StaffUser{}, "", invalid("full_name must be 1 to 120 characters")
	case memberRoles[in.Role] && in.OrganizationID == nil:
		return StaffUser{}, "", invalid("organization_id is required for this role")
	case !memberRoles[in.Role] && in.OrganizationID != nil:
		return StaffUser{}, "", invalid("organization_id is only for partner and station staff")
	case in.Role == identity.RoleSuperAdmin && actor.Role != identity.RoleSuperAdmin:
		return StaffUser{}, "", errForbidden
	}
	u := StaffUser{Email: &email, FullName: fullName, Role: in.Role, OrganizationID: in.OrganizationID, MustChangePassword: true}
	if in.OrganizationID != nil {
		org, err := s.stations.GetOrganization(ctx, stations.ScopeAll(), *in.OrganizationID)
		if errors.Is(err, stations.ErrNotFound) {
			return StaffUser{}, "", errNotFound
		} else if err != nil {
			return StaffUser{}, "", err
		}
		u.OrganizationName = &org.Name
	}
	password, err := newPassword()
	if err != nil {
		return StaffUser{}, "", err
	}
	hash, err := s.ids.HashPassword(password)
	if err != nil {
		return StaffUser{}, "", err
	}
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO users (email, role, password_hash, must_change_password) VALUES ($1, $2, $3, true)
			RETURNING id, created_at`, email, in.Role, hash).Scan(&u.ID, &u.CreatedAt)
		if _, dup := db.IsUniqueViolation(err); dup {
			return conflict("email_taken", "An account with this email already exists.")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO customer_profiles (user_id, full_name) VALUES ($1, $2)`,
			u.ID, fullName); err != nil {
			return err
		}
		detail := map[string]any{"role": in.Role, "reason": redact(reason)}
		if in.OrganizationID == nil {
			return s.audit(ctx, tx, actor.UserID, "user.create", "user:"+u.ID.String(), detail)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, $3)`,
			*in.OrganizationID, u.ID, in.Role); err != nil {
			return err
		}
		detail["user_id"] = u.ID.String()
		return s.audit(ctx, tx, actor.UserID, "organization.member_create", "organization:"+in.OrganizationID.String(), detail)
	})
	if err != nil {
		return StaffUser{}, "", err
	}
	u.CreatedAt = u.CreatedAt.UTC()
	return u, password, nil
}

func (s *Service) handleCreateUser(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	var body NewStaff
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	u, password, err := s.CreateUser(c.Context(), p, body)
	if err != nil {
		return err
	}
	noStore(c)
	return httpx.Respond(c, http.StatusCreated, fiber.Map{"user": u, "initial_password": password})
}

// handleListUsers lists every staff account, by name. Filters: q (part of the
// name, email or organization), role, status (active or suspended).
func (s *Service) handleListUsers(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	// The organization counts only for the roles that belong to one, as in stations.ScopeFor.
	from := `FROM users u LEFT JOIN customer_profiles cp ON cp.user_id = u.id
		LEFT JOIN LATERAL (SELECT org.id, org.name FROM organization_members m JOIN organizations org ON org.id = m.organization_id
			WHERE m.user_id = u.id AND u.role IN ('partner_admin', 'partner_staff', 'station_manager')
			ORDER BY m.created_at, org.id LIMIT 1) o ON true
		WHERE u.role <> 'customer'`
	args := []any{}
	if q := strings.TrimSpace(c.Query("q")); q != "" {
		if utf8.RuneCountInString(q) > 100 {
			return invalid("q must be at most 100 characters")
		}
		args = append(args, "%"+likeEscape(q)+"%")
		from += ` AND (cp.full_name ILIKE $1 ESCAPE '\' OR u.email::text ILIKE $1 ESCAPE '\' OR o.name ILIKE $1 ESCAPE '\')`
	}
	if role := identity.Role(c.Query("role")); role != "" {
		if !staffRole(role) {
			return invalid("role must be a staff role")
		}
		args = append(args, role)
		from += fmt.Sprintf(" AND u.role = $%d", len(args))
	}
	switch c.Query("status") {
	case "":
	case "active":
		from += " AND NOT u.suspended"
	case "suspended":
		from += " AND u.suspended"
	default:
		return invalid("status must be active or suspended")
	}
	var total int
	if err := s.pool.QueryRow(c.Context(), `SELECT count(*) `+from, args...).Scan(&total); err != nil {
		return err
	}
	args = append(args, page.Limit, page.Offset)
	rows, err := s.pool.Query(c.Context(), `SELECT u.id, u.email::text, coalesce(cp.full_name, ''), u.role, o.id, o.name,
		u.suspended, u.must_change_password, u.last_login_at, u.created_at `+from+
		fmt.Sprintf(` ORDER BY lower(coalesce(nullif(cp.full_name, ''), u.email::text)), u.id LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (StaffUser, error) {
		var u StaffUser
		err := r.Scan(&u.ID, &u.Email, &u.FullName, &u.Role, &u.OrganizationID, &u.OrganizationName,
			&u.Suspended, &u.MustChangePassword, &u.LastLoginAt, &u.CreatedAt)
		u.CreatedAt = u.CreatedAt.UTC()
		u.PasswordManaged = u.Email != nil && s.ids.PasswordManaged(*u.Email)
		return u, err
	})
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}

// StaffSummary counts the staff accounts.
type StaffSummary struct {
	Total     int `json:"total"`
	Suspended int `json:"suspended"`
	// WaitingFirstSignIn: active accounts that never signed in.
	WaitingFirstSignIn int                   `json:"waiting_first_sign_in"`
	ByRole             map[identity.Role]int `json:"by_role"` // every staff role, 0 included
}

func (s *Service) handleUsersSummary(c fiber.Ctx) error {
	out := StaffSummary{ByRole: map[identity.Role]int{}}
	for _, r := range identity.AllRoles {
		if staffRole(r) {
			out.ByRole[r] = 0
		}
	}
	rows, err := s.pool.Query(c.Context(), `SELECT role, count(*), count(*) FILTER (WHERE suspended),
		count(*) FILTER (WHERE NOT suspended AND last_login_at IS NULL)
		FROM users WHERE role <> 'customer' GROUP BY role`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			role                  identity.Role
			n, suspended, waiting int
		)
		if err := rows.Scan(&role, &n, &suspended, &waiting); err != nil {
			return err
		}
		out.ByRole[role] = n
		out.Total += n
		out.Suspended += suspended
		out.WaitingFirstSignIn += waiting
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return httpx.OK(c, out)
}
