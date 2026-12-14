package stations

import (
	"fmt"

	"github.com/google/uuid"

	"github.com/enebula/charge/internal/identity"
)

type scopeKind int

const (
	scopeNone scopeKind = iota // the zero Scope sees nothing
	scopeAll
	scopeOrg
)

// Scope is the set of organizations a caller may see. Every read and write of
// the network goes through it, in SQL, so a tenant never sees another
// tenant's rows: Enebula staff see everything, partner and station roles only
// their own organization, everyone else (and a partner with no organization)
// nothing. The zero value sees nothing.
type Scope struct {
	kind scopeKind
	org  uuid.UUID
}

// ScopeAll sees every organization (staff, and system callers such as the seed).
func ScopeAll() Scope { return Scope{kind: scopeAll} }

// ScopeOrg sees one organization.
func ScopeOrg(id uuid.UUID) Scope { return Scope{kind: scopeOrg, org: id} }

// ScopeFor derives the scope of an authenticated caller from its role and
// organization. Unknown roles fail closed.
func ScopeFor(p identity.Principal) Scope {
	switch p.Role {
	case identity.RoleSuperAdmin, identity.RoleEnebulaAdmin, identity.RoleOperationsManager, identity.RoleSupportAgent:
		return ScopeAll()
	case identity.RolePartnerAdmin, identity.RolePartnerStaff, identity.RoleStationManager:
		if p.OrgID != nil {
			return ScopeOrg(*p.OrgID)
		}
	}
	return Scope{}
}

// All reports whether the scope sees everything.
func (s Scope) All() bool { return s.kind == scopeAll }

// None reports whether the scope sees nothing.
func (s Scope) None() bool { return s.kind == scopeNone }

// Org returns the one organization of an organization scope.
func (s Scope) Org() (uuid.UUID, bool) { return s.org, s.kind == scopeOrg }

// Predicate returns an SQL predicate restricting orgColumn (an organization
// id column) to the scope, appending its argument to args: "TRUE" for
// ScopeAll, "FALSE" for the zero scope, "<orgColumn> = $n" otherwise. Other
// packages use it so their tenant-scoped queries follow the same rule.
func (s Scope) Predicate(orgColumn string, args *[]any) string { return s.filter(orgColumn, args) }

// filter is Predicate.
func (s Scope) filter(orgColumn string, args *[]any) string {
	switch s.kind {
	case scopeAll:
		return "TRUE"
	case scopeOrg:
		*args = append(*args, s.org)
		return fmt.Sprintf("%s = $%d", orgColumn, len(*args))
	}
	return "FALSE"
}
