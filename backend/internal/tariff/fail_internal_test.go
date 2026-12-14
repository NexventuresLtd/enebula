package tariff

import (
	"errors"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"

	"github.com/enebula/charge/internal/httpx"
)

func TestFail_CheckViolationIs400(t *testing.T) {
	err := fail(&pgconn.PgError{Code: "23514", ConstraintName: "tariff_versions_valid_range"})
	var ae *httpx.APIError
	if assert.True(t, errors.As(err, &ae)) {
		assert.Equal(t, http.StatusBadRequest, ae.Status)
		assert.Equal(t, "validation_error", ae.Code)
	}
}
