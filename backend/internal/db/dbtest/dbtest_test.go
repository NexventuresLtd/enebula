package dbtest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShouldDrop(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	used := func(ago time.Duration) string { return lastUseTag + now.Add(-ago).Format(time.RFC3339) }
	const current = "enebula_tmpl_aaaaaaaaaaaaaaaa"
	cases := []struct {
		name string
		info templateInfo
		drop bool
	}{
		{"unused 7h", templateInfo{name: "enebula_tmpl_bbbb", comment: used(7 * time.Hour)}, true},
		{"unused exactly 6h", templateInfo{name: "enebula_tmpl_bbbb", comment: used(6 * time.Hour)}, true},
		{"stale half-built", templateInfo{name: "enebula_tmpl_bbbb_build", comment: used(7 * time.Hour)}, true},
		{"active connections", templateInfo{name: "enebula_tmpl_bbbb", comment: used(7 * time.Hour), connections: 1}, false},
		{"used 1h ago", templateInfo{name: "enebula_tmpl_bbbb", comment: used(time.Hour)}, false},
		{"no comment", templateInfo{name: "enebula_tmpl_bbbb"}, false},
		{"unparsable comment", templateInfo{name: "enebula_tmpl_bbbb", comment: lastUseTag + "yesterday"}, false},
		{"foreign comment", templateInfo{name: "enebula_tmpl_bbbb", comment: "someone else's"}, false},
		{"current hash", templateInfo{name: current, comment: used(30 * time.Hour)}, false},
		{"current build", templateInfo{name: current + "_build", comment: used(30 * time.Hour)}, false},
		{"foreign name", templateInfo{name: "other_db", comment: used(30 * time.Hour)}, false},
		{"clone name", templateInfo{name: "enebula_test_1_1_abcdef", comment: used(30 * time.Hour)}, false},
		{"prefix lookalike", templateInfo{name: "enebula_tmpl_XYZ", comment: used(30 * time.Hour)}, false},
		{"prefix with suffix", templateInfo{name: "enebula_tmpl_bbbb_copy", comment: used(30 * time.Hour)}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.drop, shouldDrop(tc.info, current, now))
		})
	}
}

func pgErr(code string) error { return &pgconn.PgError{Code: code} }

func TestCloneWithRetry(t *testing.T) {
	ctx := context.Background()
	t.Run("busy twice then ok", func(t *testing.T) {
		calls, rebuilds := 0, 0
		err := cloneWithRetry(ctx, func(context.Context) error {
			calls++
			if calls <= 2 {
				return pgErr("55006")
			}
			return nil
		}, func(context.Context) error { rebuilds++; return nil })
		require.NoError(t, err)
		assert.Equal(t, 3, calls)
		assert.Zero(t, rebuilds)
	})
	t.Run("vanished template is rebuilt", func(t *testing.T) {
		calls, rebuilds := 0, 0
		err := cloneWithRetry(ctx, func(context.Context) error {
			calls++
			if calls == 1 {
				return pgErr("3D000")
			}
			return nil
		}, func(context.Context) error { rebuilds++; return nil })
		require.NoError(t, err)
		assert.Equal(t, 2, calls)
		assert.Equal(t, 1, rebuilds)
	})
	t.Run("bounded", func(t *testing.T) {
		calls := 0
		begin := time.Now()
		err := cloneWithRetry(ctx, func(context.Context) error { calls++; return pgErr("55006") },
			func(context.Context) error { return nil })
		assert.Equal(t, "55006", pgCode(err))
		assert.Equal(t, cloneTries, calls)
		assert.Less(t, time.Since(begin), 10*time.Second)
	})
	t.Run("other errors are not retried", func(t *testing.T) {
		calls := 0
		err := cloneWithRetry(ctx, func(context.Context) error { calls++; return errors.New("boom") },
			func(context.Context) error { return nil })
		require.EqualError(t, err, "boom")
		assert.Equal(t, 1, calls)
	})
	t.Run("honours the context", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		calls := 0
		err := cloneWithRetry(cctx, func(context.Context) error { calls++; cancel(); return pgErr("55006") },
			func(context.Context) error { return nil })
		assert.Equal(t, "55006", pgCode(err))
		assert.Equal(t, 1, calls)
	})
}

