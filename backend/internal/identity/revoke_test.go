package identity_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/db"
	"github.com/enebula/charge/internal/identity"
)

// RevokeAllRefreshTokens ends every refresh family of one user (and no one
// else's), in the caller's transaction.
func TestRevokeAllRefreshTokens(t *testing.T) {
	h := newHarness(t, devCfg())
	ctx := context.Background()
	a1 := h.verifyViaService("0788111222")
	a2 := h.verifyViaService("0788111222") // a second device: another family
	other := h.verifyViaService("0788333444")
	user := h.userIDByPhone(normalized(t, "0788111222"))

	// Rolled back: nothing revoked.
	require.Error(t, db.WithTx(ctx, h.pool, func(tx pgx.Tx) error {
		n, err := identity.RevokeAllRefreshTokens(ctx, tx, user, h.clk.Now())
		require.NoError(t, err)
		assert.EqualValues(t, 2, n)
		return assert.AnError
	}))
	a1, err := h.svc.Refresh(ctx, a1.RefreshToken)
	require.NoError(t, err, "still valid after the rollback")

	require.NoError(t, db.WithTx(ctx, h.pool, func(tx pgx.Tx) error {
		_, err := identity.RevokeAllRefreshTokens(ctx, tx, user, h.clk.Now())
		return err
	}))
	for _, rt := range []string{a1.RefreshToken, a2.RefreshToken} {
		_, err := h.svc.Refresh(ctx, rt)
		assert.Equal(t, "refresh_invalid", apiCode(err))
	}
	_, err = h.svc.Refresh(ctx, other.RefreshToken)
	assert.NoError(t, err, "another user's tokens are untouched")
}

func TestHashPassword_UsesServiceCostAndWorksForStaffLogin(t *testing.T) {
	h := newHarness(t, devCfg())
	hash, err := h.svc.HashPassword("a-long-generated-password")
	require.NoError(t, err)
	cost, err := bcrypt.Cost([]byte(hash))
	require.NoError(t, err)
	assert.Equal(t, bcrypt.MinCost, cost, "the service's configured cost")
	_, err = h.pool.Exec(context.Background(),
		`INSERT INTO users (email, role, password_hash) VALUES ('mgr@example.test', 'partner_admin', $1)`, hash)
	require.NoError(t, err)
	_, err = h.svc.StaffLogin(context.Background(), "mgr@example.test", "a-long-generated-password")
	assert.NoError(t, err)
	_, err = h.svc.HashPassword("")
	assert.Error(t, err, "an empty password is refused")
}
