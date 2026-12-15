package admin

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
	"github.com/enebula/charge/internal/stations"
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

// listAlerts pages through the staff alerts visible in sc (by their
// subject: an organization sees the alerts about its stations, chargers,
// connectors and sessions), newest first: open ones, or acknowledged ones
// when resolved is true.
func listAlerts(ctx context.Context, q db.Querier, sc stations.Scope, resolved bool, limit, offset int) ([]Alert, int, error) {
	args := []any{}
	where := `n.kind = 'alert' AND n.resolved_at IS NULL`
	if resolved {
		where = `n.kind = 'alert' AND n.resolved_at IS NOT NULL`
	}
	where += " AND " + subjectInScope(sc, "coalesce(n.data->>'subject_id', '')", &args)
	var total int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM notifications n WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := q.Query(ctx, `SELECT `+alertColumns+` FROM notifications n WHERE `+where+fmt.Sprintf(`
		ORDER BY n.created_at DESC, n.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Alert, error) { return scanAlert(r) })
	return out, total, err
}

func (s *Service) handleAlerts(c fiber.Ctx) error {
	sc, err := scopeOf(c)
	if err != nil {
		return err
	}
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
	list, total, err := listAlerts(c.Context(), s.pool, sc, resolved, page.Limit, page.Offset)
	if err != nil {
		return err
	}
	return httpx.OK(c, list, pageMeta(total, page))
}

// handleAcknowledgeAlert closes an open alert visible to the caller, with a
// reason, audited in the same transaction. Its dedupe key is cleared, so the
// same problem on the same subject opens a new alert if it happens again
// (alerts.Raise deduplicates open alerts only from then on).
func (s *Service) handleAcknowledgeAlert(c fiber.Ctx) error {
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
	reason, err := cleanReason(body.Reason)
	if err != nil {
		return err
	}
	sc := stations.ScopeFor(p)
	var out Alert
	err = db.WithTx(c.Context(), s.pool, func(tx pgx.Tx) error {
		args := []any{id, s.clock.Now(), p.UserID}
		visible := subjectInScope(sc, "coalesce(n.data->>'subject_id', '')", &args)
		a, err := scanAlert(tx.QueryRow(c.Context(), `UPDATE notifications n
			SET resolved_at = $2, resolved_by = $3, dedupe_key = NULL
			WHERE n.id = $1 AND n.kind = 'alert' AND n.resolved_at IS NULL AND `+visible+` RETURNING `+alertColumns,
			args...))
		if errors.Is(err, errNotFound) {
			args := []any{id}
			visible := subjectInScope(sc, "coalesce(n.data->>'subject_id', '')", &args)
			var exists bool
			if err := tx.QueryRow(c.Context(), `SELECT EXISTS (SELECT 1 FROM notifications n
				WHERE n.id = $1 AND n.kind = 'alert' AND `+visible+`)`, args...).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return conflict("already_acknowledged", "This alert is already acknowledged.")
			}
			return errNotFound
		}
		if err != nil {
			return err
		}
		out = a
		return s.audit(c.Context(), tx, p.UserID, "alert.acknowledge", "alert:"+id.String(),
			map[string]any{"code": a.Code, "subject_id": a.SubjectID, "reason": redact(reason)})
	})
	if err != nil {
		return err
	}
	return httpx.OK(c, out)
}
