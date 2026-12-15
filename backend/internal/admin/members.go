package admin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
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

// initialPasswordBytes of crypto/rand become a 24-character URL-safe password.
const initialPasswordBytes = 18

// emailPattern is a plain sanity check; the address is proven by use.
var emailPattern = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]{1,189}\.[^@\s]{2,63}$`)

// memberRoles are the roles of an organization's (hotel) staff account; all
// of them are scoped to the organization (stations.ScopeFor).
var memberRoles = map[identity.Role]bool{identity.RolePartnerAdmin: true, identity.RolePartnerStaff: true,
	identity.RoleStationManager: true}

// Member is a user of an organization.
type Member struct {
	ID             uuid.UUID     `json:"id"`
	Email          *string       `json:"email"`
	FullName       string        `json:"full_name"`
	Role           identity.Role `json:"role"`
	OrganizationID uuid.UUID     `json:"organization_id"`
	Suspended      bool          `json:"suspended"`
	LastLoginAt    *time.Time    `json:"last_login_at"`
	CreatedAt      time.Time     `json:"created_at"`
}

func newPassword() (string, error) {
	b := make([]byte, initialPasswordBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("admin: random password: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// CreateMember creates an organization staff account (a hotel manager:
// partner_admin, partner_staff or station_manager) with a generated
// temporary password returned once, to the caller only: it is never logged,
// audited or stored (only its bcrypt hash is). The display name is kept in
// customer_profiles.full_name, where /auth/me reads it. The account, its
// membership and the audit row commit together.
//
// Known gap: there is no must_change_password flag and no staff password
// change endpoint yet (Task A1 adds the column), so nothing forces the
// manager to replace the temporary password; the console must tell the
// administrator to hand it over privately.
func (s *Service) CreateMember(ctx context.Context, actor uuid.UUID, orgID uuid.UUID, email, fullName string,
	role identity.Role, reason string) (Member, string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	fullName = strings.TrimSpace(fullName)
	reason, err := cleanReason(reason)
	if err != nil {
		return Member{}, "", err
	}
	switch {
	case !memberRoles[role]:
		return Member{}, "", invalid("role must be partner_admin, partner_staff or station_manager")
	case len(email) > 254 || !emailPattern.MatchString(email):
		return Member{}, "", invalid("email must be a valid email address")
	case fullName == "" || utf8.RuneCountInString(fullName) > 120:
		return Member{}, "", invalid("full_name must be 1 to 120 characters")
	}
	if _, err := s.stations.GetOrganization(ctx, stations.ScopeAll(), orgID); errors.Is(err, stations.ErrNotFound) {
		return Member{}, "", errNotFound
	} else if err != nil {
		return Member{}, "", err
	}
	password, err := newPassword()
	if err != nil {
		return Member{}, "", err
	}
	hash, err := s.ids.HashPassword(password)
	if err != nil {
		return Member{}, "", err
	}
	m := Member{Email: &email, FullName: fullName, Role: role, OrganizationID: orgID}
	err = db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO users (email, role, password_hash) VALUES ($1, $2, $3)
			RETURNING id, created_at`, email, role, hash).Scan(&m.ID, &m.CreatedAt)
		if _, dup := db.IsUniqueViolation(err); dup {
			return conflict("email_taken", "An account with this email already exists.")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO customer_profiles (user_id, full_name) VALUES ($1, $2)`,
			m.ID, fullName); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, $3)`,
			orgID, m.ID, role); err != nil {
			return err
		}
		return s.audit(ctx, tx, actor, "organization.member_create", "organization:"+orgID.String(),
			map[string]any{"user_id": m.ID.String(), "role": role, "reason": redact(reason)})
	})
	if err != nil {
		return Member{}, "", err
	}
	m.CreatedAt = m.CreatedAt.UTC()
	return m, password, nil
}

func (s *Service) handleCreateMember(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	orgID, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Email    string        `json:"email"`
		FullName string        `json:"full_name"`
		Role     identity.Role `json:"role"`
		Reason   string        `json:"reason"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	m, password, err := s.CreateMember(c.Context(), p.UserID, orgID, body.Email, body.FullName, body.Role, body.Reason)
	if err != nil {
		return err
	}
	noStore(c)
	return httpx.Respond(c, http.StatusCreated, fiber.Map{"user": m, "initial_password": password})
}

func (s *Service) handleListMembers(c fiber.Ctx) error {
	orgID, err := pathID(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	if _, err := s.stations.GetOrganization(c.Context(), stations.ScopeAll(), orgID); errors.Is(err, stations.ErrNotFound) {
		return errNotFound
	} else if err != nil {
		return err
	}
	var total int
	if err := s.pool.QueryRow(c.Context(), `SELECT count(*) FROM organization_members WHERE organization_id = $1`,
		orgID).Scan(&total); err != nil {
		return err
	}
	rows, err := s.pool.Query(c.Context(), `
		SELECT u.id, u.email::text, coalesce(cp.full_name, ''), m.role, m.organization_id, u.suspended,
		       u.last_login_at, m.created_at
		FROM organization_members m JOIN users u ON u.id = m.user_id
		LEFT JOIN customer_profiles cp ON cp.user_id = u.id
		WHERE m.organization_id = $1 ORDER BY m.created_at, u.id LIMIT $2 OFFSET $3`, orgID, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) {
		var m Member
		err := r.Scan(&m.ID, &m.Email, &m.FullName, &m.Role, &m.OrganizationID, &m.Suspended, &m.LastLoginAt, &m.CreatedAt)
		m.CreatedAt = m.CreatedAt.UTC()
		return m, err
	})
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}
