// Package dbtest gives each test its own migrated PostgreSQL database.
//
// The first call in a test process builds (once, across all concurrently
// running test processes) a template database migrated to the current
// migration set, named enebula_tmpl_<hash of the migrations>. Every New then
// clones it with CREATE DATABASE ... TEMPLATE, which takes milliseconds, and
// drops the clone when the test ends.
//
// Several checkouts (worktrees, branches) with different migration sets may
// run tests against the same cluster at once, each with its own template. So
// a template is never dropped while anyone is connected to it, and another
// migration set's template only after it has been unused for staleAfter (its
// last use is recorded in the database comment). Clones are serialised by an
// advisory lock and retried when the template is busy or has vanished.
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
	"strings"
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
	// templateLockKey serialises template builds and cleanup across test processes.
	templateLockKey int64 = 0x0E0E_B01A_7E57 // arbitrary, stable
	// cloneLockKey serialises clones (and cleanup) across test processes.
	cloneLockKey int64 = 0x0E0E_B01A_7E58
	opTimeout          = 2 * time.Minute
	poolMaxConns       = 10

	// staleAfter: another migration set's template is dropped only after it
	// has been unused this long.
	staleAfter = 6 * time.Hour
	// touchEvery: how often one process refreshes its template's last use.
	touchEvery = time.Minute
	// lastUseTag prefixes the template's database comment.
	lastUseTag = "enebula-dbtest last-use "

	cloneTries      = 8
	cloneBackoffMin = 50 * time.Millisecond
	cloneBackoffMax = time.Second
)

const setupHelp = EnvAdminURL + ` is not set. Start the private database and export its URLs:

    scripts/dev-db.sh start
    set -a; . ./.env.local; set +a

(run from the repository root, then run the tests from backend/)`

var (
	cloneSeq atomic.Int64

	templateRe = regexp.MustCompile(`^enebula_tmpl_[0-9a-f]+(_build)?$`)
	cloneRe    = regexp.MustCompile(`^enebula_test_([0-9]+)_[0-9]+_[0-9a-f]+$`)

	defaultOnce sync.Once
	defaultMgr  *manager
)

// buildFunc migrates the (empty) database named database to the migration set.
type buildFunc func(ctx context.Context, adminURL, database string) error

// manager owns one migration set's template for this process.
type manager struct {
	adminURL string
	name     string // enebula_tmpl_<hash>
	build    buildFunc
	now      func() time.Time

	mu        sync.Mutex
	ready     bool
	lastTouch atomic.Int64 // unix nanos of the last comment update by this process
}

// newManager is the internal constructor: hash identifies the migration set
// (tests pass synthetic ones to simulate other checkouts).
func newManager(adminURL, hash string, build buildFunc) *manager {
	if len(hash) > 16 {
		hash = hash[:16]
	}
	return &manager{adminURL: adminURL, name: templatePrefix + hash, build: build,
		now: func() time.Time { return time.Now().UTC() }}
}

