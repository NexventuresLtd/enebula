// Package dbtest gives each test its own migrated PostgreSQL database.
//
// The first call in a test process builds (once, across all concurrently
// running test processes) a template database migrated to the current
// migration set, named enebula_tmpl_<hash of the migrations>. Every New then
// clones it with CREATE DATABASE ... TEMPLATE, which takes milliseconds, and
// drops the clone when the test ends.
//
// It needs ENEBULA_TEST_ADMIN_URL: a role allowed to create databases (the
// enebula_admin superuser of the private cluster from scripts/dev-db.sh).
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/enebula/charge/migrations"
)

// EnvAdminURL names the variable holding the admin connection URL.
const EnvAdminURL = "ENEBULA_TEST_ADMIN_URL"

const (
	templatePrefix = "enebula_tmpl_"
	clonePrefix    = "enebula_test_"
	// templateLockKey serialises template builds across test processes.
	templateLockKey int64 = 0x0E0E_B01A_7E57 // arbitrary, stable
	opTimeout             = 2 * time.Minute
	poolMaxConns          = 10
)

const setupHelp = EnvAdminURL + ` is not set. Start the private database and export its URLs:

    scripts/dev-db.sh start
    set -a; . ./.env.local; set +a

(run from the repository root, then run the tests from backend/)`

var (
	templateOnce sync.Once
	templateName string
	templateErr  error
	cloneSeq     atomic.Int64

	templateRe = regexp.MustCompile(`^enebula_tmpl_[0-9a-f]+(_build)?$`)
	cloneRe    = regexp.MustCompile(`^enebula_test_([0-9]+)_[0-9]+_[0-9a-f]+$`)
)

// New returns a pool on a fresh database migrated to the latest version. The
// database is dropped when the test (and its subtests) finish.
func New(t *testing.T) *pgxpool.Pool {
	t.Helper()
	adminURL := os.Getenv(EnvAdminURL)
	if adminURL == "" {
		t.Fatal(setupHelp)
	}
	templateOnce.Do(func() { templateName, templateErr = ensureTemplate(adminURL) })
	if templateErr != nil {
		t.Fatalf("dbtest: preparing the template database: %v", templateErr)
	}

	name := fmt.Sprintf("%s%d_%d_%s", clonePrefix, os.Getpid(), cloneSeq.Add(1), randomHex(3))
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	if err := withAdmin(ctx, adminURL, func(c *pgx.Conn) error {
		return retryInUse(ctx, func() error {
			_, err := c.Exec(ctx, "CREATE DATABASE "+ident(name)+" TEMPLATE "+ident(templateName))
			return err
		})
	}); err != nil {
		t.Fatalf("dbtest: cloning %s: %v", templateName, err)
	}

	cfg, err := pgxpool.ParseConfig(adminURL)
	if err != nil {
		t.Fatalf("dbtest: %s: %v", EnvAdminURL, err)
	}
	cfg.ConnConfig.Database = name
	cfg.MaxConns = poolMaxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		dropDatabase(adminURL, name)
		t.Fatalf("dbtest: connecting to %s: %v", name, err)
	}
	t.Cleanup(func() {
		pool.Close()
		if err := dropDatabase(adminURL, name); err != nil {
			t.Errorf("dbtest: dropping %s: %v", name, err)
		}
	})
	return pool
}

