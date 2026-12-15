package main

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/migrations"
)

// latestMigration returns the highest embedded SQL migration number and its file name,
// so this test does not need editing every time a migration is added.
func latestMigration(t *testing.T) (int, string) {
	t.Helper()
	entries, err := migrations.FS().ReadDir(".")
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	require.NotEmpty(t, names)
	last := names[len(names)-1]
	n, err := strconv.Atoi(strings.SplitN(last, "_", 2)[0])
	require.NoError(t, err)
	return n, last
}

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

	latest, latestFile := latestMigration(t)
	var out bytes.Buffer
	require.NoError(t, run(ctx, []string{"status"}, vars, &out))
	assert.Equal(t, fmt.Sprintf("migrate: status: version %d, 0 pending\n", latest), out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"down"}, vars, &out))
	assert.Equal(t, fmt.Sprintf("migrate: rolled back %s; version %d, 1 pending\n", latestFile, latest-1), out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"up"}, vars, &out))
	assert.Equal(t, fmt.Sprintf("migrate: applied 1 migration(s); version %d, 0 pending\n", latest), out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"up"}, vars, &out))
	assert.Equal(t, fmt.Sprintf("migrate: applied 0 migration(s); version %d, 0 pending\n", latest), out.String())
}
