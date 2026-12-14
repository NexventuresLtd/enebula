package stations

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"

	"github.com/enebula/charge/internal/httpx"
)

// A check violation is the database refusing user input: a 400, never a 500.
func TestFail_CheckViolationIs400(t *testing.T) {
	err := fail(fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23514", ConstraintName: "chargers_rated_kw_positive"}))
	var ae *httpx.APIError
	if assert.True(t, errors.As(err, &ae)) {
		assert.Equal(t, http.StatusBadRequest, ae.Status)
		assert.Equal(t, "validation_error", ae.Code)
		assert.NotContains(t, ae.Message, "chargers_rated_kw_positive", "no schema detail leaks")
	}
}

func TestCheckPower_MinimumIsOneHundredth(t *testing.T) {
	for _, v := range []float64{0.001, 0.009, 0, -1} {
		assert.Error(t, checkPower("rated_kw", v), "%v", v)
	}
	for _, v := range []float64{0.01, 7, maxRatedKW} {
		assert.NoError(t, checkPower("rated_kw", v), "%v", v)
	}
}
