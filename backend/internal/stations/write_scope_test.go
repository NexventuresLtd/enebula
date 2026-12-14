package stations_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/stations"
)

// The write paths are as scoped as the reads: a service call with another
// organization's scope is ErrNotFound and changes nothing.
func TestWritePaths_OtherOrgScopeIsNotFound(t *testing.T) {
	a := newAPI(t)
	f := a.fixture("Write Scope")
	other := stations.ScopeOrg(uuid.New())
	none := stations.Scope{}

	for name, sc := range map[string]stations.Scope{"other org": other, "zero scope": none} {
		t.Run(name, func(t *testing.T) {
			_, err := a.svc.UpdateStation(a.ctx, sc, f.station.ID, stations.StationPatch{Name: ptr("Hijacked")})
			assert.ErrorIs(t, err, stations.ErrNotFound, "UpdateStation")

			_, err = a.svc.UpdateCharger(a.ctx, sc, f.charger.ID, stations.ChargerPatch{Name: ptr("Hijacked"), Enabled: ptr(false)})
			assert.ErrorIs(t, err, stations.ErrNotFound, "UpdateCharger")

			_, err = a.svc.UpdateConnector(a.ctx, sc, f.connector.ID, stations.ConnectorPatch{Enabled: ptr(false)})
			assert.ErrorIs(t, err, stations.ErrNotFound, "UpdateConnector")

			pw, err := a.svc.RotateCredentials(a.ctx, sc, f.charger.ID)
			assert.ErrorIs(t, err, stations.ErrNotFound, "RotateCredentials")
			assert.Empty(t, pw)

			_, err = a.svc.UpdateOrganization(a.ctx, sc, f.org.ID, stations.OrganizationPatch{Enabled: ptr(false)})
			assert.ErrorIs(t, err, stations.ErrNotFound, "UpdateOrganization")
		})
	}

	// Nothing changed.
	st, err := a.svc.GetStation(a.ctx, stations.ScopeAll(), f.station.ID)
	require.NoError(t, err)
	assert.Equal(t, f.station.Name, st.Name)
	ch, err := a.svc.GetCharger(a.ctx, stations.ScopeAll(), f.charger.ID)
	require.NoError(t, err)
	assert.Equal(t, f.charger.Name, ch.Name)
	assert.True(t, ch.Enabled)
	assert.True(t, ch.Connectors[0].Enabled)
	ok, err := a.svc.VerifyChargerPassword(a.ctx, f.charger.Identity, f.password)
	require.NoError(t, err)
	assert.True(t, ok, "the credential was not rotated")
	o, err := a.svc.GetOrganization(a.ctx, stations.ScopeAll(), f.org.ID)
	require.NoError(t, err)
	assert.True(t, o.Enabled)

	// The owning organization's scope does change them.
	own := stations.ScopeOrg(f.org.ID)
	st, err = a.svc.UpdateStation(a.ctx, own, f.station.ID, stations.StationPatch{Name: ptr("Renamed")})
	require.NoError(t, err)
	assert.Equal(t, "Renamed", st.Name)
}

func TestScopePredicate(t *testing.T) {
	org := uuid.New()
	args := []any{"first"}
	assert.Equal(t, "TRUE", stations.ScopeAll().Predicate("x.org", &args))
	assert.Len(t, args, 1, "ScopeAll adds no argument")
	assert.Equal(t, "FALSE", stations.Scope{}.Predicate("x.org", &args))
	assert.Len(t, args, 1)
	assert.Equal(t, "x.org = $2", stations.ScopeOrg(org).Predicate("x.org", &args))
	assert.Equal(t, []any{"first", org}, args)
}
