package admin

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/httpx"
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

// handleAuditLogs pages through the audit trail, newest first, filtered by
// actor_id, action, target (exact) and a from/to range.
func (s *Service) handleAuditLogs(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	per, err := parsePeriod(c)
	if err != nil {
		return err
	}
	conds := []string{"TRUE"}
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	if v := c.Query("actor_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return invalid("actor_id must be an id")
		}
		add("a.actor_id = $%d", id)
	}
	for _, f := range []string{"action", "target"} {
		if v := c.Query(f); v != "" {
			if len(v) > 200 {
				return invalid(f + " must be at most 200 characters")
			}
			add("a."+f+" = $%d", v)
		}
	}
	if per.from != nil {
		add("a.created_at >= $%d", *per.from)
	}
	if per.to != nil {
		add("a.created_at < $%d", *per.to)
	}
	where := strings.Join(conds, " AND ")
	var total int
	if err := s.pool.QueryRow(c.Context(), `SELECT count(*) FROM audit_logs a WHERE `+where, args...).Scan(&total); err != nil {
		return err
	}
	args = append(args, page.Limit, page.Offset)
	rows, err := s.pool.Query(c.Context(), `SELECT a.id, a.actor_id, a.actor_role, a.action, a.target, a.detail,
		a.created_at FROM audit_logs a WHERE `+where+
		fmt.Sprintf(` ORDER BY a.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditLog, error) {
		var l AuditLog
		var detail []byte
		err := r.Scan(&l.ID, &l.ActorID, &l.ActorRole, &l.Action, &l.Target, &detail, &l.CreatedAt)
		l.Detail = json.RawMessage(detail)
		l.CreatedAt = l.CreatedAt.UTC()
		return l, err
	})
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}
