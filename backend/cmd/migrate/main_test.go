package main

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db/dbtest"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestRun_Usage(t *testing.T) {
	ctx := context.Background()
	for _, args := range [][]string{nil, {"sideways"}, {"up", "extra"}} {
		err := run(ctx, args, env(nil), &bytes.Buffer{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "usage")
	}
}

func TestRun_NeedsDatabaseURL(t *testing.T) {
	err := run(context.Background(), []string{"status"}, env(nil), &bytes.Buffer{})
	require.EqualError(t, err, "DATABASE_URL is not set")
}

func TestRun_StatusDownUp(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.New(t)
	u, err := url.Parse(os.Getenv(dbtest.EnvAdminURL))
	require.NoError(t, err)
	u.Path = "/" + pool.Config().ConnConfig.Database
	vars := env(map[string]string{"DATABASE_URL": u.String()})

	var out bytes.Buffer
	require.NoError(t, run(ctx, []string{"status"}, vars, &out))
	assert.Equal(t, "migrate: status: version 13, 0 pending\n", out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"down"}, vars, &out))
	assert.Equal(t, "migrate: rolled back 0013_payment_phone_credit.sql; version 12, 1 pending\n", out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"up"}, vars, &out))
	assert.Equal(t, "migrate: applied 1 migration(s); version 13, 0 pending\n", out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"up"}, vars, &out))
	assert.Equal(t, "migrate: applied 0 migration(s); version 13, 0 pending\n", out.String())
}
