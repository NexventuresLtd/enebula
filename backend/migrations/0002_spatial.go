package migrations

// 0002_spatial: a spatial index on stations for "stations near me".
//
// Two branches, chosen at migration time:
//
//   - postgis: when the postgis extension is installable (production image
//     postgis/postgis:18-3.6). Adds stations.geog geography(Point,4326),
//     generated from (lng, lat), with a GiST index.
//   - earthdistance: otherwise (the private dev cluster has no PostGIS). Uses
//     cube + earthdistance and a GiST index on ll_to_earth(lat, lng).
//
// The postgis branch cannot run on the dev machine; it is kept deliberately
// small and its SQL is unit-tested as text (spatial_test.go). internal/geo
// picks the matching query at runtime.
//
// Extensions are created only when missing; the ones this migration creates
// are marked with a comment so that down drops exactly those and never an
// extension that existed before (the dev cluster installs earthdistance up
// front because it needs a superuser).

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/pressly/goose/v3"
)

func init() {
	goose.AddMigrationContext(upSpatial, downSpatial)
}

type spatialBranch string

const (
	branchPostGIS       spatialBranch = "postgis"
	branchEarthdistance spatialBranch = "earthdistance"

	// spatialMarker is set as the comment of extensions this migration creates.
	spatialMarker = "created by enebula migration 0002_spatial"
)

// chooseSpatialBranch: PostGIS whenever it is available, else earthdistance.
func chooseSpatialBranch(postgisAvailable bool) spatialBranch {
	if postgisAvailable {
		return branchPostGIS
	}
	return branchEarthdistance
}

// spatialPlan returns the extensions a branch needs (in creation order) and the
// statements that add the column and index.
func spatialPlan(b spatialBranch) (extensions, statements []string) {
	switch b {
	case branchPostGIS:
		return []string{"postgis"}, []string{
			`ALTER TABLE stations ADD COLUMN geog geography(Point, 4326)
				GENERATED ALWAYS AS (ST_SetSRID(ST_MakePoint(lng, lat), 4326)::geography) STORED`,
			`CREATE INDEX stations_geog_gist ON stations USING gist (geog)`,
		}
	default:
		return []string{"cube", "earthdistance"}, []string{
			`CREATE INDEX stations_earth_gist ON stations USING gist (ll_to_earth(lat, lng))`,
		}
	}
}

// spatialDownStatements undo either branch; both are safe whichever ran.
var spatialDownStatements = []string{
	`DROP INDEX IF EXISTS stations_geog_gist`,
	`DROP INDEX IF EXISTS stations_earth_gist`,
	`ALTER TABLE stations DROP COLUMN IF EXISTS geog`,
}

// spatialDropOrder lists every extension the up may create, dependants first.
var spatialDropOrder = []string{"postgis", "earthdistance", "cube"}

// extensionAvailable reports whether name can be installed in this cluster.
func extensionAvailable(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var ok bool
	err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_available_extensions WHERE name = $1)`, name).Scan(&ok)
	return ok, err
}

func extensionInstalled(ctx context.Context, tx *sql.Tx, name string) (bool, error) {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = $1)`, name).Scan(&ok)
	return ok, err
}

func upSpatial(ctx context.Context, tx *sql.Tx) error {
	postgis, err := extensionAvailable(ctx, tx, "postgis")
	if err != nil {
		return err
	}
	extensions, statements := spatialPlan(chooseSpatialBranch(postgis))
	for _, ext := range extensions {
		installed, err := extensionInstalled(ctx, tx, ext)
		if err != nil {
			return err
		}
		if installed {
			continue
		}
		// ext comes from the fixed list in spatialPlan, never from input.
		if _, err := tx.ExecContext(ctx, "CREATE EXTENSION "+ext); err != nil {
			return fmt.Errorf("0002_spatial: CREATE EXTENSION %s (needs a superuser; scripts/dev-db.sh "+
				"installs it in the dev database): %w", ext, err)
		}
		if _, err := tx.ExecContext(ctx, "COMMENT ON EXTENSION "+ext+" IS '"+spatialMarker+"'"); err != nil {
			return err
		}
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("0002_spatial: %w", err)
		}
	}
	return nil
}

func downSpatial(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range spatialDownStatements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("0002_spatial down: %w", err)
		}
	}
	for _, ext := range spatialDropOrder {
		var comment sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT obj_description(oid, 'pg_extension') FROM pg_extension
			WHERE extname = $1`, ext).Scan(&comment)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if comment.String != spatialMarker {
			continue // existed before this migration: keep it
		}
		if _, err := tx.ExecContext(ctx, "DROP EXTENSION "+ext); err != nil {
			return fmt.Errorf("0002_spatial down: DROP EXTENSION %s: %w", ext, err)
		}
	}
	return nil
}