// New returns a pool on a fresh database migrated to the latest version. The
// database is dropped when the test (and its subtests) finish.
func New(t *testing.T) *pgxpool.Pool {
	t.Helper()
	adminURL := os.Getenv(EnvAdminURL)
	if adminURL == "" {
		t.Fatal(setupHelp)
	}
	defaultOnce.Do(func() { defaultMgr = newManager(adminURL, migrations.Hash(), migrate) })
	m := defaultMgr

	ctx, cancel := context.WithTimeout(t.Context(), opTimeout)
	defer cancel()
	name, err := m.cloneNew(ctx)
	if err != nil {
		t.Fatalf("dbtest: cloning %s: %v", m.name, err)
	}

	cfg, err := pgxpool.ParseConfig(adminURL)
	if err != nil {
		_ = dropDatabase(adminURL, name)
		t.Fatalf("dbtest: %s: %v", EnvAdminURL, err)
	}
	cfg.ConnConfig.Database = name
	cfg.MaxConns = poolMaxConns
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		_ = dropDatabase(adminURL, name)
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

// cloneNew makes sure the template exists and clones it into a new database,
// returning its name.
func (m *manager) cloneNew(ctx context.Context) (string, error) {
	if err := m.ensure(ctx); err != nil {
		return "", fmt.Errorf("preparing the template database: %w", err)
	}
	name := fmt.Sprintf("%s%d_%d_%s", clonePrefix, os.Getpid(), cloneSeq.Add(1), randomHex(3))
	err := cloneWithRetry(ctx, func(ctx context.Context) error { return m.cloneOnce(ctx, name) },
		func(ctx context.Context) error { m.forget(); return m.ensure(ctx) })
	if err != nil {
		return "", err
	}
	m.touch(ctx)
	return name, nil
}

// cloneOnce runs one CREATE DATABASE ... TEMPLATE under the clone lock.
func (m *manager) cloneOnce(ctx context.Context, name string) error {
	return withAdmin(ctx, m.adminURL, func(c *pgx.Conn) error {
		return withLock(ctx, c, cloneLockKey, func() error {
			_, err := c.Exec(ctx, "CREATE DATABASE "+ident(name)+" TEMPLATE "+ident(m.name))
			return err
		})
	})
}

// cloneWithRetry calls clone up to cloneTries times with doubling backoff
// (cloneBackoffMin to cloneBackoffMax) while the template is busy (55006);
// a vanished template (3D000) is rebuilt with rebuild before the next try.
// It stops early when ctx ends.
func cloneWithRetry(ctx context.Context, clone, rebuild func(context.Context) error) error {
	wait := cloneBackoffMin
	var err error
	for try := 1; try <= cloneTries; try++ {
		err = clone(ctx)
		code := pgCode(err)
		if err == nil || (code != "55006" && code != "3D000") {
			return err
		}
		if try == cloneTries {
			break
		}
		if code == "3D000" {
			if rerr := rebuild(ctx); rerr != nil {
				return fmt.Errorf("rebuilding the vanished template: %w (after %v)", rerr, err)
			}
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait = min(wait*2, cloneBackoffMax)
	}
	return err
}

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// forget makes the next ensure check the cluster again.
func (m *manager) forget() {
	m.mu.Lock()
	m.ready = false
	m.mu.Unlock()
}

// ensure makes sure this migration set's template exists (building it if
// needed, under the template lock) and removes stale templates and dead
// clones on the way.
func (m *manager) ensure(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ready {
		return nil
	}
	err := withAdmin(ctx, m.adminURL, func(conn *pgx.Conn) error {
		return withLock(ctx, conn, templateLockKey, func() error {
			dropDeadClones(ctx, conn, m.adminURL)
			if err := withLock(ctx, conn, cloneLockKey, func() error {
				m.dropStaleTemplates(ctx, conn)
				return nil
			}); err != nil {
				return err
			}

			var ready bool
			if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1 AND datistemplate)`,
				m.name).Scan(&ready); err != nil {
				return err
			}
			if ready {
				return m.setLastUse(ctx, conn, m.name)
			}

			// (Re)build: a half-built database of this set is ours to remove
			// (only one builder per set runs, under the template lock).
			build := m.name + "_build"
			if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(build)+" WITH (FORCE)"); err != nil {
				return err
			}
			if _, err := conn.Exec(ctx, "CREATE DATABASE "+ident(build)+" TEMPLATE template0 ENCODING 'UTF8'"); err != nil {
				return err
			}
			// Marked as used at once, so another set's cleanup keeps it
			// even if this process crashes mid-build (until staleAfter).
			if err := m.setLastUse(ctx, conn, build); err != nil {
				return err
			}
			if err := m.build(ctx, m.adminURL, build); err != nil {
				return fmt.Errorf("migrating the template: %w", err)
			}
			// Renaming marks the template complete: a crash before this leaves
			// only the _build database.
			if err := retryInUse(ctx, func() error {
				_, err := conn.Exec(ctx, "ALTER DATABASE "+ident(build)+" RENAME TO "+ident(m.name))
				return err
			}); err != nil {
				return err
			}
			if _, err := conn.Exec(ctx, "ALTER DATABASE "+ident(m.name)+" IS_TEMPLATE true"); err != nil {
				return err
			}
			return m.setLastUse(ctx, conn, m.name)
		})
	})
	if err == nil {
		m.ready = true
		m.lastTouch.Store(m.now().UnixNano())
	}
	return err
}

// touch records that this process used its template, at most once per touchEvery.
func (m *manager) touch(ctx context.Context) {
	now := m.now()
	last := m.lastTouch.Load()
	if now.UnixNano()-last < int64(touchEvery) || !m.lastTouch.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	_ = withAdmin(ctx, m.adminURL, func(c *pgx.Conn) error { return m.setLastUse(ctx, c, m.name) })
}

func (m *manager) setLastUse(ctx context.Context, conn *pgx.Conn, database string) error {
	comment := lastUseTag + m.now().Format(time.RFC3339)
	// COMMENT takes no parameters; the text is ours (no quotes in it).
	_, err := conn.Exec(ctx, "COMMENT ON DATABASE "+ident(database)+" IS '"+comment+"'")
	return err
}

// templateInfo is what the cleanup decision needs about one database.
type templateInfo struct {
	name        string
	comment     string // the database comment ("" when none)
	connections int    // sessions connected to it now (pg_stat_activity)
}

// shouldDrop decides whether a database is a stale template of another
// migration set: only our own template names, never the current set (or
// its build), never one with a connection, never one without a readable
// last use (it may have just been created), and only after staleAfter.
func shouldDrop(t templateInfo, current string, now time.Time) bool {
	if !templateRe.MatchString(t.name) || t.name == current || t.name == current+"_build" {
		return false
	}
	if t.connections > 0 {
		return false
	}
	stamp, ok := strings.CutPrefix(t.comment, lastUseTag)
	if !ok {
		return false
	}
	last, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return false
	}
	return now.Sub(last) >= staleAfter
}

// dropStaleTemplates removes other migration sets' templates that nobody
// has used for staleAfter. The caller holds the template and clone locks,
// so no clone of ours can start meanwhile; a DROP without FORCE still fails
// (and is ignored) if any session connected after the check.
func (m *manager) dropStaleTemplates(ctx context.Context, conn *pgx.Conn) {
	rows, err := conn.Query(ctx, `SELECT d.datname, COALESCE(shobj_description(d.oid, 'pg_database'), ''),
		(SELECT count(*) FROM pg_stat_activity a WHERE a.datname = d.datname)::int
		FROM pg_database d WHERE d.datname LIKE 'enebula\_tmpl\_%'`)
	if err != nil {
		return
	}
	infos, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (templateInfo, error) {
		var t templateInfo
		return t, r.Scan(&t.name, &t.comment, &t.connections)
	})
	if err != nil {
		return
	}
	now := m.now()
	for _, t := range infos {
		if !shouldDrop(t, m.name, now) {
			continue
		}
		_, _ = conn.Exec(ctx, "ALTER DATABASE "+ident(t.name)+" IS_TEMPLATE false")
		if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(t.name)); err != nil {
			_, _ = conn.Exec(ctx, "ALTER DATABASE "+ident(t.name)+" IS_TEMPLATE true")
		}
	}
}

// withLock runs fn holding a session advisory lock on conn.
func withLock(ctx context.Context, conn *pgx.Conn, key int64, fn func() error) error {
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		return err
	}
	defer func() { _, _ = conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", key) }()
	return fn()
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

// dropDatabase drops a clone (only clone names: never a template).
func dropDatabase(adminURL, name string) error {
	if !strings.HasPrefix(name, clonePrefix) {
		return fmt.Errorf("dbtest: refusing to drop %q", name)
	}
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
// (SQLSTATE 55006).
func retryInUse(ctx context.Context, fn func() error) error {
	for {
		err := fn()
		if err == nil || pgCode(err) != "55006" {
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