// ensureTemplate makes sure the template for the current migrations exists.
func ensureTemplate(adminURL string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	name := templatePrefix + migrations.Hash()[:16]

	conn, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return "", fmt.Errorf("connecting with %s: %w", EnvAdminURL, err)
	}
	defer conn.Close(context.Background())

	// Session-level advisory lock: one process builds, the others wait and
	// then find the finished template. Released when conn closes.
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", templateLockKey); err != nil {
		return "", err
	}
	defer func() { _, _ = conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", templateLockKey) }()

	dropDeadClones(ctx, conn, adminURL)

	var ready bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1 AND datistemplate)`,
		name).Scan(&ready); err != nil {
		return "", err
	}
	if ready {
		return name, nil
	}

	// (Re)build: remove templates of older migration sets and any half-built one.
	dropStaleTemplates(ctx, conn, adminURL, name)
	build := name + "_build"
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(build)+" WITH (FORCE)"); err != nil {
		return "", err
	}
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+ident(build)+" TEMPLATE template0 ENCODING 'UTF8'"); err != nil {
		return "", err
	}
	if err := migrate(ctx, adminURL, build); err != nil {
		return "", fmt.Errorf("migrating the template: %w", err)
	}
	// Renaming marks the template complete: a crash before this leaves only
	// the _build database, which the next build removes.
	if err := retryInUse(ctx, func() error {
		_, err := conn.Exec(ctx, "ALTER DATABASE "+ident(build)+" RENAME TO "+ident(name))
		return err
	}); err != nil {
		return "", err
	}
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+ident(name)+" IS_TEMPLATE true"); err != nil {
		return "", err
	}
	return name, nil
}

func migrate(ctx context.Context, adminURL, database string) error {
	cfg, err := pgx.ParseConfig(adminURL)
	if err != nil {
		return err
	}
	cfg.Database = database
	sqlDB := stdlib.OpenDB(*cfg)
	defer sqlDB.Close()
	p, err := migrations.NewProvider(sqlDB)
	if err != nil {
		return err
	}
	_, err = p.Up(ctx)
	return err
}

// dropDeadClones removes clones left by test processes that no longer exist
// (crashed or killed runs). Clones of live processes are never touched.
func dropDeadClones(ctx context.Context, conn *pgx.Conn, adminURL string) {
	for _, name := range databaseNames(ctx, conn) {
		m := cloneRe.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		pid, err := strconv.Atoi(m[1])
		if err != nil || processAlive(pid) {
			continue
		}
		_ = dropDatabase(adminURL, name)
	}
}

// dropStaleTemplates removes our templates for other migration sets. One still
// in use by a concurrent run is skipped (the DROP fails and is ignored).
func dropStaleTemplates(ctx context.Context, conn *pgx.Conn, adminURL, keep string) {
	for _, name := range databaseNames(ctx, conn) {
		if name == keep || name == keep+"_build" || !templateRe.MatchString(name) {
			continue
		}
		_, _ = conn.Exec(ctx, "ALTER DATABASE "+ident(name)+" IS_TEMPLATE false")
		if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(name)); err != nil {
			_, _ = conn.Exec(ctx, "ALTER DATABASE "+ident(name)+" IS_TEMPLATE true")
		}
	}
}

func databaseNames(ctx context.Context, conn *pgx.Conn) []string {
	rows, err := conn.Query(ctx, `SELECT datname FROM pg_database WHERE datname LIKE 'enebula\_%'`)
	if err != nil {
		return nil
	}
	names, _ := pgx.CollectRows(rows, pgx.RowTo[string])
	return names
}

// processAlive reports whether pid exists (signal 0 checks without signalling).
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func dropDatabase(adminURL, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	return withAdmin(ctx, adminURL, func(c *pgx.Conn) error {
		_, err := c.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(name)+" WITH (FORCE)")
		return err
	})
}

func withAdmin(ctx context.Context, adminURL string, fn func(*pgx.Conn) error) error {
	c, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		return err
	}
	defer c.Close(context.Background())
	return fn(c)
}

// retryInUse retries fn while PostgreSQL reports the source database is busy
// (SQLSTATE 55006), e.g. two processes cloning the template at the same moment.
func retryInUse(ctx context.Context, fn func() error) error {
	for {
		err := fn()
		var pgErr *pgconn.PgError
		if err == nil || !errors.As(err, &pgErr) || pgErr.Code != "55006" {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func ident(name string) string { return pgx.Identifier{name}.Sanitize() }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
