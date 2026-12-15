// Package audit records privileged actions in audit_logs. Write runs in the
// caller's transaction, so the record commits or rolls back with the action
// it describes. The listing endpoint is the admin console's
// GET /api/v1/admin/audit-logs (Task 18).
package audit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Write appends one audit record: who (actor; uuid.Nil is the system and is
// stored as NULL), what (action, e.g. "qr.issue"), on what (target, e.g.
// "connector:<id>") and detail, marshalled to JSON (nil is {}). The actor's
// role at this moment is recorded with it.
//
// detail must never carry secrets: tokens, passwords, PINs, OTPs or keys.
func Write(ctx context.Context, tx pgx.Tx, actor uuid.UUID, action, target string, detail any) error {
	if action == "" || target == "" {
		return errors.New("audit: action and target are required")
	}
	body := []byte("{}")
	if detail != nil {
		b, err := json.Marshal(detail)
		if err != nil {
			return fmt.Errorf("audit: detail: %w", err)
		}
		body = b
	}
	var actorID *uuid.UUID
	if actor != uuid.Nil {
		actorID = &actor
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_logs (actor_id, actor_role, action, target, detail)
		VALUES ($1, (SELECT role FROM users WHERE id = $1), $2, $3, $4::jsonb)`,
		actorID, action, target, string(body))
	if err != nil {
		return fmt.Errorf("audit: write %s: %w", action, err)
	}
	return nil
}