func adminURL(t *testing.T) string {
	t.Helper()
	u := os.Getenv(EnvAdminURL)
	if u == "" {
		t.Fatal(setupHelp)
	}
	return u
}

// syntheticHash is a per-test migration-set hash (hex, like the real ones).
func syntheticHash() string { return randomHex(8) }

// cheapBuild stands in for the migrations of another checkout.
func cheapBuild(ctx context.Context, adminURL, database string) error {
	cfg, err := pgx.ParseConfig(adminURL)
	if err != nil {
		return err
	}
	cfg.Database = database
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer c.Close(context.Background())
	_, err = c.Exec(ctx, `CREATE TABLE marker (id int)`)
	return err
}

func dbExists(t *testing.T, url, name string) bool {
	t.Helper()
	var ok bool
	require.NoError(t, withAdmin(context.Background(), url, func(c *pgx.Conn) error {
		return c.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)`, name).Scan(&ok)
	}))
	return ok
}

// dropTemplate removes a synthetic template at the end of a test.
func dropTemplate(t *testing.T, url, name string) {
	t.Cleanup(func() {
		ctx := context.Background()
		_ = withAdmin(ctx, url, func(c *pgx.Conn) error {
			for _, n := range []string{name, name + "_build"} {
				_, _ = c.Exec(ctx, "ALTER DATABASE "+ident(n)+" IS_TEMPLATE false")
				_, _ = c.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(n)+" WITH (FORCE)")
			}
			return nil
		})
	})
}

// TestTwoMigrationSetsShareTheCluster: two checkouts with different
// migration sets clone (and re-run their cleanup) at the same time; neither
// loses its template nor fails a clone.
func TestTwoMigrationSetsShareTheCluster(t *testing.T) {
	url := adminURL(t)
	a, b := newManager(url, syntheticHash(), cheapBuild), newManager(url, syntheticHash(), cheapBuild)
	dropTemplate(t, url, a.name)
	dropTemplate(t, url, b.name)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	deadline := time.Now().Add(400 * time.Millisecond)
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for _, m := range []*manager{a, b, a, b} {
		wg.Go(func() {
			for n := 0; n < 3 || time.Now().Before(deadline); n++ {
				m.forget() // run the build check and the cleanup again
				name, err := m.cloneNew(ctx)
				if err != nil {
					errs <- fmt.Errorf("%s: %w", m.name, err)
					return
				}
				if err := dropDatabase(url, name); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	assert.True(t, dbExists(t, url, a.name))
	assert.True(t, dbExists(t, url, b.name))
}

// TestStaleTemplateOfAnotherSetIsDropped: only a template unused for 6 h
// and with nobody connected goes; a recently used one stays.
func TestStaleTemplateOfAnotherSetIsDropped(t *testing.T) {
	url := adminURL(t)
	ctx := context.Background()
	stale, fresh := newManager(url, syntheticHash(), cheapBuild), newManager(url, syntheticHash(), cheapBuild)
	busy := newManager(url, syntheticHash(), cheapBuild)
	for _, m := range []*manager{stale, fresh, busy} {
		dropTemplate(t, url, m.name)
		require.NoError(t, m.ensure(ctx))
	}
	long := time.Now().UTC().Add(-7 * time.Hour)
	stale.now = func() time.Time { return long }
	busy.now = func() time.Time { return long }
	require.NoError(t, withAdmin(ctx, url, func(c *pgx.Conn) error {
		if err := stale.setLastUse(ctx, c, stale.name); err != nil {
			return err
		}
		return busy.setLastUse(ctx, c, busy.name)
	}))
	// Someone is connected to busy.
	cfg, err := pgx.ParseConfig(url)
	require.NoError(t, err)
	cfg.Database = busy.name
	hold, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	other := newManager(url, syntheticHash(), cheapBuild)
	dropTemplate(t, url, other.name)
	require.NoError(t, other.ensure(ctx))
	_ = hold.Close(ctx)

	assert.False(t, dbExists(t, url, stale.name), "unused for 7 h: dropped")
	assert.True(t, dbExists(t, url, fresh.name), "just used: kept")
	assert.True(t, dbExists(t, url, busy.name), "connected: kept")
}

func TestDropDatabaseOnlyDropsClones(t *testing.T) {
	require.Error(t, dropDatabase("postgres://unused", "enebula_tmpl_abcd"))
}
