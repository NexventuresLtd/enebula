package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/enebula/charge/internal/clock"
	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/internal/stations"
)

const doveFile = "../../seeds/dove.json"

var seededTables = []string{"organizations", "partner_agreements", "stations", "chargers",
	"charger_credentials", "connectors", "tariffs", "tariff_versions"}

// dump returns every seeded row as JSON text, so two states can be compared.
func dump(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, table := range seededTables {
		var s *string
		require.NoError(t, pool.QueryRow(context.Background(),
			`SELECT json_agg(x ORDER BY x::text)::text FROM `+table+` x`).Scan(&s))
		if s != nil {
			out[table] = *s
		}
	}
	return out
}

func readEnv(t *testing.T, path string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && !strings.HasPrefix(line, "#") {
			out[k] = v
		}
	}
	return out
}

func runSeed(t *testing.T, pool *pgxpool.Pool, file, envFile string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := seed(context.Background(), pool, options{
		File: file, EnvFile: envFile, Out: &out, BcryptCost: bcrypt.MinCost, Clock: clock.Real,
	})
	return out.String(), err
}

func TestSeed_Idempotent(t *testing.T) {
	pool := dbtest.New(t)
	dir := t.TempDir()
	envFile := filepath.Join(dir, ".env.local")
	original := "# private settings\nDATABASE_URL=postgres://x\nDOVE_01_OCPP_PASSWORD=stale\n\nOTHER=keep me\n"
	require.NoError(t, os.WriteFile(envFile, []byte(original), 0o644))

	out1, err := runSeed(t, pool, doveFile, envFile)
	require.NoError(t, err, out1)
	assert.Contains(t, out1, "WARNING")
	assert.Contains(t, out1, "placeholder")

	env := readEnv(t, envFile)
	assert.Equal(t, "postgres://x", env["DATABASE_URL"], "other lines are preserved")
	assert.Equal(t, "keep me", env["OTHER"])
	pw1, pw2 := env["DOVE_01_OCPP_PASSWORD"], env["DOVE_02_OCPP_PASSWORD"]
	assert.NotEqual(t, "stale", pw1, "an existing key is replaced")
	require.GreaterOrEqual(t, len(pw1), 24)
	require.GreaterOrEqual(t, len(pw2), 24)
	assert.NotContains(t, out1, pw1, "passwords never reach stdout")
	assert.NotContains(t, out1, pw2)
	assert.Contains(t, out1, envFile, "the operator is told where they went")
	b, err := os.ReadFile(envFile)
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(b), "# private settings\nDATABASE_URL=postgres://x\nDOVE_01_OCPP_PASSWORD="),
		"the replaced key keeps its place")
	assert.Equal(t, 1, strings.Count(string(b), "DOVE_01_OCPP_PASSWORD="))
	st, err := os.Stat(envFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())

	svc, err := stations.NewService(stations.Options{Pool: pool, BcryptCost: bcrypt.MinCost})
	require.NoError(t, err)
	for identity, pw := range map[string]string{"DOVE-01": pw1, "DOVE-02": pw2} {
		ok, err := svc.VerifyChargerPassword(context.Background(), identity, pw)
		require.NoError(t, err)
		assert.True(t, ok, identity)
	}

	// The content of the database.
	var (
		orgName, city, stationName string
		lat, lng                   float64
		hours                      string
		chargers, connectors       int
		sell                       int64
		vat                        int32
		share                      int32
		buy, hostFee               int64
	)
	ctx := context.Background()
	require.NoError(t, pool.QueryRow(ctx, `SELECT o.name, o.city, s.name, s.lat, s.lng, s.opening_hours
		FROM organizations o JOIN stations s ON s.organization_id = o.id`).Scan(&orgName, &city, &stationName, &lat, &lng, &hours))
	assert.Equal(t, "Dove Hotel", orgName)
	assert.Equal(t, "Kigali", city)
	assert.Equal(t, "Dove Hotel Kigali", stationName)
	assert.Equal(t, -1.9441, lat)
	assert.Equal(t, 30.0619, lng)
	assert.JSONEq(t, `{"24h":true}`, hours)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM chargers WHERE is_simulated AND protocol = 'ocpp1.6' AND rated_kw = 7`).Scan(&chargers))
	assert.Equal(t, 2, chargers)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM connectors WHERE type = 'GBT_AC' AND connector_no = 1`).Scan(&connectors))
	assert.Equal(t, 2, connectors)
	require.NoError(t, pool.QueryRow(ctx, `SELECT v.sell_per_kwh, v.vat_bps FROM tariff_versions v
		JOIN tariffs t ON t.id = v.tariff_id WHERE t.scope = 'organization'`).Scan(&sell, &vat))
	assert.EqualValues(t, 350, sell)
	assert.EqualValues(t, 1800, vat)
	require.NoError(t, pool.QueryRow(ctx, `SELECT revenue_share_bps, buy_per_kwh, host_fee_per_session FROM partner_agreements`).Scan(&share, &buy, &hostFee))
	assert.EqualValues(t, 3000, share)
	assert.EqualValues(t, 150, buy)
	assert.EqualValues(t, 0, hostFee)

	before := dump(t, pool)
	envBefore, err := os.ReadFile(envFile)
	require.NoError(t, err)

	out2, err := runSeed(t, pool, doveFile, envFile)
	require.NoError(t, err, out2)
	assert.Equal(t, before, dump(t, pool), "a second run changes no row")
	envAfter, err := os.ReadFile(envFile)
	require.NoError(t, err)
	assert.Equal(t, string(envBefore), string(envAfter), "and does not regenerate passwords")
	assert.NotContains(t, out2, pw1)
	assert.NotContains(t, out2, pw2)
}

