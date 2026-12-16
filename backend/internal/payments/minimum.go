package payments

import (
	"context"
	"errors"
	"net/http"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/enebula/charge/internal/audit"
	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/httpx"
)

const (
	minTopupKey = "min_topup_rwf"
	// MaxMinimumTopup keeps a typing slip from stopping every top-up.
	MaxMinimumTopup = 1_000_000
)

var errBadMinimum = httpx.NewError(http.StatusUnprocessableEntity, "validation_error",
	"The minimum top-up must be between 1 and 1000000 RWF.")

// MinTopup is the smallest top-up now: what an administrator set, else the
// configured default (MIN_TOPUP_RWF).
func (s *Service) MinTopup(ctx context.Context) (int64, error) {
	var v int64
	err := s.pool.QueryRow(ctx, `SELECT value FROM app_settings WHERE key = $1`, minTopupKey).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.minTopup, nil
	}
	return v, err
}

// SetMinTopup changes it, with an audit record.
func (s *Service) SetMinTopup(ctx context.Context, actor uuid.UUID, amount int64) error {
	if amount < 1 || amount > MaxMinimumTopup {
		return errBadMinimum
	}
	return db.WithTx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO app_settings (key, value, updated_by, updated_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (key) DO UPDATE SET value = $2, updated_by = $3, updated_at = $4`,
			minTopupKey, amount, actor, s.clock.Now()); err != nil {
			return err
		}
		return audit.Write(ctx, tx, actor, "settings.min_topup", "setting:"+minTopupKey, map[string]any{"amount_rwf": amount})
	})
}

func (s *Service) handleSetMinimum(c fiber.Ctx) error {
	actor, err := caller(c)
	if err != nil {
		return err
	}
	var body struct {
		Amount int64 `json:"amount"`
	}
	if err := httpx.BindJSON(c, &body); err != nil {
		return err
	}
	if err := s.SetMinTopup(c.Context(), actor, body.Amount); err != nil {
		return err
	}
	return httpx.OK(c, fiber.Map{"min_topup_rwf": body.Amount})
}
