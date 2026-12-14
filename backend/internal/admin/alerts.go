package admin

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
)

// Alert is a staff alert (notifications kind 'alert', raised by package alerts).
type Alert struct {
	ID             uuid.UUID  `json:"id"`
	Code           string     `json:"code"`
	Severity       string     `json:"severity"`
	Message        string     `json:"message"`
	SubjectID      string     `json:"subject_id"`
	SessionID      *uuid.UUID `json:"session_id"`
	ChargerID      *uuid.UUID `json:"charger_id"`
	OrganizationID *uuid.UUID `json:"organization_id"`
	CreatedAt      time.Time  `json:"created_at"`
	ResolvedAt     *time.Time `json:"resolved_at"`
	ResolvedBy     *uuid.UUID `json:"resolved_by"`
}

const alertColumns = `n.id, n.code, n.severity, n.message, coalesce(n.data->>'subject_id', ''), n.session_id,
	n.charger_id, n.organization_id, n.created_at, n.resolved_at, n.resolved_by`

func scanAlert(row pgx.Row) (Alert, error) {
	var a Alert
	err := row.Scan(&a.ID, &a.Code, &a.Severity, &a.Message, &a.SubjectID, &a.SessionID, &a.ChargerID,
		&a.OrganizationID, &a.CreatedAt, &a.ResolvedAt, &a.ResolvedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return Alert{}, errNotFound
	}
	a.CreatedAt = a.CreatedAt.UTC()
	return a, err
}

// listAlerts pages through staff alerts, newest first.
func listAlerts(ctx context.Context, q db.Querier, resolved bool, limit, offset int) ([]Alert, int, error) {
	where := `n.kind = 'alert' AND n.resolved_at IS NULL`
	if resolved {
		where = `n.kind = 'alert' AND n.resolved_at IS NOT NULL`
	}
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM notifications n WHERE `+where).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := q.Query(ctx, `SELECT `+alertColumns+` FROM notifications n WHERE `+where+`
		ORDER BY n.created_at DESC, n.id DESC LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Alert, error) { return scanAlert(r) })
	return out, total, err
}

func (s *Service) handleAlerts(c fiber.Ctx) error {
	page, err := httpx.ParsePage(c)
	if err != nil {
		return err
	}
	resolved := false
	switch c.Query("resolved") {
	case "", "false":
	case "true":
		resolved = true
	default:
		return invalid("resolved must be true or false")
	}
	list, total, err := listAlerts(c.Context(), s.pool, resolved, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}

// handleResolveAlert closes an open alert, with an optional note, audited.
func (s *Service) handleResolveAlert(c fiber.Ctx) error {
	p, err := principal(c)
	if err != nil {
		return err
	}
	id, err := pathID(c)
	if err != nil {
		return err
	}
	var body struct {
		Note string `json:"note"`
	}
	if len(c.Body()) > 0 {
		if err := httpx.BindJSON(c, &body); err != nil {
			return err
		}
	}
	if len([]rune(body.Note)) > 500 {
		return invalid("note must be at most 500 characters")
	}
	var out Alert
	err = db.WithTx(c.Context(), s.pool, func(tx pgx.Tx) error {
		a, err := scanAlert(tx.QueryRow(c.Context(), `UPDATE notifications n SET resolved_at = $2, resolved_by = $3
			WHERE n.id = $1 AND n.kind = 'alert' AND n.resolved_at IS NULL RETURNING `+alertColumns,
			id, s.clock.Now(), p.UserID))
		if errors.Is(err, errNotFound) {
			var exists bool
			if err := tx.QueryRow(c.Context(), `SELECT EXISTS (SELECT 1 FROM notifications WHERE id = $1 AND kind = 'alert')`,
				id).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return conflict("already_resolved", "This alert is already resolved.")
			}
			return errNotFound
		}
		if err != nil {
			return err
		}
		out = a
		return s.audit(c.Context(), tx, p.UserID, "alert.resolve", "alert:"+id.String(),
			map[string]any{"code": a.Code, "note": redact(body.Note)})
	})
	if err != nil {
		return err
	}
	return httpx.OK(c, out)
}
