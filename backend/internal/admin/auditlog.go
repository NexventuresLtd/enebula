package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/stations"
)

// AuditLog is one audit_logs row.
type AuditLog struct {
	ID        int64           `json:"id"`
	ActorID   *uuid.UUID      `json:"actor_id"`
	ActorRole *string         `json:"actor_role"`
	Action    string          `json:"action"`
	Target    string          `json:"target"`
	Detail    json.RawMessage `json:"detail"`
	CreatedAt time.Time       `json:"created_at"`
}

// AuditFilter narrows the audit trail: exact actor, action and target, and
// a half-open created_at range.
type AuditFilter struct {
	ActorID        *uuid.UUID
	Action, Target string
	From, To       *time.Time
}

// AuditLogs pages through the audit rows visible in sc, newest first. An
// organization sees only the rows whose target is its organization or one of
// its stations, chargers, connectors or sessions.
func (s *Service) AuditLogs(ctx context.Context, sc stations.Scope, f AuditFilter, limit, offset int) ([]AuditLog, int, error) {
	conds := []string{"TRUE"}
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	if f.ActorID != nil {
		add("a.actor_id = $%d", *f.ActorID)
	}
	if f.Action != "" {
		add("a.action = $%d", f.Action)
	}
	if f.Target != "" {
		add("a.target = $%d", f.Target)
	}
	if f.From != nil {
		add("a.created_at >= $%d", *f.From)
	}
	if f.To != nil {
		add("a.created_at < $%d", *f.To)
	}
	conds = append(conds, subjectInScope(sc, "a.target", &args))
	where := strings.Join(conds, " AND ")
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs a WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := s.pool.Query(ctx, `SELECT a.id, a.actor_id, a.actor_role, a.action, a.target, a.detail,
		a.created_at FROM audit_logs a WHERE `+where+
		fmt.Sprintf(` ORDER BY a.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditLog, error) {
		var l AuditLog
		var detail []byte
		err := r.Scan(&l.ID, &l.ActorID, &l.ActorRole, &l.Action, &l.Target, &detail, &l.CreatedAt)
		l.Detail = json.RawMessage(detail)
		l.CreatedAt = l.CreatedAt.UTC()
		return l, err
	})
	return list, total, err
}

// handleAuditLogs serves AuditLogs: ?actor_id, ?action, ?target (exact),
// ?from and ?to (Kigali dates or RFC 3339 times), limit and offset.
func (s *Service) handleAuditLogs(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	per, err := parsePeriod(c)
	if err != nil {
		return err
	}
	f := AuditFilter{From: per.from, To: per.to}
	if v := c.Query("actor_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return invalid("actor_id must be an id")
		}
		f.ActorID = &id
	}
	for _, q := range []struct {
		name string
		dst  *string
	}{{"action", &f.Action}, {"target", &f.Target}} {
		v := c.Query(q.name)
		if len(v) > 200 {
			return invalid(q.name + " must be at most 200 characters")
		}
		*q.dst = v
	}
	list, total, err := s.AuditLogs(c.Context(), sc, f, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}
