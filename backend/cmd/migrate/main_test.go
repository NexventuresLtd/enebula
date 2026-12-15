package main

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/enebula/charge/internal/db/dbtest"
	"github.com/enebula/charge/migrations"
)

// latestMigration is the newest embedded migration's file name and version,
// and the version before it, so the round trip below never goes stale when
// a migration is added.
func latestMigration(t *testing.T) (string, int, int) {
	t.Helper()
	entries, err := fs.ReadDir(migrations.FS(), ".") // sorted by name
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(entries), 2)
	version := func(name string) int {
		v, err := strconv.Atoi(strings.SplitN(name, "_", 2)[0])
		require.NoError(t, err)
		return v
	}
	name := entries[len(entries)-1].Name()
	return name, version(name), version(entries[len(entries)-2].Name())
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

	name, latest, previous := latestMigration(t)
	var out bytes.Buffer
	require.NoError(t, run(ctx, []string{"status"}, vars, &out))
	assert.Equal(t, fmt.Sprintf("migrate: status: version %d, 0 pending\n", latest), out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"down"}, vars, &out))
	assert.Equal(t, fmt.Sprintf("migrate: rolled back %s; version %d, 1 pending\n", name, previous), out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"up"}, vars, &out))
	assert.Equal(t, fmt.Sprintf("migrate: applied 1 migration(s); version %d, 0 pending\n", latest), out.String())

	out.Reset()
	require.NoError(t, run(ctx, []string{"up"}, vars, &out))
	assert.Equal(t, fmt.Sprintf("migrate: applied 0 migration(s); version %d, 0 pending\n", latest), out.String())
}
