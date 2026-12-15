package receipts_test

import (
	"net/http"
	"regexp"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/identity"
)

func TestReceiptsAPI_OwnerOnly(t *testing.T) {
	e := newEnv(t)
	s := e.site("Mine", 1800)
	owner := e.customer(5000)
	stranger := e.customer(0)
	id, err := e.charge(s, owner, 201)
	require.NoError(t, err)
	r, _ := e.receiptOf(id)
	path := "/api/v1/receipts/" + r.ID.String()

	got := e.request(http.MethodGet, path, owner.token, nil, nil)
	require.Equal(t, http.StatusOK, got.status, "%s", got.raw)
	d := got.data()
	for _, k := range []string{"id", "number", "session_id", "customer", "station", "connector", "started_at", "ended_at",
		"duration_s", "energy_wh", "unit_price_rwf_kwh", "subtotal_rwf", "vat_rwf", "vat_bps", "total_rwf",
		"payment_reference", "payment_method", "fiscal_status", "simulated"} {
		assert.Contains(t, d, k)
	}
	assert.Len(t, d, 19, "exactly the R85 fields")
	assert.Equal(t, "not_ebm", d["fiscal_status"])
	assert.Equal(t, "Prepaid wallet", d["payment_method"])
	assert.Contains(t, d["customer"], "phone_masked")
	assert.NotContains(t, string(got.raw), owner.phone)

	for _, p := range []string{path, path + "/pdf"} {
		res := e.request(http.MethodGet, p, stranger.token, nil, nil)
		assert.Equal(t, http.StatusNotFound, res.status, p)
		assert.Equal(t, "receipt_not_found", res.code())
	}
	assert.Equal(t, http.StatusNotFound, e.request(http.MethodGet, "/api/v1/receipts/not-a-uuid", owner.token, nil, nil).status)
	assert.Equal(t, http.StatusNotFound, e.request(http.MethodGet, "/api/v1/receipts/"+id.String(), owner.token, nil, nil).status,
		"a session id is not a receipt id")
	assert.Equal(t, http.StatusUnauthorized, e.request(http.MethodGet, path, "", nil, nil).status)
	assert.Equal(t, http.StatusUnauthorized, e.request(http.MethodGet, path+"/pdf", "", nil, nil).status)
}

func TestReceiptsAPI_PDF(t *testing.T) {
	e := newEnv(t)
	s := e.site("Dove Hotel Kigali", 1800)
	c := e.customer(5000)
	id, err := e.charge(s, c, 202)
	require.NoError(t, err)
	r, _ := e.receiptOf(id)

	res := e.request(http.MethodGet, "/api/v1/receipts/"+r.ID.String()+"/pdf", c.token, nil, nil)
	require.Equal(t, http.StatusOK, res.status)
	assert.Equal(t, "application/pdf", res.header.Get("Content-Type"))
	assert.Equal(t, "private, no-store", res.header.Get("Cache-Control"))
	assert.Equal(t, `attachment; filename="receipt-`+r.Number+`.pdf"`, res.header.Get("Content-Disposition"))
	assert.Equal(t, "nosniff", res.header.Get("X-Content-Type-Options"))
	assert.Regexp(t, regexp.MustCompile(`^%PDF-1\.4`), string(res.raw))
	assert.Contains(t, string(res.raw), "NOT an EBM / RRA fiscal invoice")
	assert.Contains(t, string(res.raw), "SIMULATED", "the charger was simulated")
}

func TestReceiptsAPI_ListNewestFirstAndPaged(t *testing.T) {
	e := newEnv(t)
	s := e.site("Many", 1800)
	c := e.customer(20000)
	other := e.customer(0)
	var ids []string
	for i := range 3 {
		id, err := e.charge(s, c, 300+i)
		require.NoError(t, err)
		r, _ := e.receiptOf(id)
		ids = append(ids, r.ID.String())
	}
	page := func(q string) resp {
		res := e.request(http.MethodGet, "/api/v1/receipts"+q, c.token, nil, nil)
		require.Equal(t, http.StatusOK, res.status, "%s", res.raw)
		return res
	}
	all := page("")
	require.Len(t, all.list(), 3)
	assert.EqualValues(t, 3, all.meta()["total"])
	for i, want := range []string{ids[2], ids[1], ids[0]} {
		assert.Equal(t, want, all.list()[i].(map[string]any)["id"], "newest first")
	}
	first := page("?limit=2")
	require.Len(t, first.list(), 2)
	assert.EqualValues(t, 3, first.meta()["total"])
	assert.EqualValues(t, 2, first.meta()["limit"])
	rest := page("?limit=2&offset=2")
	require.Len(t, rest.list(), 1)
	assert.Equal(t, ids[0], rest.list()[0].(map[string]any)["id"])
	assert.Empty(t, page("?offset=9").list())
	assert.Equal(t, http.StatusBadRequest, e.request(http.MethodGet, "/api/v1/receipts?limit=0", c.token, nil, nil).status)

	none := e.request(http.MethodGet, "/api/v1/receipts", other.token, nil, nil)
	assert.Empty(t, none.list(), "someone else's receipts are not listed")
	assert.EqualValues(t, 0, none.meta()["total"])
}

func TestReceiptsAPI_StaffAndPaging(t *testing.T) {
	e := newEnv(t)
	for _, role := range []identity.Role{identity.RoleEnebulaAdmin, identity.RoleSupportAgent, identity.RolePartnerAdmin} {
		tok := e.staffToken(role)
		for _, p := range []string{"/api/v1/receipts", "/api/v1/receipts/" + uuid.NewString(), "/api/v1/receipts/" + uuid.NewString() + "/pdf"} {
			assert.Equal(t, http.StatusForbidden, e.request(http.MethodGet, p, tok, nil, nil).status, "%s %s", role, p)
		}
	}
	c := e.customer(0)
	bad := e.request(http.MethodGet, "/api/v1/receipts?offset=-1", c.token, nil, nil)
	assert.Equal(t, http.StatusBadRequest, bad.status)
	assert.Equal(t, "invalid_pagination", bad.code())
	big := e.request(http.MethodGet, "/api/v1/receipts?limit=101", c.token, nil, nil)
	require.Equal(t, http.StatusOK, big.status)
	assert.EqualValues(t, 100, big.meta()["limit"], "clamped to the maximum")
}