func TestSeed_RefusesMissingCoordinates(t *testing.T) {
	pool := dbtest.New(t)
	dir := t.TempDir()
	raw, err := os.ReadFile(doveFile)
	require.NoError(t, err)
	for name, edit := range map[string]func(string) string{
		"no lat": func(s string) string { return strings.Replace(s, `"lat": -1.9441,`, ``, 1) },
		"no lng": func(s string) string { return strings.Replace(s, `"lng": 30.0619,`, ``, 1) },
		"null":   func(s string) string { return strings.Replace(s, `"lat": -1.9441`, `"lat": null`, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			edited := edit(string(raw))
			require.NotEqual(t, string(raw), edited, "the edit applied")
			file := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".json")
			require.NoError(t, os.WriteFile(file, []byte(edited), 0o600))
			envFile := filepath.Join(dir, name+".env")

			out, err := runSeed(t, pool, file, envFile)
			require.Error(t, err, out)
			assert.Contains(t, err.Error(), "coordinates")
			assert.Empty(t, dump(t, pool), "nothing is written")
			_, statErr := os.Stat(envFile)
			assert.True(t, os.IsNotExist(statErr), "no env file is written")
		})
	}
}

func TestUpsertEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env.local")
	require.NoError(t, upsertEnv(path, map[string]string{"A": "1"}))
	b, _ := os.ReadFile(path)
	assert.Equal(t, "A=1\n", string(b))

	require.NoError(t, os.WriteFile(path, []byte("X=y\nA=old\nexport B=2\nno newline at end"), 0o644))
	require.NoError(t, upsertEnv(path, map[string]string{"A": "new", "B": "3", "C": "4"}))
	b, _ = os.ReadFile(path)
	assert.Equal(t, "X=y\nA=new\nB=3\nno newline at end\nC=4\n", string(b))
	st, _ := os.Stat(path)
	assert.Equal(t, os.FileMode(0o600), st.Mode().Perm())
}

func TestEnvKey(t *testing.T) {
	assert.Equal(t, "DOVE_01_OCPP_PASSWORD", envKey("DOVE-01"))
	assert.Equal(t, "A_B_C_OCPP_PASSWORD", envKey("a.b_c"))
}
