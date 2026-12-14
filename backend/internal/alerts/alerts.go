// Package alerts raises staff alerts: notifications rows with kind 'alert'
// and no recipient user, shown on the admin console (Task 18). Raise runs on
// the caller's Querier, so an alert commits or rolls back with the event it
// describes.
package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/enebula/charge/internal/db"
)

// phoneLike matches Rwandan mobile numbers in their usual spellings
// (+250788123456, 250788123456, 0788123456): detail must never carry one, and
// any that slipped in are blanked before the row is written.
var phoneLike = regexp.MustCompile(`(\+?250|0)7\d{8}`)

// Raise records an open alert of kind (stored as notifications.code, e.g.
// "amount_mismatch") about subjectID (e.g. "payment:<id>"), with a human
// readable detail. One open alert exists per kind and subject: raising it
// again is a no-op (dedupe key kind:subjectID; an empty subject is never
// deduplicated).
//
// detail must never contain phone numbers, tokens or secrets: ids and amounts
// only. Phone-like numbers are redacted as a last line of defence.
func Raise(ctx context.Context, q db.Querier, kind, subjectID, detail string) error {
	if kind == "" {
		return errors.New("alerts: kind is required")
	}
	data, err := json.Marshal(map[string]string{"subject_id": subjectID})
	if err != nil {
		return fmt.Errorf("alerts: %w", err)
	}
	var dedupe *string
	if subjectID != "" {
		k := kind + ":" + subjectID
		dedupe = &k
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO notifications (kind, code, severity, message, data, dedupe_key)
		VALUES ('alert', $1, 'warning', $2, $3::jsonb, $4)
		ON CONFLICT (dedupe_key) DO NOTHING`,
		kind, phoneLike.ReplaceAllString(detail, "[phone]"), string(data), dedupe); err != nil {
		return fmt.Errorf("alerts: raising %s: %w", kind, err)
	}
	return nil
}
