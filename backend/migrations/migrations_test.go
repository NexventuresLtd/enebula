package migrations

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChooseSpatialBranch(t *testing.T) {
	assert.Equal(t, branchPostGIS, chooseSpatialBranch(true))
	assert.Equal(t, branchEarthdistance, chooseSpatialBranch(false))
}

// TestSpatialPlan_PostGIS checks the branch that cannot run on the dev machine
// (no PostGIS installed) as text: extension, generated geog column, GiST index.
func TestSpatialPlan_PostGIS(t *testing.T) {
	exts, stmts := spatialPlan(chooseSpatialBranch(true))
	assert.Equal(t, []string{"postgis"}, exts)
	require.Len(t, stmts, 2)
	assert.Contains(t, stmts[0], "ADD COLUMN geog geography(Point, 4326)")
	assert.Contains(t, stmts[0], "GENERATED ALWAYS AS (ST_SetSRID(ST_MakePoint(lng, lat), 4326)::geography) STORED",
		"longitude first, SRID 4326, stored so it can be indexed")
	assert.Equal(t, "CREATE INDEX stations_geog_gist ON stations USING gist (geog)", stmts[1])
}

func TestSpatialPlan_Earthdistance(t *testing.T) {
	exts, stmts := spatialPlan(chooseSpatialBranch(false))
	assert.Equal(t, []string{"cube", "earthdistance"}, exts, "cube first: earthdistance requires it")
	assert.Equal(t, []string{"CREATE INDEX stations_earth_gist ON stations USING gist (ll_to_earth(lat, lng))"}, stmts)
}

func TestSpatialDownUndoesBothBranches(t *testing.T) {
	joined := strings.Join(spatialDownStatements, ";")
	for _, want := range []string{"stations_geog_gist", "stations_earth_gist", "DROP COLUMN IF EXISTS geog"} {
		assert.Contains(t, joined, want)
	}
	assert.Equal(t, []string{"postgis", "earthdistance", "cube"}, spatialDropOrder, "dependants before dependencies")
}

func TestEmbeddedSources(t *testing.T) {
	entries, err := fs.ReadDir(FS(), ".")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.Equal(t, []string{"0001_core.sql", "0002_spatial.go", "0003_wallet_guards.sql",
		"0011_partner_agreement_terms.sql", "0012_tariff_version_guard.sql", "0013_payment_phone_credit.sql",
		"0014_ocpp_transactions.sql", "0015_receipts_contract.sql", "0016_customer_passwords.sql", "0017_email_passkeys.sql", "0018_app_settings.sql"}, names)
	assert.Len(t, Hash(), 64)
	assert.Equal(t, Hash(), Hash(), "stable")
}
