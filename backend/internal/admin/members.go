package admin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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

// CreateMember creates an account for the staff of an organization (a hotel
// manager: partner_admin, partner_staff or station_manager). See CreateUser.
func (s *Service) CreateMember(ctx context.Context, actor identity.Principal, orgID uuid.UUID, email, fullName string,
	role identity.Role, reason string) (Member, string, error) {
	if _, err := cleanReason(reason); err != nil {
		return Member{}, "", err
	}
	if !memberRoles[role] {
		return Member{}, "", invalid("role must be partner_admin, partner_staff or station_manager")
	}
	u, password, err := s.CreateUser(ctx, actor, NewStaff{Email: email, FullName: fullName, Role: role, OrganizationID: &orgID, Reason: reason})
	if err != nil {
		return Member{}, "", err
	}
	return Member{ID: u.ID, Email: u.Email, FullName: u.FullName, Role: u.Role, OrganizationID: orgID, CreatedAt: u.CreatedAt}, password, nil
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
	m, password, err := s.CreateMember(c.Context(), p, orgID, body.Email, body.FullName, body.Role, body.Reason)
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
